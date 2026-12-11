package llm

import (
	"slices"
	"time"
)

// SpeedMode describes how the API requests faster responses for a model.
// Its zero value uses the API's usual routing.
type SpeedMode uint8

// Speed modes for providers that support opting into faster responses.
const (
	SpeedNitro SpeedMode = iota + 1
	SpeedPriority
)

// speedMode uses documented API capabilities where the models list omits
// them. An unrecognized API must explicitly advertise the request parameter.
func speedMode(api API, host string, model Model) SpeedMode {
	switch host {
	case "openrouter.ai":
		// Nitro is a Chat Completions routing variant, including for :free models.
		if api != APIResponses {
			return SpeedNitro
		}
	case "api.cometapi.com":
		// Only the Chat Completions schema documents the priority preference.
		if api != APIResponses {
			return SpeedPriority
		}
	case "api.openai.com":
		if openAIFast(model.ID) {
			return SpeedPriority
		}
	}
	if slices.Contains(model.SupportedParameters, "service_tier") {
		return SpeedPriority
	}
	return 0
}

// openAIFast is based on the Fast pricing table. The OpenAI models API does
// not publish tiers. Dated snapshots use the tier of their model family.
func openAIFast(id string) bool {
	if n := len(id) - len("-2006-01-02"); n > 0 && id[n] == '-' {
		if _, err := time.Parse(time.DateOnly, id[n+1:]); err == nil {
			id = id[:n]
		}
	}
	switch id {
	case "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6-astra", "gpt-6-sol",
		"gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-luna",
		"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna",
		"gpt-5.5", "gpt-5.4", "gpt-5.4-mini", "gpt-5.2", "gpt-5.1",
		"gpt-5", "gpt-5-mini", "gpt-4.1", "gpt-4.1-mini", "gpt-4o", "gpt-4o-mini":
		return true
	}
	return false
}
