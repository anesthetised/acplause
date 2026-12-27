package e2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

type sessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

type listResult struct {
	Sessions   []sessionInfo `json:"sessions"`
	NextCursor *string       `json:"nextCursor"`
}

func TestListResumeAndClose(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(reply("Paris."), reply("Still Paris."))
	a, sid, cwd := started(t, llm)
	other := a.newSession(t.TempDir()).SessionID

	messageID, _ := a.accepted(a.prompt(sid, "Capital of France?\nAnswer briefly."))
	turn := a.untilIdle(sid)
	answerID := joinChunks(turn, "agent_message_chunk").id

	// list: most recent first, titles from the first prompt, cwd filter.
	var all, filtered listResult
	a.ok("session/list", map[string]any{}, &all)
	if len(all.Sessions) != 2 || all.Sessions[0].SessionID != sid || all.Sessions[0].Title != "Capital of France?" || all.NextCursor != nil {
		t.Fatalf("session/list: %+v", all)
	}
	a.ok("session/list", map[string]any{"cwd": cwd, "cursor": nil}, &filtered)
	if len(filtered.Sessions) != 1 || filtered.Sessions[0].SessionID != sid {
		t.Fatalf("session/list by cwd: %+v", filtered)
	}

	// Resume with replay sends history, then current metadata and state.
	resp := a.call("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]any{"type": "start"}})
	if resp.Error != nil {
		t.Fatalf("resume: %+v", resp.Error)
	}
	replay := a.untilIdle(sid)
	want := []string{"user_message", "agent_message", "replay_complete", "session_info_update", "state_update idle end_turn"}
	if got := kinds(replay); !slices.Equal(got, want) {
		t.Fatalf("replay: %v", got)
	}
	if replay[0].MessageID != messageID || replay[1].MessageID != answerID || replay[1].text() != "Paris." {
		t.Fatalf("replayed messages: %+v", replay[:2])
	}
	if info := replay[3]; info.Title != filtered.Sessions[0].Title || info.UpdatedAt != filtered.Sessions[0].UpdatedAt {
		t.Fatalf("resume metadata %+v differs from list %+v", info, filtered.Sessions[0])
	}
	if last := replay[len(replay)-1]; last.seq > resp.seq {
		t.Fatal("the resume response must follow the state snapshot")
	}

	// Resume without replay also synchronises metadata and state.
	resp = a.call("session/resume", map[string]any{"sessionId": other, "cwd": a.cwdOf(other, all)})
	current := a.untilIdle(other)
	if resp.Error != nil || !slices.Equal(kinds(current), []string{"session_info_update", "state_update idle"}) || current[1].seq > resp.seq {
		t.Fatalf("resume without replay: %+v, %v", resp.Error, kinds(current))
	}
	if info := current[0]; info.Title != "" || info.UpdatedAt == "" || info.UpdatedAt != all.Sessions[1].UpdatedAt {
		t.Fatalf("untitled session metadata: %+v", info)
	}

	const missing = "Missing<&-字"
	a.sessionNotFound("session/resume", map[string]any{"sessionId": missing, "cwd": cwd})
	prompt := []any{map[string]string{"type": "text", "text": "Hello."}}
	a.sessionNotFound("session/prompt", map[string]any{"sessionId": missing, "prompt": prompt})
	a.sessionNotFound("session/set_config_option", map[string]any{"sessionId": missing, "configId": "model", "type": "id", "value": "test/model"})
	a.ok("session/close", map[string]any{"sessionId": missing}, nil)
	a.fails("session/close", map[string]any{}, -32602)
	a.fails("session/resume", map[string]any{"sessionId": sid, "cwd": "/elsewhere"}, -32602)
	a.fails("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]any{"type": "_checkpoint"}}, -32602)

	a.ok("session/close", map[string]any{"sessionId": sid}, nil)
	a.ok("session/close", map[string]any{"sessionId": sid}, nil)
	a.sessionNotFound("session/prompt", map[string]any{"sessionId": sid, "prompt": prompt})
	a.sessionNotFound("session/set_config_option", map[string]any{"sessionId": sid, "configId": "model", "type": "id", "value": "test/model"})
	// Closing frees the active session; it stays stored and listed until
	// deleted, and can be resumed again.
	var after listResult
	a.ok("session/list", map[string]any{}, &after)
	if len(after.Sessions) != 2 {
		t.Fatalf("session/list after close: %+v", after)
	}
	resp = a.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd}, nil)
	current = a.untilIdle(sid)
	if !slices.Equal(kinds(current), []string{"session_info_update", "state_update idle"}) || current[1].seq > resp.seq {
		t.Fatalf("resume after close: %v", kinds(current))
	}
	if info := current[0]; info.Title != filtered.Sessions[0].Title || info.UpdatedAt != filtered.Sessions[0].UpdatedAt {
		t.Fatalf("restored metadata %+v differs from list %+v", info, filtered.Sessions[0])
	}
	a.accepted(a.prompt(sid, "again"))
	// Finish the turn: stopping the agent mid-request fails the mock LLM.
	if answer := joinChunks(a.untilIdle(sid), "agent_message_chunk"); answer.text != "Still Paris." {
		t.Fatalf("resumed turn: %+v", answer)
	}
}

func (a *agent) sessionNotFound(method string, params map[string]any) {
	a.t.Helper()
	err := a.fails(method, params, -32002)
	var data struct {
		SessionID string `json:"sessionId"`
	}
	if decodeErr := json.Unmarshal(err.Data, &data); decodeErr != nil || data.SessionID != params["sessionId"] {
		a.t.Fatalf("%s: error data = %s (decode error: %v), want sessionId %q", method, err.Data, decodeErr, params["sessionId"])
	}
}

func (a *agent) cwdOf(sid string, list listResult) string {
	for _, s := range list.Sessions {
		if s.SessionID == sid {
			return s.Cwd
		}
	}
	a.t.Fatalf("session %s not listed", sid)
	return ""
}

func TestListPagination(t *testing.T) {
	t.Parallel()
	a := start(t, newMockLLM(t))
	a.initialize()
	cwd := t.TempDir()
	for range 51 {
		a.newSession(cwd)
	}

	var first, second listResult
	a.ok("session/list", map[string]any{}, &first)
	if len(first.Sessions) != 50 || first.NextCursor == nil {
		t.Fatalf("first page: %d sessions, cursor %v", len(first.Sessions), first.NextCursor)
	}
	a.ok("session/list", map[string]any{"cursor": *first.NextCursor}, &second)
	if len(second.Sessions) != 1 || second.NextCursor != nil {
		t.Fatalf("second page: %+v", second)
	}
	if slices.ContainsFunc(first.Sessions, func(s sessionInfo) bool { return s.SessionID == second.Sessions[0].SessionID }) {
		t.Fatal("pages overlap")
	}
	a.fails("session/list", map[string]any{"cursor": "not a cursor!"}, -32602)
}

func TestCloseCancelsTheRunningTurn(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	aborted := make(chan struct{})
	llm.enqueue(waitFor(nil, aborted))
	a, sid, _ := started(t, llm)

	a.accepted(a.prompt(sid, "long"))
	a.updateWhere(sid, func(u update) bool { return u.is("agent_message_chunk") })
	resp := a.call("session/close", map[string]any{"sessionId": sid})
	updates := a.untilIdle(sid)
	if idle := updates[len(updates)-1]; idle.StopReason != "cancelled" || idle.seq > resp.seq {
		t.Fatalf("close must report idle(cancelled) before responding: %+v at line %d, response at %d", idle, idle.seq, resp.seq)
	}
	waitClosed(t, aborted, "the model request was not aborted")
}

func TestConfigOptions(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(reply("one"), reply("two"))
	a := start(t, llm, withEnv("ACPLAUSE_DEFAULT_MODEL=test/plain"))
	a.initialize()
	session := a.newSession(t.TempDir())
	sid := session.SessionID

	model := configByID(t, session.ConfigOptions, "model")
	if len(session.ConfigOptions) != 2 || model.CurrentValue != "test/plain" || model.Category != "model" || !slices.Equal(values(model), []string{"test/model", "test/plain"}) {
		t.Fatalf("model option: %+v", model)
	}
	a.fails("session/set_config_option", map[string]any{"sessionId": sid, "configId": "model", "type": "id", "value": ""}, -32602)

	var res struct {
		ConfigOptions []configOption `json:"configOptions"`
	}
	a.ok("session/set_config_option", map[string]any{"sessionId": sid, "configId": "model", "type": "id", "value": "test/model"}, &res)
	model, effort := configByID(t, res.ConfigOptions, "model"), configByID(t, res.ConfigOptions, "reasoning_effort")
	if model.CurrentValue != "test/model" || !slices.Equal(values(model), []string{"test/model", "test/plain"}) || effort.CurrentValue != "default" || effort.Category != "thought_level" {
		t.Fatalf("after selecting a model: %+v", res.ConfigOptions)
	}
	a.ok("session/set_config_option", map[string]any{"sessionId": sid, "configId": "reasoning_effort", "type": "id", "value": "high"}, &res)
	if configByID(t, res.ConfigOptions, "reasoning_effort").CurrentValue != "high" {
		t.Fatalf("after setting effort: %+v", res.ConfigOptions)
	}
	a.accepted(a.prompt(sid, "think hard"))
	a.untilIdle(sid)
	if req := llm.request(0); req.Model != "test/model" || req.Reasoning == nil || req.Reasoning.Effort != "high" {
		t.Fatalf("request with effort: %+v", req)
	}
	if msgs := llm.request(0).Messages; len(msgs) != 2 || msgs[1]["content"] != "think hard" {
		t.Fatalf("first prompt history: %v", msgs)
	}

	// A model without reasoning drops the dependent option.
	a.ok("session/set_config_option", map[string]any{"sessionId": sid, "configId": "model", "type": "id", "value": "test/plain"}, &res)
	if len(res.ConfigOptions) != 2 || res.ConfigOptions[0].CurrentValue != "test/plain" {
		t.Fatalf("after switching model: %+v", res.ConfigOptions)
	}
	a.accepted(a.prompt(sid, "plain"))
	a.untilIdle(sid)
	if req := llm.request(1); req.Model != "test/plain" || req.Reasoning != nil {
		t.Fatalf("request after switching model: %+v", req)
	}

	for _, bad := range []map[string]any{
		{"configId": "model", "type": "id", "value": "test/notools"},
		{"configId": "reasoning_effort", "type": "id", "value": "high"},
		{"configId": "model", "type": "boolean", "value": true},
		{"configId": "temperature", "type": "id", "value": "1"},
	} {
		bad["sessionId"] = sid
		a.fails("session/set_config_option", bad, -32602)
	}
	a.expectQuiet(func(m *message) bool { return m.Method == "session/update" })
}

func TestSessionRequiresAvailableModels(t *testing.T) {
	t.Parallel()
	for _, catalog := range []string{`{"data":[]}`, `{"data":[{"id":"test/notools","supported_parameters":["temperature"]}]}`, `invalid JSON`} {
		t.Run(catalog, func(t *testing.T) {
			t.Parallel()
			llm := newMockLLM(t, catalog)
			a := start(t, llm)
			a.initialize()
			e := a.fails("session/new", map[string]any{"cwd": t.TempDir()}, -32603)
			if !strings.Contains(e.Message, "model") {
				t.Fatalf("unhelpful catalog error: %+v", e)
			}
			if json.Valid([]byte(catalog)) && !strings.Contains(e.Message, "ACPLAUSE_DEFAULT_MODEL") {
				t.Fatalf("empty usable catalog needs launcher guidance: %+v", e)
			}
			var res listResult
			a.ok("session/list", map[string]any{}, &res)
			if len(res.Sessions) != 0 || llm.requestCount() != 0 {
				t.Fatal("failed session creation left a session or contacted chat completions")
			}
		})
	}
}

func configByID(t *testing.T, options []configOption, id string) configOption {
	t.Helper()
	for _, o := range options {
		if o.ConfigID == id {
			return o
		}
	}
	t.Fatalf("no %s option in %+v", id, options)
	return configOption{}
}

func values(o configOption) []string {
	var vs []string
	for _, v := range o.Options {
		vs = append(vs, v.Value)
	}
	return vs
}

func TestSessionInfoUpdateFollowsActivity(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	release := make(chan struct{})
	llm.enqueue(func(s *stream) {
		select {
		case <-release:
		case <-s.r.Context().Done():
			return
		}
		s.toolCall(0, "plan", "update_plan", `{"entries":[{"content":"Answer","priority":"medium","status":"completed"}]}`)
		s.finish("tool_calls")
	}, reply("one"), reply("two"))
	a, sid, cwd := started(t, llm)
	checkList := func(patch update) {
		t.Helper()
		var list listResult
		a.ok("session/list", map[string]any{"cwd": cwd}, &list)
		if len(list.Sessions) != 1 || list.Sessions[0].SessionID != sid ||
			list.Sessions[0].Title != "First question" || list.Sessions[0].UpdatedAt != patch.UpdatedAt {
			t.Fatalf("list %+v differs from metadata patch %+v", list, patch)
		}
	}
	var last time.Time
	checkPatch := func(patch update, title string) {
		t.Helper()
		at, err := time.Parse(time.RFC3339Nano, patch.UpdatedAt)
		if patch.Title != title || err != nil || patch.UpdatedAt != at.UTC().Format(time.RFC3339Nano) || at.Before(last) {
			t.Fatalf("metadata patch %+v after %v, want title %q and ordered UTC timestamp", patch, last, title)
		}
		last = at
	}

	a.accepted(a.prompt(sid, "First question\nwith detail"))
	first := a.updateWhere(sid, func(u update) bool { return u.is("session_info_update") })
	checkPatch(first, "First question")
	checkList(first) // The insertion save committed before the prompt response.
	close(release)
	turn := a.untilIdle(sid)
	var activity []string
	for i, u := range turn {
		if u.is("session_info_update") {
			checkPatch(u, "")
			if i == 0 {
				t.Fatal("timestamp patch preceded its activity")
			}
			activity = append(activity, turn[i-1].String())
		}
	}
	want := []string{"usage_update", "plan_update", "tool_call_update completed", "usage_update"}
	if !slices.Equal(activity, want) {
		t.Fatalf("timestamp patches followed %v, want %v", activity, want)
	}

	a.accepted(a.prompt(sid, "Second question"))
	second := filter(a.untilIdle(sid), "session_info_update")
	if len(second) != 2 {
		t.Fatalf("later prompt metadata: %+v", second)
	}
	checkPatch(second[0], "")
	checkPatch(second[1], "")
	checkList(second[1]) // Model output was saved before the turn became idle.
}

func TestSessionFieldsAndListFilter(t *testing.T) {
	t.Parallel()
	a := start(t, newMockLLM(t))
	a.initialize()
	cwd, other := t.TempDir(), t.TempDir()
	path, _ := json.Marshal(cwd)
	extra, _ := json.Marshal(other)
	var created newSessionResult
	a.ok("session/new", json.RawMessage(`{"cwd":`+string(path)+`,"Cwd":`+string(extra)+`}`), &created)
	a.newSession(other)
	var list listResult
	a.ok("session/list", map[string]any{"cwd": cwd, "Cwd": false}, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].SessionID != created.SessionID {
		t.Fatalf("filtered sessions: %+v", list)
	}
	for _, params := range []map[string]any{{}, {"cwd": nil}} {
		a.ok("session/list", params, &list)
		if len(list.Sessions) != 2 {
			t.Fatalf("unfiltered sessions: %+v", list)
		}
	}
	a.fails("session/list", map[string]any{"cwd": ""}, -32602)
	a.fails("session/list", map[string]any{"cwd": "relative"}, -32602)

	sid, _ := json.Marshal(created.SessionID)
	var result newSessionResult
	a.ok("session/set_config_option", json.RawMessage(`{"sessionId":`+string(sid)+`,"configId":"mode","type":"id","value":"plan","Value":"build"}`), &result)
	if got := configByID(t, result.ConfigOptions, "mode").CurrentValue; got != "plan" {
		t.Fatalf("unexpected mode %v", got)
	}
}
