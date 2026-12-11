package llm

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/anesthetised/acplause/internal/media"
)

func TestResponsesRequest(t *testing.T) {
	body := newResponsesBody(Request{
		Model: "model", MaxTokens: 300, ReasoningEffort: "high", Speed: SpeedPriority,
		Tools: []Tool{FunctionTool("read", "Read a file", json.RawMessage(`{"type":"object"}`))},
		Messages: []Message{
			{Role: RoleSystem, Content: "First."},
			{Role: RoleSystem, Content: "Second."},
			{Role: RoleUser, Content: "Read it."},
			{Role: RoleAssistant, Content: "Checking.", ToolCalls: []ToolCall{
				{ID: "call_one", Function: FunctionCall{Name: "read", Arguments: `{"path":"f"}`}},
			}, ReasoningDetails: []ReasoningDetail{
				{"type": "reasoning.encrypted", "data": "foreign"},
				{"type": "reasoning", "id": "rs_a", "encrypted_content": "opaque", "summary": []any{}},
			}},
			{Role: RoleTool, ToolCallID: "call_one"},
		},
	})
	assertResponsesJSON(t, body, `{
		"model":"model", "max_output_tokens":300, "reasoning":{"effort":"high","summary":"auto"},
		"stream":true, "store":false, "include":["reasoning.encrypted_content"], "service_tier":"priority",
		"instructions":"First.\nSecond.",
		"tools":[{"type":"function","name":"read","description":"Read a file","parameters":{"type":"object"},"strict":false}],
		"input":[
			{"type":"message","role":"user","content":"Read it."},
			{"type":"reasoning","id":"rs_a","encrypted_content":"opaque","summary":[]},
			{"type":"message","role":"assistant","content":"Checking."},
			{"type":"function_call","call_id":"call_one","name":"read","arguments":"{\"path\":\"f\"}"},
			{"type":"function_call_output","call_id":"call_one","output":""}
		]
	}`)
}

func assertResponsesJSON(t *testing.T, got any, want string) {
	t.Helper()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var actual, expected any
	if err := json.Unmarshal(b, &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("invalid expected JSON: %v", err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("got %s\nwant %s", b, want)
	}
}

func TestResponsesInputImagesFollowVision(t *testing.T) {
	img := testImage(t, 1)
	req := Request{Vision: true, Speed: SpeedNitro, Model: "model", Messages: []Message{
		{Role: RoleUser, Images: []media.Image{img}},
		{Role: RoleTool, ToolCallID: "call_image", Content: "Here is the result.", Images: []media.Image{img}},
	}}
	body := newResponsesBody(req)
	if body.Model != "model" || body.ServiceTier != "" {
		t.Fatalf("Nitro was applied: %+v", body)
	}
	imgPart := `{"type":"input_image","image_url":"` + img.DataURL() + `","detail":"auto"}`
	assertResponsesJSON(t, body.Input, `[
		{"type":"message","role":"user","content":[`+imgPart+`]},
		{"type":"function_call_output","call_id":"call_image","output":[
			{"type":"input_text","text":"Here is the result."},`+imgPart+`
		]}
	]`)

	req.Vision = false
	assertResponsesJSON(t, newResponsesBody(req).Input, `[
		{"type":"message","role":"user","content":"`+imagesOmitted+`"},
		{"type":"function_call_output","call_id":"call_image","output":"Here is the result.\n`+imagesOmitted+`"}
	]`)
}
