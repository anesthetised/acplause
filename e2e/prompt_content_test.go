package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPromptContentAdmissionAndReplay(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	llm := newMockLLM(t)
	llm.enqueue(reply("ok"))
	a, sid, cwd := started(t, llm, withDataDir(dir))
	params := func(prompt string) map[string]any {
		return map[string]any{"sessionId": sid, "idempotencyKey": "submission", "prompt": json.RawMessage(prompt)}
	}
	resume := func(a *agent) []update {
		a.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]any{"type": "start"}}, nil)
		return a.untilIdle(sid)
	}
	for _, block := range []string{
		`{"type":"audio","mimeType":"audio/wav","data":"AA=="}`,
		`{"type":"_vendor_block","payload":7}`,
		`{"type":"future_block","payload":7}`,
		`{"type":"resource_link","uri":"relative","name":"x","icons":[null]}`,
		`{"type":"resource","resource":{"uri":"file:///w/x","blob":"!","_meta":false}}`,
		`{"type":"image","data":"AA==","MimeType":"image/png","uri":false}`,
		`{"type":"text","text":null}`,
	} {
		a.fails("session/prompt", params(`[{"type":"text","text":"reject the whole prompt"},`+block+`]`), -32602)
	}
	if got := resume(a); len(got) != 3 || !got[0].is("replay_complete") || !got[1].is("session_info_update") || got[1].Title != "" {
		t.Fatalf("rejected prompts emitted updates or entered replay: %v", kinds(got))
	}
	if got := llm.requestCount(); got != 0 {
		t.Fatalf("rejected prompts made %d model requests", got)
	}

	// Preserve nullable fields and nested extensions byte-for-byte without
	// projecting them into model text, even after a process restart.
	const valid = `[{"type":"text","text":"review this","Text":false,"annotations":{"audience":["_custom","future_role"],"priority":1,"future":true,"_meta":null},"_meta":{"example.test/data":9007199254740993}},` +
		`{"type":"resource_link","uri":"file:///w/x","name":"x","size":0,"title":null,"icons":[{"src":"https://example.test/x","sizes":null,"theme":"_custom","_meta":{"example.test/nested":{"flag":null}}}],"future":{"value":true}},` +
		`{"type":"resource","annotations":null,"resource":{"uri":"file:///w/blob","blob":"AA==","text":42,"_meta":null}}]`
	id, _ := a.accepted(a.request("session/prompt", params(valid)))
	checkUserMessage := func(updates []update) {
		t.Helper()
		users := filter(updates, "user_message")
		if len(users) != 1 || users[0].MessageID != id || string(users[0].Content) != valid {
			t.Fatalf("user message changed: %+v", users)
		}
	}
	checkUserMessage(a.untilIdle(sid))
	if got := llm.request(0).Messages[1]["content"]; got != "review this\n\n[x](file:///w/x)\n\n[binary resource omitted: file:///w/blob]" {
		t.Fatalf("model projection = %q", got)
	}
	a.fails("session/prompt", params(`[{"type":"_vendor_block"}]`), -32602)
	if retry, _ := a.accepted(a.request("session/prompt", params(`[{"type":"text","text":"different valid content"}]`))); retry != id {
		t.Fatalf("retry ID = %q, want %q", retry, id)
	}
	a.stop()

	b := start(t, llm, withDataDir(dir))
	b.initialize()
	checkUserMessage(resume(b))
	if got := llm.requestCount(); got != 1 {
		t.Fatalf("model requests = %d, want 1", got)
	}
}

func TestRecoveredPromptEchoAndRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	llm := newMockLLM(t, imageModelsJSON)
	llm.enqueue(reply("ok"))
	a, sid, cwd := started(t, llm, withDataDir(dir))
	img := promptImage(t, "image/png")
	img["uri"] = "relative"
	input := []any{
		json.RawMessage(`{"type":"text","text":"read","annotations":{"audience":[3,"user",null,"_role"],"priority":1.00000000000000001,"_meta":{"example.test/n":{"id":9007199254740993}}},"_meta":false}`),
		json.RawMessage(`{"type":"resource_link","name":"x","uri":"file:///x","icons":[null,{"src":"relative"},{"src":"test:icon","theme":"future","sizes":["16x16",false,"any"],"extra":null}],"size":-1,"title":null}`),
		json.RawMessage(`{"type":"resource","resource":{"uri":"file:///y","text":"body","mimeType":false,"_meta":[],"future":true}}`),
		img,
	}
	params := imageParams(sid, input)
	params["idempotencyKey"] = "repair"
	id, _ := a.accepted(a.request("session/prompt", params))
	users := filter(a.untilIdle(sid), "user_message")
	if len(users) != 1 || users[0].MessageID != id {
		t.Fatalf("expected one user message: %+v", users)
	}
	echo := users[0].Content
	delete(img, "uri")
	cleanImage, err := json.Marshal(img)
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, echo, `[{"type":"text","text":"read","annotations":{"audience":["user","_role"],"_meta":{"example.test/n":{"id":9007199254740993}}}},`+
		`{"type":"resource_link","name":"x","uri":"file:///x","icons":[{"src":"test:icon","theme":"future","sizes":["16x16","any"],"extra":null}],"title":null},`+
		`{"type":"resource","resource":{"uri":"file:///y","text":"body","future":true}},`+string(cleanImage)+`]`)
	if !strings.Contains(string(echo), "9007199254740993") {
		t.Fatal("lost precision in nested metadata")
	}
	assertImageParts(t, llm.request(0).Messages[1], "read\n\n[x](file:///x)\n\n<resource uri=\"file:///y\">\nbody\n</resource>", img)
	a.stop()

	b := start(t, llm, withDataDir(dir))
	b.initialize()
	b.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}, nil)
	replay := filter(b.untilIdle(sid), "user_message")
	if len(replay) != 1 || replay[0].MessageID != id || string(replay[0].Content) != string(echo) {
		t.Fatalf("recovered echo changed on restart: %+v", replay)
	}
	if retry, _ := b.accepted(b.request("session/prompt", params)); retry != id || llm.requestCount() != 1 {
		t.Fatal("retry inserted the repaired prompt twice")
	}
}
