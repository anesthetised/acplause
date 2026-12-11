package llm

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestResponsesRetriesOnlyRejectedEncryptedReasoning(t *testing.T) {
	const invalid = `{"error":{"code":"invalid_encrypted_content","message":"reasoning could not be decrypted"}}`
	for _, tt := range []struct {
		name      string
		status    int
		errorJSON string
		encrypted bool
		retry     bool
		retryFail bool
	}{
		{"rejected", http.StatusBadRequest, invalid, true, true, false},
		{"different code", http.StatusBadRequest, `{"error":{"code":"invalid_request","message":"invalid_encrypted_content"}}`, true, false, false},
		{"different status", http.StatusUnprocessableEntity, invalid, true, false, false},
		{"no encrypted input", http.StatusBadRequest, invalid, false, false, false},
		{"inside stream", http.StatusOK, invalid, true, false, false},
		{"one repeat even on transient failure", http.StatusBadRequest, invalid, true, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			history := []Message{
				{Role: RoleSystem, Content: "Use the tool."},
				{Role: RoleUser, Content: "Read it."},
				{Role: RoleAssistant, Content: "Reading.", ReasoningDetails: []ReasoningDetail{
					{"type": "reasoning", "id": "rs_summary", "summary": []any{}},
				}, ToolCalls: []ToolCall{{ID: "call_1", Function: FunctionCall{Name: "read", Arguments: "{}"}}}},
				{Role: RoleTool, ToolCallID: "call_1", Content: "result"},
			}
			req := Request{Model: "m", Messages: history, ReasoningEffort: "high",
				Tools: []Tool{FunctionTool("read", "Read it", json.RawMessage(`{"type":"object"}`))}}
			without := jsonBody(t, newResponsesBody(req))
			if tt.encrypted {
				history[2].ReasoningDetails = append(history[2].ReasoningDetails,
					ReasoningDetail{"type": "reasoning", "id": "rs_encrypted", "encrypted_content": "opaque", "summary": []any{}})
			}
			original := jsonBody(t, newResponsesBody(req))

			var attempts atomic.Int32
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				attempt := attempts.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/responses" {
					t.Errorf("request %d: %s %s", attempt, r.Method, r.URL.Path)
				}
				var got map[string]any
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Errorf("decode request %d: %v", attempt, err)
				}
				if attempt == 1 {
					if !reflect.DeepEqual(got, original) {
						t.Errorf("initial request = %v, want %v", got, original)
					}
					if tt.status == http.StatusOK {
						sse(w, data(`{"type":"error","code":"invalid_encrypted_content","message":"stream error"}`))
					} else {
						http.Error(w, tt.errorJSON, tt.status)
					}
					return
				}
				if !reflect.DeepEqual(got, without) {
					t.Errorf("retry modified unrelated request fields: got %v, want %v", got, without)
				}
				if tt.retryFail {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				sse(w, data(`{"type":"response.output_text.delta","output_index":0,"delta":"Recovered."}`),
					data(`{"type":"response.completed","response":{}}`))
			})
			c.api = APIResponses
			var deltas []Delta
			result, err := c.Chat(t.Context(), req, func(d Delta) { deltas = append(deltas, d) })
			if tt.retry && !tt.retryFail {
				if err != nil || result.Content != "Recovered." || len(deltas) != 1 {
					t.Fatalf("completion = %+v, deltas = %v, err = %v", result, deltas, err)
				}
			} else {
				api, ok := errors.AsType[*Error](err)
				status := tt.status
				if tt.status == http.StatusOK {
					status = 0
				}
				if tt.retryFail {
					status = http.StatusServiceUnavailable
				}
				if !ok || api.Status != status || result != nil || len(deltas) != 0 {
					t.Fatalf("completion = %+v, deltas = %v, err = %v; want status %d", result, deltas, err, status)
				}
			}
			wantAttempts := int32(1)
			if tt.retry {
				wantAttempts++
			}
			if n := attempts.Load(); n != wantAttempts {
				t.Fatalf("got %d requests, want %d", n, wantAttempts)
			}
			if after := jsonBody(t, newResponsesBody(req)); !reflect.DeepEqual(after, original) {
				t.Fatalf("retry changed stored history: %v", after)
			}
		})
	}
}

func jsonBody(t *testing.T, body responsesBody) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
