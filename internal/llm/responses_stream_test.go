package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func responsesEvents(events ...string) io.Reader {
	var s strings.Builder
	for _, event := range events {
		s.WriteString("data: " + strings.ReplaceAll(event, "\n", "\ndata: ") + "\n\n")
	}
	return strings.NewReader(s.String())
}

func TestResponsesStreamAndReplayOrder(t *testing.T) {
	body := responsesEvents(
		`{"type":"response.created"}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"Thinking."}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":"Before."}`,
		`{"type":"response.function_call_arguments.delta","output_index":4,"delta":"{"}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"arg\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":4,"delta":"}"}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"1}"}`,
		`{"type":"response.output_item.done","output_index":4,"item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"second"}}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"first","arguments":"{\"arg\":1}"}}`,
		`{"type":"response.output_item.done","output_index":3,"item":{"type":"reasoning","id":"rs_b","encrypted_content":"opaque-b","summary":[]}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_a","encrypted_content":"opaque-a","summary":[]}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":12,"output_tokens":5,"total_tokens":17,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}}`,
	)
	var deltas []Delta
	c, err := New(Config{}).readResponsesStream(context.Background(), body, func(d Delta) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatal(err)
	}
	wantDeltas := []Delta{{Kind: DeltaReasoning, Text: "Thinking."}, {Kind: DeltaText, Text: "Before."}}
	if !slices.Equal(deltas, wantDeltas) || c.FinishReason != FinishToolCalls || c.Content != "Before." || c.Reasoning != "Thinking." {
		t.Fatalf("completion = %+v, deltas = %v", c, deltas)
	}
	wantCalls := []ToolCall{
		{ID: "call_a", Type: "function", Function: FunctionCall{Name: "first", Arguments: `{"arg":1}`}},
		{ID: "call_b", Type: "function", Function: FunctionCall{Name: "second", Arguments: `{}`}},
	}
	if !slices.Equal(c.ToolCalls, wantCalls) {
		t.Fatalf("calls = %+v, want %+v", c.ToolCalls, wantCalls)
	}
	if u := c.Usage; u == nil || !u.HasPromptTokens || !u.HasCompletionTokens || u.HasCost ||
		u.PromptTokens != 12 || u.CompletionTokens != 5 || u.TotalTokens != 17 ||
		u.PromptDetails.CachedTokens != 3 || u.CompletionDetails.ReasoningTokens != 2 {
		t.Fatalf("usage = %+v", u)
	}

	encoded, err := json.Marshal(c.Message())
	if err != nil {
		t.Fatal(err)
	}
	var restored Message
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	req := Request{Messages: []Message{restored}}
	assertResponsesJSON(t, newResponsesBody(req).Input, `[
		{"type":"reasoning","id":"rs_a","encrypted_content":"opaque-a","summary":[]},
		{"type":"message","role":"assistant","content":"Before."},
		{"type":"function_call","call_id":"call_a","name":"first","arguments":"{\"arg\":1}"},
		{"type":"reasoning","id":"rs_b","encrypted_content":"opaque-b","summary":[]},
		{"type":"function_call","call_id":"call_b","name":"second","arguments":"{}"}
	]`)
	if got := newChatBody(req).Messages[0]; len(got.ReasoningDetails) != 0 || !reflect.DeepEqual(got.ToolCalls, wantCalls) {
		t.Fatalf("chat replay = %+v", got)
	}
}

func TestResponsesStreamFailures(t *testing.T) {
	for _, tt := range []struct {
		name   string
		events []string
		kind   ErrorKind
		msg    string
	}{
		{"failed", []string{`{"type":"response.failed","response":{"error":{"code":"server_error","message":"failed"}}}`}, KindProvider, "server_error: failed"},
		{"error", []string{`{"type":"error","code":"invalid_request_error","message":"bad input"}`}, KindProvider, "invalid_request_error: bad input"},
		{"malformed", []string{`{"type":`}, KindProtocol, "malformed Responses event"},
		{"truncated", []string{`{"type":"response.in_progress"}`}, KindProtocol, "before a terminal event"},
		{"wrong end marker", []string{`[DONE]`}, KindProtocol, "before a terminal event"},
		{"partial call", []string{
			`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
			`{"type":"response.completed","response":{}}`,
		}, KindProtocol, "unfinished function call"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(Config{}).readResponsesStream(t.Context(), responsesEvents(tt.events...), func(Delta) {})
			var api *Error
			if c != nil || !errors.As(err, &api) || api.Kind != tt.kind || !strings.Contains(api.Message, tt.msg) {
				t.Fatalf("got %+v, %v; want %s %q", c, err, tt.kind, tt.msg)
			}
		})
	}
}

func TestResponsesIncomplete(t *testing.T) {
	for reason, finish := range map[string]string{"max_output_tokens": FinishLength, "content_filter": FinishContentFilter} {
		t.Run(reason, func(t *testing.T) {
			body := responsesEvents(
				`{"type":"response.output_text.delta","output_index":0,"delta":"Partial."}`,
				`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"call_a","name":"write","arguments":"{}"}}`,
				`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"`+reason+`"},"usage":{"input_tokens":0}}}`,
			)
			c, err := New(Config{}).readResponsesStream(t.Context(), body, func(Delta) {})
			if err != nil || c.FinishReason != finish || c.Content != "Partial." || len(c.ToolCalls) != 0 ||
				c.Usage == nil || !c.Usage.HasPromptTokens || c.Usage.HasCompletionTokens {
				t.Fatalf("got %+v, %v", c, err)
			}
		})
	}
}

func TestResponsesTerminalOutputFillsUnstreamedText(t *testing.T) {
	body := responsesEvents(
		`{"type":"response.output_text.delta","output_index":0,"delta":"First."}`,
		`{"type":"response.completed","response":{"output":[
			{"type":"message","content":[{"type":"output_text","text":"First. Second."}]},
			{"type":"message","content":[{"type":"refusal","refusal":" I cannot continue."}]}
		]}}`,
	)
	var deltas []Delta
	c, err := New(Config{}).readResponsesStream(t.Context(), body, func(d Delta) { deltas = append(deltas, d) })
	want := []Delta{{Kind: DeltaText, Text: "First."}, {Kind: DeltaText, Text: " Second."},
		{Kind: DeltaText, Text: " I cannot continue."}}
	if err != nil || c.FinishReason != FinishStop || c.Content != "First. Second. I cannot continue." || !slices.Equal(deltas, want) {
		t.Fatalf("got %+v, %v, deltas %v", c, err, deltas)
	}
}
