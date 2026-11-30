package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/llm"
)

func TestSpeedSettingSnapshotsModelRounds(t *testing.T) {
	models := func(context.Context) ([]llm.Model, error) {
		return []llm.Model{{ID: "m", Speed: llm.SpeedPriority}, {ID: "nitro", Speed: llm.SpeedNitro}, {ID: "plain"}}, nil
	}
	c := startAgent(t, t.TempDir(), make(scriptedModel), models)
	c.initialize()
	id := c.newSession(t.TempDir())
	s, err := c.agent.session(id)
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"sessionId": id, "configId": configSpeed, "type": acp.ConfigValueBoolean, "value": true}
	checkRequest := func(model string, speed llm.SpeedMode) {
		t.Helper()
		req := s.request().Request
		if req.Model != model || req.Speed != speed {
			t.Fatalf("round uses %q with speed %v, want %q with %v", req.Model, req.Speed, model, speed)
		}
		summary := summaryRequest(req, "", "[]")
		if summary.Model != model || summary.Speed != speed {
			t.Fatalf("summary uses %q with speed %v, want %q with %v", summary.Model, summary.Speed, model, speed)
		}
	}
	checkRequest("m", 0)
	c.ok(acp.MethodSessionSetConfig, params, nil)
	checkRequest("m", llm.SpeedPriority)

	for _, raw := range []any{nil, "true", 1, []any{true}} {
		params["value"] = raw
		c.fails(acp.MethodSessionSetConfig, params, jsonrpc.CodeInvalidParams)
		checkRequest("m", llm.SpeedPriority)
	}
	c.selectModel(id, "m")
	checkRequest("m", llm.SpeedPriority)
	c.selectModel(id, "nitro")
	checkRequest("nitro", 0)
	params["value"] = true
	c.ok(acp.MethodSessionSetConfig, params, nil)
	checkRequest("nitro", llm.SpeedNitro)

	options := c.selectModel(id, "plain")
	if slices.ContainsFunc(options, func(o acp.ConfigOption) bool { return o.ConfigID == configSpeed }) {
		t.Fatalf("plain model advertised fast mode: %+v", options)
	}
	c.fails(acp.MethodSessionSetConfig, params, jsonrpc.CodeInvalidParams)
	checkRequest("plain", 0)
}
