package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResponsesToolLoopAndColdResume(t *testing.T) {
	t.Parallel()
	opts := []option{withEnv("ACPLAUSE_API=responses"), withDataDir(t.TempDir())}
	llm := newMockLLM(t)
	llm.enqueue(func(s *stream) {
		s.reasoning("Read the marker.")
		s.event("response.output_item.done", map[string]any{
			"output_index": 0,
			"item": map[string]any{
				"type": "reasoning", "id": "rs_test", "summary": []any{}, "encrypted_content": "opaque_fixture",
			},
		})
		s.toolCall(1, "call_read", "read_file", `{"pa`, `th":"marker.txt"}`)
		s.finish("tool_calls")
	}, func(s *stream) {
		http.Error(s.w, `{"error":{"code":"invalid_encrypted_content","message":"reasoning could not be decrypted"}}`, http.StatusBadRequest)
	}, callTool("list_dir", `{"path":"."}`), reply("Read and listed."), reply("Resumed."))
	a, sid, cwd := started(t, llm, opts...)
	if err := os.WriteFile(filepath.Join(cwd, "marker.txt"), []byte("tool-marker"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.accepted(a.prompt(sid, "Read the marker, then list the directory."))
	updates := a.untilIdle(sid)
	calls := filter(updates, "tool_call_update")
	thoughts := filter(updates, "agent_thought_chunk")
	if len(calls) != 4 || calls[1].Status != "completed" || calls[1].text() != "tool-marker" ||
		calls[3].Status != "completed" || len(thoughts) != 1 || thoughts[0].text() != "Read the marker." ||
		updates[len(updates)-1].StopReason != "end_turn" {
		t.Fatalf("tool turn: %v", kinds(updates))
	}
	initial := llm.request(0)
	if initial.path != "/responses" || !initial.Stream || initial.Instructions == "" || initial.Store == nil || *initial.Store ||
		!slices.Equal(initial.Include, []string{"reasoning.encrypted_content"}) || len(initial.Messages) != 0 ||
		len(initial.Tools) == 0 || initial.Tools[0]["type"] != "function" || initial.Tools[0]["name"] == nil {
		t.Fatalf("wrong Responses body: %+v", initial)
	}
	assertResponsesToolReplay(t, llm.request(1))
	input := llm.request(2).Input
	if len(input) != 3 || input[1]["type"] != "function_call" || input[1]["call_id"] != "call_read" ||
		input[2]["type"] != "function_call_output" || input[2]["call_id"] != "call_read" || input[2]["output"] != "tool-marker" {
		t.Fatalf("retry lost tool history: %+v", input)
	}
	a.stop()

	b := start(t, llm, opts...)
	b.initialize()
	b.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]any{"type": "start"}}, nil)
	b.untilIdle(sid)
	b.accepted(b.prompt(sid, "Confirm the previous steps."))
	answer := b.updateWhere(sid, func(u update) bool { return u.is("agent_message_chunk") })
	if answer.text() != "Resumed." {
		t.Fatalf("resume answer: %q", answer.text())
	}
	if resumed := b.untilIdle(sid); resumed[len(resumed)-1].StopReason != "end_turn" {
		t.Fatalf("resume updates: %v", kinds(resumed))
	}
	assertResponsesToolReplay(t, llm.request(4))
}

func assertResponsesToolReplay(t *testing.T, req chatRequest) {
	t.Helper()
	items := req.Input
	if req.path != "/responses" || len(items) < 4 ||
		items[1]["type"] != "reasoning" || items[1]["id"] != "rs_test" || items[1]["encrypted_content"] != "opaque_fixture" ||
		items[2]["type"] != "function_call" || items[2]["call_id"] != "call_read" ||
		items[3]["type"] != "function_call_output" || items[3]["call_id"] != "call_read" || items[3]["output"] != "tool-marker" {
		t.Fatalf("wrong Responses history: %+v", items)
	}
}

func TestResponsesCancelPendingTool(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(callTool(testShellName(), testShellArgs(`touch ran`, `[IO.File]::WriteAllText('ran', '')`)), reply("Recovered."))
	a, sid, cwd := started(t, llm, askingUser, withEnv("ACPLAUSE_API=responses"))
	a.accepted(a.prompt(sid, "Run a command."))
	permission := a.permissionRequest()
	a.notify("session/cancel", map[string]any{"sessionId": sid})
	a.cancellation(permission)
	updates := a.untilIdle(sid)
	calls := filter(updates, "tool_call_update")
	if len(calls) != 2 || calls[1].Status != "cancelled" ||
		updates[len(updates)-1].StopReason != "cancelled" || llm.requestCount() != 1 {
		t.Fatalf("cancelled turn: %v", kinds(updates))
	}

	a.accepted(a.prompt(sid, "Continue."))
	a.untilIdle(sid)
	input := llm.request(1).Input
	if len(input) != 4 || input[2]["type"] != "function_call_output" ||
		input[2]["call_id"] != "call_"+testShellName() || input[2]["output"] != "Cancelled by the user." {
		t.Fatalf("cancelled tool result: %+v", input)
	}
	if _, err := os.Stat(filepath.Join(cwd, "ran")); !os.IsNotExist(err) {
		t.Fatalf("cancelled tool ran: %v", err)
	}
}

func TestResponsesCancelStream(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	aborted := make(chan struct{})
	llm.enqueue(waitFor(nil, aborted))
	a, sid, _ := started(t, llm, withEnv("ACPLAUSE_API=responses"))
	a.accepted(a.prompt(sid, "Start streaming."))
	a.updateWhere(sid, func(u update) bool { return u.is("agent_message_chunk") })
	a.notify("session/cancel", map[string]any{"sessionId": sid})
	if updates := a.untilIdle(sid); updates[len(updates)-1].StopReason != "cancelled" {
		t.Fatalf("cancelled response: %v", kinds(updates))
	}
	select {
	case <-aborted:
	case <-time.After(timeout):
		t.Fatal("cancellation did not close the HTTP response")
	}
}

func TestResponsesCompaction(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t, compactionModels)
	a, sid, _ := seedCompaction(t, llm, withEnv("ACPLAUSE_API=responses"))
	llm.enqueue(reply("Earlier work was inspected."), reply("Done."))
	a.accepted(a.prompt(sid, "continue"))
	updates := a.untilIdle(sid)
	compactions := filter(updates, "compaction_update")
	if len(compactions) != 2 || compactions[1].Status != "completed" ||
		updates[len(updates)-1].StopReason != "end_turn" {
		t.Fatalf("compaction lifecycle: %v", kinds(updates))
	}
	summary := llm.request(2)
	if summary.path != "/responses" || summary.MaxOutputTokens != 4096 || summary.MaxTokens != 0 ||
		summary.Instructions == "" || len(summary.Tools) != 0 || len(summary.Input) != 1 {
		t.Fatalf("summary request: %s, max output tokens %d, %d tools, %d items",
			summary.path, summary.MaxOutputTokens, len(summary.Tools), len(summary.Input))
	}
	if next := llm.request(3); !slices.ContainsFunc(next.Input, func(item map[string]any) bool {
		text, _ := item["content"].(string)
		return item["role"] == "assistant" && strings.Contains(text, "Earlier work was inspected.")
	}) {
		t.Fatal("summary missing from the next Responses request")
	}
}
