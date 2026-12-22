package e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestStalledStreamEndsTheTurnWithATimeoutError(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(func(s *stream) {
		s.text("partial")
		<-s.r.Context().Done() // silence until the agent gives up on the connection
	})
	a, sid, _ := started(t, llm, withEnv("ACPLAUSE_IDLE_TIMEOUT=3s"))
	a.accepted(a.prompt(sid, "hi"))
	updates := a.untilIdle(sid)

	idles := 0
	for _, u := range filter(updates, "state_update") {
		if u.State == "idle" {
			idles++
		}
	}
	idle := updates[len(updates)-1]
	var data struct {
		Kind string `json:"kind"`
	}
	if idles != 1 || idle.State != "idle" || idle.StopReason != "error" || idle.Error == nil || json.Unmarshal(idle.Error.Data, &data) != nil || data.Kind != "timeout" {
		t.Fatalf("stalled stream: %v, error %+v", kinds(updates), idle.Error)
	}
	if !strings.Contains(idle.Error.Message, "no data from the provider for 3s") || !strings.Contains(idle.Error.Message, "ACPLAUSE_IDLE_TIMEOUT") {
		t.Fatalf("missing stream timeout guidance: %q", idle.Error.Message)
	}
	if llm.requestCount() != 1 {
		t.Fatalf("a started stream was replayed: %d requests", llm.requestCount())
	}
}

func TestStreamGetsFullIdleTimeoutAfterHeaders(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(callTool("list_dir", `{"path":"."}`), func(s *stream) {
		// Each wait fits the limit. Together they exceed it.
		time.Sleep(2 * time.Second)
		s.raw("") // flush just the headers
		time.Sleep(2 * time.Second)
		s.text("done")
		s.finish("stop")
	})
	a, sid, _ := started(t, llm, withEnv("ACPLAUSE_API=responses", "ACPLAUSE_IDLE_TIMEOUT=3s"))
	a.accepted(a.prompt(sid, "List the directory and confirm."))
	updates := a.untilIdle(sid)
	calls, chunks := filter(updates, "tool_call_update"), filter(updates, "agent_message_chunk")
	if len(calls) != 2 || calls[1].Status != "completed" || len(chunks) != 1 || chunks[0].text() != "done" ||
		updates[len(updates)-1].StopReason != "end_turn" || llm.requestCount() != 2 {
		t.Fatalf("delayed response: %v, requests %d", kinds(updates), llm.requestCount())
	}
}
