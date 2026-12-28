package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOversizedArgumentsDiscardWholeRound(t *testing.T) {
	t.Parallel()
	for _, api := range []string{"chat", "responses"} {
		t.Run(api, func(t *testing.T) {
			testOversizedArguments(t, api)
		})
	}
}

func testOversizedArguments(t *testing.T, api string) {
	llm := newMockLLM(t)
	llm.enqueue(func(s *stream) {
		// Even a complete call earlier in the same round must not run.
		s.toolCall(0, "write", "write_file", `{"path":"unexpected","content":"bad"}`)
		// Valid JSON padded past the limit in separate SSE events.
		padding := strings.Repeat(" ", 4<<20)
		s.toolCall(1, "list", "list_dir", padding, padding, "{}")
		s.finish("tool_calls")
	}, reply("still alive"))
	a, sid, cwd := started(t, llm, withEnv("ACPLAUSE_API="+api))
	a.accepted(a.prompt(sid, "run both tools"))
	updates := a.untilIdle(sid)
	idle := updates[len(updates)-1]
	var data struct{ Kind string }
	if idle.StopReason != "error" || idle.Error == nil || json.Unmarshal(idle.Error.Data, &data) != nil ||
		data.Kind != "protocol" || !strings.Contains(idle.Error.Message, "arguments") || !strings.Contains(idle.Error.Message, "8 MiB") {
		t.Fatalf("expected a protocol error about the arguments, got %+v", idle.Error)
	}
	if llm.requestCount() != 1 || len(filter(updates, "tool_call_update")) != 0 || len(filter(updates, "state_update")) != 2 {
		t.Fatalf("unexpected retry or partial round: %v", kinds(updates))
	}
	if _, err := os.Stat(filepath.Join(cwd, "unexpected")); !os.IsNotExist(err) {
		t.Fatalf("earlier call ran: %v", err)
	}
	a.accepted(a.prompt(sid, "continue"))
	next := a.untilIdle(sid)
	if next[len(next)-1].StopReason != "end_turn" || joinChunks(next, "agent_message_chunk").text != "still alive" {
		t.Fatalf("failed follow-up: %v", kinds(next))
	}
	req := llm.request(1)
	for _, m := range req.Input {
		if m["type"] == "function_call" || m["type"] == "function_call_output" {
			t.Fatal("partial tool round entered Responses history")
		}
	}
	for _, m := range req.Messages {
		if m["tool_calls"] != nil || m["role"] == "tool" {
			t.Fatal("partial tool round entered history")
		}
	}
}
