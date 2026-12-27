package e2e

import (
	"strings"
	"testing"
)

func TestSessionTitle(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	llm := newMockLLM(t)
	release := make(chan struct{})
	llm.enqueue(waitFor(release, nil))
	a, sid, cwd := started(t, llm, withDataDir(dir))
	const method = "session/set_title"
	params := func(title any) map[string]any {
		return map[string]any{"sessionId": sid, "title": title, "Title": false, "_meta": map[string]any{"test.dev/n": 1}}
	}
	for _, title := range []any{nil, "", " \t\n", 42} {
		a.fails(method, params(title), -32602)
	}
	a.fails(method, map[string]any{"sessionId": sid, "Title": "ignored"}, -32602)
	a.sessionNotFound(method, map[string]any{"sessionId": "missing", "title": "valid"})

	listed := func(a *agent) sessionInfo {
		t.Helper()
		var list listResult
		a.ok("session/list", map[string]any{"cwd": cwd}, &list)
		if len(list.Sessions) != 1 || list.Sessions[0].SessionID != sid {
			t.Fatalf("unexpected sessions: %+v", list)
		}
		return list.Sessions[0]
	}
	set := func(a *agent, title string, live bool) {
		t.Helper()
		var result struct{ Title string }
		resp := a.ok(method, params(" \t"+title+"\n "), &result)
		if result.Title != title || listed(a).Title != title {
			t.Fatalf("requested %q, got %+v and %+v", title, result, listed(a))
		}
		if live {
			u := a.updateWhere(sid, func(u update) bool { return u.is("session_info_update") && u.Title != "" })
			if u.Title != title || u.UpdatedAt != "" || u.seq >= resp.seq {
				t.Fatalf("title patch: %+v", u)
			}
		}
	}
	before := listed(a)
	set(a, "Проект  <A> & B", true)
	if listed(a).UpdatedAt != before.UpdatedAt {
		t.Fatal("rename changed conversation activity")
	}
	a.accepted(a.prompt(sid, "do not replace my title"))
	a.updateWhere(sid, func(u update) bool { return u.is("agent_message_chunk") })
	set(a, "During work", true)
	close(release)
	turn := a.untilIdle(sid)
	if turn[len(turn)-1].StopReason != "end_turn" || listed(a).Title != "During work" {
		t.Fatalf("rename during turn: %v, %+v", kinds(turn), listed(a))
	}

	b := start(t, llm, withDataDir(dir))
	b.initialize()
	if err := b.fails(method, params("other window"), -32603); !strings.Contains(err.Message, "another") {
		t.Fatalf("missing ownership explanation: %+v", err)
	}
	a.ok("session/close", map[string]any{"sessionId": sid}, nil)
	set(b, "Stored", false)
	b.sessionNotFound("session/prompt", map[string]any{"sessionId": sid, "prompt": []any{}})
	for _, m := range b.pending {
		if m.Method == "session/update" {
			t.Fatal("inactive rename sent an update")
		}
	}
	b.stop()
	a.stop()

	c := start(t, llm, withDataDir(dir))
	c.initialize()
	c.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}, nil)
	replay := c.untilIdle(sid)
	info := filter(replay, "session_info_update")
	if len(info) != 1 || info[0].Title != "Stored" || len(filter(replay, "user_message")) != 1 {
		t.Fatalf("resume: %v, metadata %+v", kinds(replay), info)
	}
	c.ok("session/delete", map[string]any{"sessionId": sid}, nil)
	c.sessionNotFound(method, params("deleted"))
}
