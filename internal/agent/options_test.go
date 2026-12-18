package agent

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/llm"
)

func TestOptionsAndInitialPreferenceOrdering(t *testing.T) {
	c := startAgentWithConfig(t, t.TempDir(), nil, nil, Config{}, nil)
	c.initialize()
	cwd := t.TempDir()
	query := map[string]any{"cwd": cwd}
	c.fails(acp.MethodSessionOptions, query, jsonrpc.CodeInternalError)
	c.sessionNotFound(acp.MethodSessionOptions, map[string]any{"cwd": cwd, "sessionId": "unknown"})
	c.fails(acp.MethodSessionOptions, map[string]any{"cwd": filepath.Join(cwd, "missing")}, jsonrpc.CodeInvalidParams)

	// An unavailable explicit model cannot bootstrap a session. An effort
	// before the first usable model is ignored, even when the model reasons.
	model := map[string]string{"configId": "model", "type": "id", "value": "no-tools"}
	effort := map[string]string{"configId": "reasoning_effort", "type": "id", "value": "high"}
	setup := map[string]any{"cwd": cwd, "configOptions": []any{effort, model}}
	c.fails(acp.MethodSessionNew, setup, jsonrpc.CodeInternalError)
	model["value"] = "r"
	created := c.send(acp.MethodSessionNew, setup)
	var preview acp.SessionOptionsResponse
	c.ok(acp.MethodSessionOptions, query, &preview)
	if len(preview.ConfigOptions) != 3 || preview.ConfigOptions[0].CurrentValue != "r" || preview.ConfigOptions[1].CurrentValue != effortDefault || len(preview.AvailableCommands) == 0 {
		t.Fatalf("preview overtook initial model choice: %+v", preview)
	}
	if res := c.await(created); res.Error != nil {
		t.Fatal(res.Error)
	}
	sid := c.newSession(cwd)
	query["sessionId"] = sid
	c.fails(acp.MethodSessionOptions, map[string]any{"cwd": t.TempDir(), "sessionId": sid}, jsonrpc.CodeInvalidParams)
	setup["sessionId"] = sid
	setup["configOptions"] = []any{effort, map[string]string{"configId": "mode", "type": "id", "value": "plan"}}
	resumed := c.send(acp.MethodSessionResume, setup)
	c.ok(acp.MethodSessionOptions, query, &preview)
	if res := c.await(resumed); res.Error != nil {
		t.Fatal(res.Error)
	}
	if preview.ConfigOptions[1].CurrentValue != "high" || preview.ConfigOptions[2].CurrentValue != modePlan {
		t.Fatalf("live options: %+v", preview)
	}
	if updates := c.untilIdle(sid); hasKind(updates, "config_option_update") {
		t.Fatal("setup repeated config options as an update")
	}
	c.ok(acp.MethodSessionClose, query, nil)
	var cold acp.SessionOptionsResponse
	c.ok(acp.MethodSessionOptions, query, &cold)
	if !reflect.DeepEqual(cold, preview) {
		t.Fatalf("stored options: %+v, live %+v", cold, preview)
	}
	if _, err := c.agent.session(sid); err == nil {
		t.Fatal("discovery activated a closed session")
	}
	c.ok(acp.MethodSessionOptions, map[string]any{"cwd": cwd}, &preview)
	if preview.ConfigOptions[1].CurrentValue != "high" || preview.ConfigOptions[2].CurrentValue != modeBuild {
		t.Fatalf("new session preference: %+v", preview)
	}
}

func TestInitialOptionsDoNotEscapeFailedSetup(t *testing.T) {
	c := startAgent(t, t.TempDir(), nil, nil)
	c.initialize()
	cwd := t.TempDir()
	sid := c.newSession(cwd)
	entries := []map[string]string{{"configId": "model", "type": "id", "value": "r"}, {"configId": "mode", "type": "id", "value": "plan"}}
	params := map[string]any{"cwd": cwd, "configOptions": entries, "additionalDirectories": []string{filepath.Join(cwd, "missing")}}
	c.fails(acp.MethodSessionNew, params, jsonrpc.CodeInvalidParams)
	params["sessionId"] = sid
	params["replayFrom"] = map[string]string{"type": "start"}
	c.fails(acp.MethodSessionResume, params, jsonrpc.CodeInvalidParams)
	var preview acp.SessionOptionsResponse
	c.ok(acp.MethodSessionOptions, map[string]any{"cwd": cwd}, &preview)
	if len(c.updates) != 0 || preview.ConfigOptions[0].CurrentValue != "m" {
		t.Fatalf("failed setup changed defaults or emitted updates: %+v", preview)
	}
	s, err := c.agent.session(sid)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.ConfigOptions(), preview.ConfigOptions) {
		t.Fatal("failed warm setup changed live settings")
	}
	if m, e, err := c.agent.cfg.Store.Selection(t.Context()); err != nil || m != "" || e != "" {
		t.Fatalf("unexpected preference %q %q, %v", m, e, err)
	}
}

func TestInitialModeAndSpeed(t *testing.T) {
	c := startAgent(t, t.TempDir(), nil, func(context.Context) ([]llm.Model, error) {
		return []llm.Model{{ID: "m", Speed: llm.SpeedPriority}}, nil
	})
	c.initialize()
	cwd := t.TempDir()
	var result acp.NewSessionResponse
	c.ok(acp.MethodSessionNew, map[string]any{"cwd": cwd, "configOptions": []map[string]any{
		{"configId": "speed", "type": "boolean", "value": true}, {"configId": "mode", "type": "id", "value": "plan"},
	}}, &result)
	s, err := c.agent.session(result.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.request(); r.mode != modePlan || r.Speed != llm.SpeedPriority || !strings.Contains(r.Messages[0].Content, "Plan mode") {
		t.Fatalf("initial request: %+v", r)
	}
	params := map[string]any{"cwd": cwd, "sessionId": result.SessionID}
	c.ok(acp.MethodSessionClose, params, nil)
	var preview acp.SessionOptionsResponse
	c.ok(acp.MethodSessionOptions, params, &preview)
	if preview.ConfigOptions[2].CurrentValue != false || preview.ConfigOptions[1].CurrentValue != modePlan {
		t.Fatalf("cold snapshot: %+v", preview)
	}
}
