package llm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type responsesEvent struct {
	Type      string             `json:"type"`
	Index     int                `json:"output_index"`
	Delta     string             `json:"delta"`
	Arguments *string            `json:"arguments"`
	Item      json.RawMessage    `json:"item"`
	Response  *responsesTerminal `json:"response"`
	Error     *apiError          `json:"error"`
	apiError
}

type responsesTerminal struct {
	Output     []json.RawMessage `json:"output"`
	Error      *apiError         `json:"error"`
	Incomplete struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage *responsesUsage `json:"usage"`
}

type responsesUsage struct {
	InputTokens  *uint64 `json:"input_tokens"`
	OutputTokens *uint64 `json:"output_tokens"`
	TotalTokens  uint64  `json:"total_tokens"`
	InputDetails struct {
		CachedTokens uint64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputDetails struct {
		ReasoningTokens uint64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u *responsesUsage) usage() *Usage {
	if u == nil {
		return nil
	}
	out := &Usage{TotalTokens: u.TotalTokens}
	if u.InputTokens != nil {
		out.PromptTokens, out.HasPromptTokens = *u.InputTokens, true
	}
	if u.OutputTokens != nil {
		out.CompletionTokens, out.HasCompletionTokens = *u.OutputTokens, true
	}
	out.PromptDetails.CachedTokens = u.InputDetails.CachedTokens
	out.CompletionDetails.ReasoningTokens = u.OutputDetails.ReasoningTokens
	return out
}

// responsesItemState keeps argument fragments apart by output index. A call
// only becomes executable when the provider confirms a complete item.
type responsesItemState struct {
	callSeen bool
	done     json.RawMessage
	text     strings.Builder
	args     strings.Builder
	fullArgs *string
}

type responsesOutputItem struct {
	Type      string  `json:"type"`
	Status    string  `json:"status"`
	CallID    string  `json:"call_id"`
	Name      string  `json:"name"`
	Arguments *string `json:"arguments"`
	Content   []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
}

func readResponsesStream(ctx context.Context, body io.Reader, onDelta func(Delta)) (*Completion, error) {
	stream := newSSEReader(body)
	var reasoning strings.Builder
	items := make(map[int]*responsesItemState)
	itemAt := func(index int) *responsesItemState {
		if items[index] == nil {
			items[index] = &responsesItemState{}
		}
		return items[index]
	}
	for {
		data, err := stream.Next()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case errors.Is(err, io.EOF) || string(data) == "[DONE]":
			return nil, &Error{Kind: KindProtocol, Message: "Responses stream ended before a terminal event"}
		case err != nil:
			if e, ok := errors.AsType[*Error](err); ok {
				return nil, e // idle timeout
			}
			return nil, &Error{Kind: KindUnreachable, Message: err.Error()}
		}

		var e responsesEvent
		if err := json.Unmarshal(data, &e); err != nil || e.Type == "" {
			return nil, &Error{Kind: KindProtocol, Message: "malformed Responses event"}
		}
		switch e.Type {
		case "response.output_text.delta", "response.refusal.delta":
			if e.Delta != "" {
				itemAt(e.Index).text.WriteString(e.Delta)
				onDelta(Delta{Kind: DeltaText, Text: e.Delta})
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if e.Delta != "" {
				reasoning.WriteString(e.Delta)
				onDelta(Delta{Kind: DeltaReasoning, Text: e.Delta})
			}
		case "response.output_item.added":
			var item struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(e.Item, &item); err != nil || item.Type == "" {
				return nil, &Error{Kind: KindProtocol, Message: "malformed Responses output item"}
			}
			if item.Type == "function_call" {
				itemAt(e.Index).callSeen = true
			}
		case "response.function_call_arguments.delta":
			item := itemAt(e.Index)
			item.callSeen = true
			item.args.WriteString(e.Delta)
		case "response.function_call_arguments.done":
			item := itemAt(e.Index)
			item.callSeen, item.fullArgs = true, e.Arguments
		case "response.output_item.done":
			if len(e.Item) == 0 || string(e.Item) == "null" {
				return nil, &Error{Kind: KindProtocol, Message: "malformed Responses output item"}
			}
			itemAt(e.Index).done = e.Item
		case "error", "response.failed":
			if e.Response != nil && e.Response.Error != nil {
				return nil, e.Response.Error.toError()
			}
			return nil, cmp.Or(e.Error, &e.apiError).toError()
		case "response.completed", "response.incomplete":
			if e.Response == nil {
				return nil, &Error{Kind: KindProtocol, Message: "missing Responses terminal payload"}
			}
			finish := FinishStop
			if e.Type == "response.incomplete" {
				switch e.Response.Incomplete.Reason {
				case "max_output_tokens":
					finish = FinishLength
				case "content_filter":
					finish = FinishContentFilter
				default:
					return nil, &Error{Kind: KindProvider, Message: "provider reported an incomplete response"}
				}
			}
			for i, raw := range e.Response.Output {
				state := itemAt(i)
				if state.done == nil {
					state.done = raw
				}
			}
			return completeResponses(items, reasoning.String(), finish, e.Response.Usage.usage(), onDelta)
		}
	}
}

// completeResponses projects the output in index order, irrespective of when
// individual items finished. An incomplete response retains its text and usage
// without committing a partial tool round to history.
func completeResponses(items map[int]*responsesItemState, reasoning, finish string, usage *Usage, onDelta func(Delta)) (*Completion, error) {
	c := &Completion{Reasoning: reasoning, FinishReason: finish, Usage: usage}
	var content strings.Builder
	var order []any
	seenCalls := make(map[string]bool)
	for _, idx := range slices.Sorted(maps.Keys(items)) {
		state := items[idx]
		var item responsesOutputItem
		if state.done != nil {
			if err := json.Unmarshal(state.done, &item); err != nil || item.Type == "" {
				return nil, &Error{Kind: KindProtocol, Message: "malformed Responses output item"}
			}
		}
		if finish == FinishStop {
			switch {
			case item.Type == "function_call":
				args := cmp.Or(item.Arguments, state.fullArgs)
				if args == nil && state.args.Len() != 0 {
					args = new(state.args.String())
				}
				if item.Name == "" || item.CallID == "" || args == nil || seenCalls[item.CallID] ||
					(item.Status != "" && item.Status != "completed") {
					return nil, &Error{Kind: KindProtocol, Message: "invalid completed Responses function call"}
				}
				c.ToolCalls = append(c.ToolCalls, ToolCall{ID: item.CallID, Type: "function",
					Function: FunctionCall{Name: item.Name, Arguments: *args}})
				seenCalls[item.CallID] = true
				order = append(order, item.Type)
			case state.callSeen:
				return nil, &Error{Kind: KindProtocol, Message: "Responses stream contains an unfinished function call"}
			case item.Type == "reasoning":
				var detail ReasoningDetail
				if err := json.Unmarshal(state.done, &detail); err != nil {
					return nil, &Error{Kind: KindProtocol, Message: "malformed Responses reasoning item"}
				}
				c.ReasoningDetails = append(c.ReasoningDetails, detail)
				order = append(order, item.Type)
			}
		}
		text := state.text.String()
		if len(item.Content) > 0 && item.Type == "message" {
			var final strings.Builder
			for _, part := range item.Content {
				switch part.Type {
				case "output_text":
					final.WriteString(part.Text)
				case "refusal":
					final.WriteString(part.Refusal)
				}
			}
			if extra, ok := strings.CutPrefix(final.String(), text); ok && extra != "" {
				onDelta(Delta{Kind: DeltaText, Text: extra})
			}
			text = cmp.Or(final.String(), text)
		}
		if text != "" {
			content.WriteString(text)
			order = append(order, strconv.Itoa(len(text)))
		}
	}
	c.Content = content.String()
	if len(order) > 1 {
		c.ReasoningDetails = append(c.ReasoningDetails, ReasoningDetail{"type": responsesOrder, "items": order})
	}
	if len(c.ToolCalls) != 0 {
		c.FinishReason = FinishToolCalls
	}
	return c, nil
}
