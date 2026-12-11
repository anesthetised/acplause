package llm

import (
	"strconv"
	"unicode/utf8"
)

// responsesOrder is local metadata for reconstructing the provider's output
// order from the text, reasoning and function calls stored in separate fields.
const responsesOrder = "acplause.responses.output_order"

func isResponsesDetail(d ReasoningDetail) bool {
	return d["type"] == "reasoning" || d["type"] == responsesOrder
}

type responsesBody struct {
	Model           string              `json:"model"`
	Instructions    string              `json:"instructions,omitempty"`
	Input           []any               `json:"input"`
	Tools           []responsesTool     `json:"tools,omitempty"`
	Stream          bool                `json:"stream"`
	Store           bool                `json:"store"`
	Include         []string            `json:"include"`
	MaxOutputTokens uint64              `json:"max_output_tokens,omitempty"`
	Reasoning       *responsesReasoning `json:"reasoning,omitempty"`
	ServiceTier     string              `json:"service_tier,omitempty"`
}

type responsesTool struct {
	Type string `json:"type"`
	Function
	Strict bool `json:"strict"`
}

type responsesReasoning struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary"`
}

type responsesMessage struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type responsesCall struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type responsesOutput struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output any    `json:"output"`
}

type responsesPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

func newResponsesBody(req Request) responsesBody {
	body := responsesBody{
		Model: req.Model, Stream: true, Store: false, Include: []string{"reasoning.encrypted_content"},
		MaxOutputTokens: req.MaxTokens, Input: make([]any, 0, len(req.Messages)),
	}
	if req.ReasoningEffort != "" {
		body.Reasoning = &responsesReasoning{Effort: req.ReasoningEffort, Summary: "auto"}
	}
	if req.Speed == SpeedPriority {
		body.ServiceTier = "priority"
	}
	for _, tool := range req.Tools {
		// Preserve optional properties in existing tool schemas.
		body.Tools = append(body.Tools, responsesTool{Type: tool.Type, Function: tool.Function, Strict: false})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleSystem:
			body.Instructions = joinText(body.Instructions, m.Content)
		case RoleTool:
			body.Input = append(body.Input, responsesOutput{"function_call_output", m.ToolCallID, responsesContent(m, req.Vision)})
		case RoleAssistant:
			body.Input = appendResponsesAssistant(body.Input, m)
		case RoleUser:
			body.Input = append(body.Input, responsesMessage{"message", RoleUser, responsesContent(m, req.Vision)})
		}
	}
	return body
}

func responsesContent(m Message, vision bool) any {
	if len(m.Images) == 0 {
		return m.Content
	}
	if !vision {
		return joinText(m.Content, imagesOmitted)
	}
	parts := make([]responsesPart, 0, 1+len(m.Images))
	if m.Content != "" {
		parts = append(parts, responsesPart{Type: "input_text", Text: m.Content})
	}
	for _, img := range m.Images {
		parts = append(parts, responsesPart{Type: "input_image", ImageURL: img.DataURL(), Detail: "auto"})
	}
	return parts
}

func appendResponsesAssistant(input []any, m Message) []any {
	var reasoning []ReasoningDetail
	var order []any
	for _, d := range m.ReasoningDetails {
		switch d["type"] {
		case "reasoning":
			reasoning = append(reasoning, d)
		case responsesOrder:
			order, _ = d["items"].([]any)
		}
	}
	if len(order) != 0 {
		// Build the ordered projection separately so an old or malformed
		// order record cannot drop any stored text, reasoning or call.
		if ordered := orderedResponsesItems(order, m.Content, reasoning, m.ToolCalls); ordered != nil {
			return append(input, ordered...)
		}
	}
	for _, d := range reasoning {
		input = append(input, d)
	}
	if m.Content != "" {
		input = append(input, responsesMessage{"message", RoleAssistant, m.Content})
	}
	for _, call := range m.ToolCalls {
		input = append(input, responsesCall{"function_call", call.ID, call.Function.Name, call.Function.Arguments})
	}
	return input
}

// Order entries are item types for calls and reasoning, and byte lengths
// for assistant text items. Strings survive JSON storage without type changes.
func orderedResponsesItems(order []any, text string, reasoning []ReasoningDetail, calls []ToolCall) []any {
	items := make([]any, 0, len(order))
	for _, entry := range order {
		kind, _ := entry.(string)
		switch kind {
		case "reasoning":
			if len(reasoning) == 0 {
				return nil
			}
			items = append(items, reasoning[0])
			reasoning = reasoning[1:]
		case "function_call":
			if len(calls) == 0 {
				return nil
			}
			call := calls[0]
			items = append(items, responsesCall{"function_call", call.ID, call.Function.Name, call.Function.Arguments})
			calls = calls[1:]
		default:
			n, err := strconv.Atoi(kind)
			if err != nil || n <= 0 || n > len(text) || (n < len(text) && !utf8.RuneStart(text[n])) {
				return nil
			}
			items = append(items, responsesMessage{"message", RoleAssistant, text[:n]})
			text = text[n:]
		}
	}
	if text != "" || len(reasoning) != 0 || len(calls) != 0 {
		return nil
	}
	return items
}
