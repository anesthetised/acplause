package e2e

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestSpeedOptionRoutesCompletions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, host, model, fastModel, tier string
	}{
		{"catalog metadata", "", "test/model", "test/model", "priority"},
		{"OpenRouter", "openrouter.ai", "test/model:free", "test/model:free:nitro", ""},
		{"CometAPI", "api.cometapi.com", "test/model", "test/model", "priority"},
		{"OpenAI", "api.openai.com", "gpt-5.4", "gpt-5.4", "priority"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			models := `{"data":[{"id":"` + tc.model + `"},{"id":"test/plain","supported_parameters":["tools"]}]}`
			if tc.host == "" {
				models = `{"data":[{"id":"test/model","supported_parameters":["tools","service_tier"]},{"id":"test/plain","supported_parameters":["tools"]}]}`
			}
			llm := newMockLLM(t, models)
			llm.enqueue(reply("standard"), reply("fast"), reply("standard again"))
			env := []string{"ACPLAUSE_DEFAULT_MODEL=" + tc.model}
			if tc.host != "" {
				// An HTTP proxy keeps these provider requests entirely local while
				// the binary sees the production hostname in its configured URL.
				env = append(env, "ACPLAUSE_BASE_URL=http://"+tc.host, "HTTP_PROXY="+llm.srv.URL, "NO_PROXY=")
			}
			a := start(t, llm, withEnv(env...))
			a.initialize()
			cwd := t.TempDir()
			s := a.newSession(cwd)
			checkSpeed := func(options []configOption, want bool) {
				t.Helper()
				speed := configByID(t, options, "speed")
				if speed.Type != "boolean" || speed.Category != "speed" || speed.CurrentValue != want || speed.Options != nil {
					t.Fatalf("speed option = %+v, want boolean %t", speed, want)
				}
			}
			checkSpeed(s.ConfigOptions, false)
			prompt := func(n int, model, tier string) {
				t.Helper()
				a.accepted(a.prompt(s.SessionID, "Test speed"))
				a.untilIdle(s.SessionID)
				if got := llm.request(n); got.Model != model || got.ServiceTier != tier {
					t.Fatalf("request %d sent model %q, tier %q; want %q, %q", n, got.Model, got.ServiceTier, model, tier)
				}
			}
			set := func(value bool) {
				t.Helper()
				id := a.request("session/set_config_option", map[string]any{"sessionId": s.SessionID, "configId": "speed", "type": "boolean", "value": value})
				update := a.take(func(m *message) bool { return m.Method == "session/update" })
				reply := a.response(id)
				var result newSessionResult
				var params struct{ Update json.RawMessage }
				if decodeUpdate(t, update).SessionUpdate != "config_option_update" || reply.Error != nil ||
					update.seq >= reply.seq || json.Unmarshal(reply.Result, &result) != nil || json.Unmarshal(update.Params, &params) != nil ||
					!bytes.Equal(configSnapshot(t, params.Update), configSnapshot(t, reply.Result)) {
					t.Fatalf("speed setter update = %+v, response = %+v", update, reply)
				}
				checkSpeed(result.ConfigOptions, value)
			}
			prompt(0, tc.model, "")
			a.fails("session/set_config_option", configRequest(s.SessionID, "speed", "true"), -32602)
			a.fails("session/set_config_option", map[string]any{"sessionId": s.SessionID, "configId": "speed", "type": "boolean", "value": nil}, -32602)
			set(true)
			prompt(1, tc.fastModel, tc.tier)
			set(false)
			prompt(2, tc.model, "")
			if tc.host == "" {
				set(true)
				var resumed newSessionResult
				params := map[string]any{"sessionId": s.SessionID, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}
				a.ok("session/resume", params, &resumed)
				a.untilIdle(s.SessionID)
				checkSpeed(resumed.ConfigOptions, true)
				a.ok("session/close", map[string]any{"sessionId": s.SessionID}, nil)
				a.ok("session/resume", params, &resumed)
				a.untilIdle(s.SessionID)
				checkSpeed(resumed.ConfigOptions, false)
				set(true)
				var updated newSessionResult
				a.ok("session/set_config_option", configRequest(s.SessionID, "model", "test/plain"), &updated)
				if slices.ContainsFunc(updated.ConfigOptions, func(o configOption) bool { return o.ConfigID == "speed" }) {
					t.Fatalf("speed advertised for a model without tier support: %+v", updated.ConfigOptions)
				}
				a.fails("session/set_config_option", map[string]any{"sessionId": s.SessionID, "configId": "speed", "type": "boolean", "value": true}, -32602)
				a.ok("session/set_config_option", configRequest(s.SessionID, "model", tc.model), &updated)
				checkSpeed(updated.ConfigOptions, false)
			}
		})
	}
}
