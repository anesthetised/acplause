// Package llm is a client for OpenAI-compatible Chat Completions APIs,
// tuned for OpenRouter: streamed responses, tool calls, reasoning and usage
// accounting.
package llm

import (
	"encoding/json"
	"math"

	"github.com/anesthetised/acplause/internal/media"
)

// Message roles.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Request is one chat completion request.
type Request struct {
	Model    string
	Messages []Message
	Tools    []Tool
	// MaxTokens caps output, including reasoning. Zero leaves the provider default.
	MaxTokens uint64
	// ReasoningEffort is sent as reasoning.effort when non-empty.
	ReasoningEffort string
	Speed           SpeedMode
	// Vision says the model is known to accept images. Without it, attached
	// images are replaced by a textual marker in the request.
	Vision bool
}

// Message is a chat message as stored in the history. It is not sent upstream
// as is: see wireMessages.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// LocalCommand records a command recognized from the original prompt
	// structure. It survives storage but is never sent to the provider.
	LocalCommand string `json:"local_command,omitempty"`
	// Images attached to a user message or tool result. Absent in text-only
	// and older rows.
	Images []media.Image `json:"images,omitempty"`
	// Reasoning output of an assistant turn, passed back so models that
	// require it can continue their reasoning across tool calls.
	Reasoning        string            `json:"reasoning,omitempty"`
	ReasoningDetails []ReasoningDetail `json:"reasoning_details,omitempty"`
}

// ReasoningDetail is one structured reasoning block, kept verbatim.
type ReasoningDetail map[string]any

// ToolCall is a model's request to call a tool.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall names the tool and carries its JSON-encoded arguments, which
// the model may have produced invalid.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Tool declares a function the model may call.
type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

// Function describes a callable tool.
type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// FunctionTool builds a Tool of type function.
func FunctionTool(name, description string, parameters json.RawMessage) Tool {
	return Tool{Type: "function", Function: Function{Name: name, Description: description, Parameters: parameters}}
}

// Delta is a piece of streamed output.
type Delta struct {
	Kind DeltaKind
	Text string
}

// DeltaKind tells answer text from reasoning.
type DeltaKind int

// Delta kinds.
const (
	DeltaText DeltaKind = iota
	DeltaReasoning
)

// Finish reasons, as normalised by OpenRouter.
const (
	FinishStop          = "stop"
	FinishLength        = "length"
	FinishToolCalls     = "tool_calls"
	FinishContentFilter = "content_filter"
	FinishError         = "error"
)

// Completion is a fully received response.
type Completion struct {
	Content          string
	Reasoning        string
	ReasoningDetails []ReasoningDetail
	ToolCalls        []ToolCall
	FinishReason     string
	Usage            *Usage
}

// Message returns the assistant message to append to the history.
func (c *Completion) Message() Message {
	m := Message{Role: RoleAssistant, Content: c.Content, ToolCalls: c.ToolCalls}
	if len(c.ReasoningDetails) > 0 {
		m.ReasoningDetails = c.ReasoningDetails
	} else {
		m.Reasoning = c.Reasoning
	}
	return m
}

// Usage is OpenRouter's usage accounting for one request.
type Usage struct {
	PromptTokens     uint64  `json:"prompt_tokens"`
	CompletionTokens uint64  `json:"completion_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	Cost             float64 `json:"cost"`
	// HasPromptTokens distinguishes an explicit count, including zero, from
	// absent/null input accounting. Constructed values must set it explicitly.
	HasPromptTokens bool `json:"-"`
	// HasCompletionTokens records the same presence for output accounting.
	HasCompletionTokens bool `json:"-"`
	// HasCost records presence, not validity; use ReportedCost for enforcement.
	HasCost       bool `json:"-"`
	PromptDetails struct {
		CachedTokens uint64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionDetails struct {
		ReasoningTokens uint64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// UnmarshalJSON keeps legacy numeric fields while recording whether the
// provider actually supplied each budget metric. Decode into a fresh value
// so missing fields cannot inherit accounting from an earlier response.
func (u *Usage) UnmarshalJSON(data []byte) error {
	type wire Usage
	var next Usage
	fields := struct {
		*wire
		PromptTokens     *uint64  `json:"prompt_tokens"`
		CompletionTokens *uint64  `json:"completion_tokens"`
		Cost             *float64 `json:"cost"`
	}{wire: (*wire)(&next)}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.PromptTokens != nil {
		next.PromptTokens, next.HasPromptTokens = *fields.PromptTokens, true
	}
	if fields.CompletionTokens != nil {
		next.CompletionTokens, next.HasCompletionTokens = *fields.CompletionTokens, true
	}
	if fields.Cost != nil {
		next.Cost, next.HasCost = *fields.Cost, true
	}
	*u = next
	return nil
}

// ReportedTokens requires both input and output counts and a representable
// sum. TotalTokens, cached tokens and reasoning tokens are not added: the
// latter two are subsets, and a provider total cannot fill in missing counts.
func (u *Usage) ReportedTokens() (uint64, bool) {
	if u == nil || !u.HasPromptTokens || !u.HasCompletionTokens || u.PromptTokens > math.MaxUint64-u.CompletionTokens {
		return 0, false
	}
	return u.PromptTokens + u.CompletionTokens, true
}

// ReportedCost distinguishes free responses from unavailable/invalid cost.
// Nonfinite or negative accounting cannot authorize further budgeted work.
func (u *Usage) ReportedCost() (float64, bool) {
	if u == nil || !u.HasCost || u.Cost < 0 || math.IsNaN(u.Cost) || math.IsInf(u.Cost, 0) {
		return 0, false
	}
	return u.Cost, true
}
