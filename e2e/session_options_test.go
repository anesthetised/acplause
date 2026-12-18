package e2e

import (
	"slices"
	"testing"
)

func TestSessionOptionsDiscoveryIsReadOnly(t *testing.T) {
	t.Parallel()
	dir, cwd := t.TempDir(), t.TempDir()
	llm := newMockLLM(t, `{"data":[{"id":"test/model","supported_parameters":["tools","service_tier"]}]}`)
	owner := start(t, llm, withDataDir(dir))
	owner.initialize()
	var fresh struct {
		ConfigOptions     []configOption
		AvailableCommands []struct{ Name string }
	}
	owner.ok("session/options", map[string]any{"cwd": cwd, "sessionId": nil}, &fresh)
	if configByID(t, fresh.ConfigOptions, "model").CurrentValue != "test/model" ||
		configByID(t, fresh.ConfigOptions, "mode").CurrentValue != "build" ||
		len(fresh.AvailableCommands) != 1 || fresh.AvailableCommands[0].Name != "compact" {
		t.Fatalf("new session preview: %+v", fresh)
	}
	owner.sessionNotFound("session/options", map[string]any{"sessionId": "missing", "cwd": cwd})
	owner.fails("session/options", map[string]any{"cwd": cwd, "additionalDirectories": []string{"relative"}}, -32602)

	var created newSessionResult
	owner.ok("session/new", map[string]any{"cwd": cwd, "configOptions": []map[string]any{
		{"configId": "mode", "type": "id", "value": "plan"},
		{"configId": "speed", "type": "boolean", "value": true},
	}}, &created)
	sid := created.SessionID
	// Plan is persisted. Fast mode belongs only to the live session.
	observer := start(t, llm, withDataDir(dir))
	observer.initialize()
	check := func(a *agent, fast bool) {
		t.Helper()
		a.fails("session/options", map[string]any{"sessionId": sid, "cwd": t.TempDir()}, -32602)
		var preview newSessionResult
		a.ok("session/options", map[string]any{"sessionId": sid, "cwd": cwd}, &preview)
		if configByID(t, preview.ConfigOptions, "mode").CurrentValue != "plan" ||
			configByID(t, preview.ConfigOptions, "speed").CurrentValue != fast {
			t.Fatalf("preview (want fast=%t): %+v", fast, preview)
		}
		var list listResult
		a.ok("session/list", nil, &list)
		if len(list.Sessions) != 1 || list.Sessions[0].SessionID != sid || len(a.pending) != 0 {
			t.Fatalf("discovery changed list or emitted updates: %+v, %s", list, a.describePending())
		}
	}
	check(owner, true)
	check(observer, false)
	observer.sessionNotFound("session/set_config_option", modeRequest(sid, "build"))

	// A cold lookup must leave the original window's lease and speed intact.
	llm.enqueue(reply("still here"))
	owner.accepted(owner.prompt(sid, "continue"))
	owner.untilIdle(sid)
	if got := llm.request(0).ServiceTier; got != "priority" {
		t.Fatalf("owner lost fast mode: tier %q", got)
	}
}

func TestInitialConfigOptionsInOrder(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(reply("first"), reply("second"))
	a := start(t, llm, withEnv("ACPLAUSE_DEFAULT_MODEL=test/plain"))
	a.initialize()
	cwd := t.TempDir()
	model := map[string]string{"configId": "model", "type": "id", "value": "test/model"}
	effort := map[string]string{"configId": "reasoning_effort", "type": "id", "value": "high"}

	// The effort is unavailable until the model changes. Do not retry it.
	var created newSessionResult
	a.ok("session/new", map[string]any{"cwd": cwd, "configOptions": []any{effort, model}}, &created)
	sid := created.SessionID
	if configByID(t, created.ConfigOptions, "reasoning_effort").CurrentValue != "default" || len(a.pending) != 0 {
		t.Fatalf("new session: %+v, %s", created, a.describePending())
	}
	a.accepted(a.prompt(sid, "start"))
	updates := a.untilIdle(sid)
	if req := llm.request(0); req.Model != "test/model" || req.Reasoning != nil || len(filter(updates, "config_option_update")) != 0 {
		t.Fatalf("initial model %q, reasoning %+v, updates %v", req.Model, req.Reasoning, kinds(updates))
	}

	// Unknown IDs, disallowed values and mismatched types leave other entries usable.
	var live newSessionResult
	a.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "configOptions": []map[string]any{
		{"configId": "unknown", "type": "id", "value": "ignored"},
		{"configId": "mode", "type": "id", "value": "invalid"},
		{"configId": "reasoning_effort", "type": "boolean", "value": true},
		{"configId": "model", "type": "id", "value": "test/plain"},
	}}, &live)
	if updates := a.untilIdle(sid); len(filter(updates, "config_option_update")) != 0 ||
		configByID(t, live.ConfigOptions, "model").CurrentValue != "test/plain" ||
		configByID(t, live.ConfigOptions, "mode").CurrentValue != "build" {
		t.Fatalf("live resume: %+v, %v", live, kinds(updates))
	}
	a.ok("session/close", map[string]string{"sessionId": sid}, nil)

	var restored newSessionResult
	resp := a.ok("session/resume", map[string]any{
		"sessionId": sid, "cwd": cwd, "replayFrom": map[string]string{"type": "start"},
		"configOptions": []any{model, effort},
	}, &restored)
	replay := a.untilIdle(sid)
	want := []string{"user_message", "agent_message", "replay_complete", "session_info_update", "state_update idle"}
	if !slices.Equal(kinds(replay), want) || replay[len(replay)-1].seq >= resp.seq || len(a.pending) != 0 ||
		configByID(t, restored.ConfigOptions, "reasoning_effort").CurrentValue != "high" {
		t.Fatalf("cold replay: %+v, %v, %s", restored, kinds(replay), a.describePending())
	}
	a.accepted(a.prompt(sid, "continue"))
	a.untilIdle(sid)
	if req := llm.request(1); req.Model != "test/model" || req.Reasoning == nil || req.Reasoning.Effort != "high" {
		t.Fatalf("resumed model %q, reasoning %+v", req.Model, req.Reasoning)
	}
}

func TestInvalidInitialConfigOptionsRejectSetup(t *testing.T) {
	t.Parallel()
	a, sid, cwd := started(t, newMockLLM(t))
	plan := map[string]string{"configId": "mode", "type": "id", "value": "plan"}
	for _, bad := range []map[string]any{
		{"configId": "mode", "type": "id", "value": "build"},
		{"configId": "model", "value": "test/plain"},
		{"configId": "model", "type": "id", "value": true},
		{"configId": "unknown", "type": "_custom", "value": "x"},
	} {
		params := map[string]any{"cwd": cwd, "configOptions": []any{plan, bad}}
		a.fails("session/new", params, -32602)
		params["sessionId"] = sid
		params["replayFrom"] = map[string]string{"type": "start"}
		a.fails("session/resume", params, -32602)
	}
	var list listResult
	a.ok("session/list", nil, &list)
	if len(list.Sessions) != 1 || len(a.pending) != 0 {
		t.Fatalf("rejected setup had side effects: %+v, %s", list, a.describePending())
	}
	var resumed newSessionResult
	a.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd}, &resumed)
	if configByID(t, resumed.ConfigOptions, "mode").CurrentValue != "build" {
		t.Fatalf("rejected setup changed mode: %+v", resumed)
	}
}

func TestExplicitInitialModelWithoutDefault(t *testing.T) {
	t.Parallel()
	dir, cwd := t.TempDir(), t.TempDir()
	first := start(t, newMockLLM(t), withDataDir(dir), withEnv("ACPLAUSE_DEFAULT_MODEL="))
	first.initialize()
	first.fails("session/options", map[string]string{"cwd": cwd}, -32603)
	model := map[string]string{"configId": "model", "type": "id", "value": "test/model"}
	params := map[string]any{"cwd": cwd, "configOptions": []any{model}}
	var created newSessionResult
	first.ok("session/new", params, &created)
	first.stop()

	// A client with a previous catalog can replace a removed model without
	// first obtaining a usable default from session/options.
	llm := newMockLLM(t, `{"data":[{"id":"replacement","supported_parameters":["tools","reasoning"]}]}`)
	second := start(t, llm, withDataDir(dir), withEnv("ACPLAUSE_DEFAULT_MODEL="))
	second.initialize()
	second.fails("session/options", map[string]string{"cwd": cwd, "sessionId": created.SessionID}, -32603)
	params["sessionId"] = created.SessionID
	second.fails("session/resume", params, -32603)
	model["value"] = "replacement"
	params["configOptions"] = []any{model, map[string]string{"configId": "reasoning_effort", "type": "id", "value": "high"}}
	var resumed newSessionResult
	second.ok("session/resume", params, &resumed)
	second.untilIdle(created.SessionID)
	for _, result := range []newSessionResult{resumed, second.newSession(cwd)} {
		if configByID(t, result.ConfigOptions, "model").CurrentValue != "replacement" || configByID(t, result.ConfigOptions, "reasoning_effort").CurrentValue != "high" {
			t.Fatalf("explicit selection: %+v", result)
		}
	}
}
