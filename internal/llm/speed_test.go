package llm

import "testing"

func TestSpeedCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, host string
		model      Model
		want       SpeedMode
	}{
		{"routing variant", "openrouter.ai", Model{ID: "vendor/model:free"}, SpeedNitro},
		{"CometAPI", "api.cometapi.com", Model{ID: "vendor/model"}, SpeedPriority},
		{"OpenAI snapshot", "api.openai.com", Model{ID: "gpt-4o-2024-11-20"}, SpeedPriority},
		{"OpenAI unsupported model", "api.openai.com", Model{ID: "gpt-4.1-nano"}, 0},
		{"invalid snapshot", "api.openai.com", Model{ID: "gpt-4o-2026-13-20"}, 0},
		{"catalog support", "compatible.example", Model{SupportedParameters: []string{"tools", "service_tier"}}, SpeedPriority},
		{"catalog excludes tier", "compatible.example", Model{SupportedParameters: []string{"tools"}}, 0},
		{"unknown metadata", "openrouter.ai.example", Model{ID: "vendor/model"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := speedMode(APIChat, tc.host, tc.model); got != tc.want {
				t.Fatalf("speedMode = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResponsesSpeedCapabilities(t *testing.T) {
	m := Model{ID: "gpt-6.2-sol"}
	for _, host := range []string{"openrouter.ai", "api.cometapi.com"} {
		if got := speedMode(APIResponses, host, m); got != 0 {
			t.Errorf("unadvertised Responses fast mode for %s: %v", host, got)
		}
	}
	m.SupportedParameters = []string{"service_tier"}
	if got := speedMode(APIResponses, "openrouter.ai", m); got != SpeedPriority {
		t.Errorf("Responses priority capability = %v", got)
	}
}
