package llm

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
)

// chunk is one streamed chat.completion.chunk.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string            `json:"content"`
			Reasoning        string            `json:"reasoning"`
			ReasoningDetails []ReasoningDetail `json:"reasoning_details"`
			ToolCalls        []toolCallDelta   `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage    `json:"usage"`
	Error *apiError `json:"error"`
}

// toolCallDelta is a fragment of a tool call. The id and name arrive in the
// first fragment for an index; arguments are split across fragments.
type toolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// readStream consumes an SSE body until [DONE], reporting text and reasoning
// through onDelta as they arrive.
func (client *Client) readStream(ctx context.Context, body io.Reader, onDelta func(Delta)) (*Completion, error) {
	events := newSSEReader(body, client.limits)
	acc := accumulator{limits: client.limits}
	for {
		data, err := events.Next()
		if err != nil {
			switch {
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case errors.Is(err, io.EOF):
				return nil, &Error{Kind: KindTruncated, Message: "stream ended before [DONE]"}
			}
			if e, ok := errors.AsType[*Error](err); ok {
				return nil, e
			}
			return nil, &Error{Kind: KindUnreachable, Message: err.Error()}
		}
		if string(data) == "[DONE]" {
			return acc.completion(), nil
		}

		var c chunk
		if err := json.Unmarshal(data, &c); err != nil {
			return nil, &Error{Kind: KindProtocol, Message: "malformed chunk: " + err.Error()}
		}
		if c.Error != nil {
			return nil, c.Error.toError()
		}
		if err := acc.add(&c, onDelta); err != nil {
			return nil, err
		}
	}
}

// streamedCall accumulates fragments without copying the entire prefix on each delta.
type streamedCall struct {
	ToolCall
	args strings.Builder
}

// accumulator assembles a Completion from chunks.
type accumulator struct {
	limits    responseLimits
	content   strings.Builder
	reasoning strings.Builder
	details   []ReasoningDetail
	calls     map[int][]*streamedCall // index order; reused/missing indices keep arrival order
	finish    string
	usage     *Usage
}

func (a *accumulator) add(c *chunk, onDelta func(Delta)) error {
	if c.Usage != nil {
		a.usage = c.Usage
	}
	if len(c.Choices) == 0 {
		return nil
	}
	choice := c.Choices[0]
	if choice.FinishReason != "" {
		a.finish = choice.FinishReason
	}

	delta := choice.Delta
	reasoning := delta.Reasoning
	if reasoning == "" {
		reasoning = detailsText(delta.ReasoningDetails)
	}
	if reasoning != "" {
		a.reasoning.WriteString(reasoning)
		onDelta(Delta{Kind: DeltaReasoning, Text: reasoning})
	}
	for _, d := range delta.ReasoningDetails {
		var err error
		a.details, err = mergeDetail(a.details, d)
		if err != nil {
			return err
		}
	}
	if delta.Content != "" {
		a.content.WriteString(delta.Content)
		onDelta(Delta{Kind: DeltaText, Text: delta.Content})
	}
	for _, f := range delta.ToolCalls {
		if err := a.addToolCall(f); err != nil {
			return err
		}
	}
	return nil
}

func (a *accumulator) addToolCall(f toolCallDelta) error {
	if a.calls == nil {
		a.calls = make(map[int][]*streamedCall)
	}
	calls := a.calls[f.Index]
	var call *streamedCall
	if len(calls) > 0 {
		call = calls[len(calls)-1]
	}
	// A new id under a used index is another call: endpoints that omit the
	// required index would otherwise merge distinct calls into one.
	if call == nil || (f.ID != "" && call.ID != "" && f.ID != call.ID) {
		call = &streamedCall{ToolCall: ToolCall{Type: "function"}}
		a.calls[f.Index] = append(calls, call)
	}
	if call.ID == "" {
		call.ID = f.ID
	}
	if call.Function.Name == "" {
		call.Function.Name = f.Function.Name
	}
	return a.limits.appendArguments(&call.args, f.Function.Arguments)
}

func (a *accumulator) completion() *Completion {
	c := &Completion{
		Content:          a.content.String(),
		Reasoning:        a.reasoning.String(),
		ReasoningDetails: a.details,
		FinishReason:     a.finish,
		Usage:            a.usage,
	}
	for _, index := range slices.Sorted(maps.Keys(a.calls)) {
		for _, p := range a.calls[index] {
			call := p.ToolCall
			call.Function.Arguments = p.args.String()
			if call.ID == "" {
				call.ID = "call_" + rand.Text()
			}
			c.ToolCalls = append(c.ToolCalls, call)
		}
	}
	return c
}

// Streamed reasoning details are fragments of blocks identified by index and
// type: their payload strings concatenate, other fields take the latest
// value.
var detailPayloads = []string{"text", "summary", "data"}

func mergeDetail(details []ReasoningDetail, fragment ReasoningDetail) ([]ReasoningDetail, error) {
	for _, key := range []string{"index", "type"} {
		if value, ok := fragment[key]; ok {
			switch value.(type) {
			case nil, bool, float64, string:
			default:
				return nil, &Error{Kind: KindProtocol, Message: "malformed reasoning detail " + key}
			}
		}
	}
	for _, d := range slices.Backward(details) {
		if d["index"] == fragment["index"] && d["type"] == fragment["type"] {
			for key, value := range fragment {
				if prev, ok := d[key].(string); ok && slices.Contains(detailPayloads, key) {
					next, _ := value.(string)
					d[key] = prev + next
				} else if value != nil {
					d[key] = value
				}
			}
			return details, nil
		}
	}
	return append(details, maps.Clone(fragment)), nil
}

// detailsText extracts readable reasoning from details, for models that
// stream reasoning only in structured form.
func detailsText(details []ReasoningDetail) string {
	var b strings.Builder
	for _, d := range details {
		for _, key := range []string{"text", "summary"} {
			if s, ok := d[key].(string); ok {
				b.WriteString(s)
			}
		}
	}
	return b.String()
}
