package acp

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/anesthetised/acplause/internal/jsonrpc"
)

var errUnsupportedSystemPrompt = errors.New("systemPrompt is not supported")

// NewSessionRequest is the params of session/new.
type NewSessionRequest struct {
	Cwd                   string                       `json:"cwd,case:strict"`
	AdditionalDirectories []string                     `json:"additionalDirectories,case:strict"`
	MCPServers            []MCPServer                  `json:"mcpServers,case:strict"`
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions,omitempty,case:strict"`

	// SystemPrompt is captured only to reject non-null values during validation.
	SystemPrompt *json.RawMessage `json:"systemPrompt,omitempty,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (r NewSessionRequest) Validate() error {
	if r.SystemPrompt != nil {
		return errUnsupportedSystemPrompt
	}
	return errors.Join(
		requireAbsolute("cwd", r.Cwd),
		requireAbsoluteAll("additionalDirectories", r.AdditionalDirectories),
		validateMCPServers(r.MCPServers),
		validateInitialConfigOptions(r.ConfigOptions),
	)
}

// NewSessionResponse is the result of session/new.
type NewSessionResponse struct {
	SessionID         string             `json:"sessionId"`
	ConfigOptions     []ConfigOption     `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand `json:"availableCommands,omitempty"`
}

// AvailableCommand advertises an agent command without arguments.
type AvailableCommand struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ResumeSessionRequest is the params of session/resume.
type ResumeSessionRequest struct {
	SessionID             string                       `json:"sessionId,case:strict"`
	Cwd                   string                       `json:"cwd,case:strict"`
	AdditionalDirectories []string                     `json:"additionalDirectories,case:strict"`
	MCPServers            []MCPServer                  `json:"mcpServers,case:strict"`
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions,omitempty,case:strict"`
	ReplayFrom            *ReplayFrom                  `json:"replayFrom,case:strict"`

	// SystemPrompt is captured only to reject non-null values during validation.
	SystemPrompt *json.RawMessage `json:"systemPrompt,omitempty,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (r ResumeSessionRequest) Validate() error {
	if r.SystemPrompt != nil {
		return errUnsupportedSystemPrompt
	}
	var replay error
	if r.ReplayFrom != nil && r.ReplayFrom.Type == "" {
		replay = errors.New("replayFrom.type is required")
	}
	return errors.Join(
		requireSessionID(r.SessionID),
		requireAbsolute("cwd", r.Cwd),
		requireAbsoluteAll("additionalDirectories", r.AdditionalDirectories),
		replay,
		validateMCPServers(r.MCPServers),
		validateInitialConfigOptions(r.ConfigOptions),
	)
}

// ReplayFrom is a history replay cursor.
type ReplayFrom struct {
	Type string `json:"type,case:strict"`
}

// ReplayFromStart replays all retained history.
const ReplayFromStart = "start"

// ResumeSessionResponse is the result of session/resume.
type ResumeSessionResponse struct {
	ConfigOptions     []ConfigOption     `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand `json:"availableCommands,omitempty"`
}

// CloseSessionRequest is the params of session/close.
type CloseSessionRequest struct {
	SessionID string `json:"sessionId,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (r CloseSessionRequest) Validate() error { return requireSessionID(r.SessionID) }

// CloseSessionResponse is the empty result of session/close.
type CloseSessionResponse struct{}

// DeleteSessionRequest is the params of session/delete.
type DeleteSessionRequest struct {
	SessionID string `json:"sessionId,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (r DeleteSessionRequest) Validate() error { return requireSessionID(r.SessionID) }

// DeleteSessionResponse is the empty result of session/delete.
type DeleteSessionResponse struct{}

// CancelSessionNotification is the params of session/cancel.
type CancelSessionNotification struct {
	SessionID string `json:"sessionId,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (n CancelSessionNotification) Validate() error { return requireSessionID(n.SessionID) }

// ListSessionsRequest is the params of session/list. Both fields are
// optional; null and omission are the same.
type ListSessionsRequest struct {
	Cwd    *string `json:"cwd,case:strict"`
	Cursor string  `json:"cursor,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (r ListSessionsRequest) Validate() error {
	if r.Cwd == nil {
		return nil
	}
	return requireAbsolute("cwd", *r.Cwd)
}

// ListSessionsResponse is one page of session/list results. NextCursor is
// omitted on the last page.
type ListSessionsResponse struct {
	Sessions   []SessionInfo `json:"sessions"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

// SessionInfo describes a listed session.
type SessionInfo struct {
	SessionID             string   `json:"sessionId"`
	Cwd                   string   `json:"cwd"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	Title                 string   `json:"title,omitempty"`
	UpdatedAt             string   `json:"updatedAt,omitempty"`
}

// SetSessionTitleRequest names a stored session, including an inactive one.
type SetSessionTitleRequest struct {
	SessionID string `json:"sessionId,case:strict"`
	Title     string `json:"title,case:strict"`
}

// Validate normalizes the title before the agent persists and reports it.
func (r *SetSessionTitleRequest) Validate() error {
	if err := requireSessionID(r.SessionID); err != nil {
		return err
	}
	r.Title = strings.TrimSpace(r.Title)
	if r.Title == "" {
		return errors.New("title must contain non-whitespace text")
	}
	return nil
}

// SetSessionTitleResponse returns the title as stored.
type SetSessionTitleResponse struct {
	Title string `json:"title"`
}

// SetConfigOptionRequest is the params of session/set_config_option.
type SetConfigOptionRequest struct {
	SessionID string          `json:"sessionId,case:strict"`
	ConfigID  string          `json:"configId,case:strict"`
	Type      string          `json:"type,case:strict"`
	Value     json.RawMessage `json:"value,case:strict"`
}

// Config value shapes.
const (
	ConfigValueID      = "id"
	ConfigValueBoolean = "boolean"
)

// Validate implements jsonrpc's params validation.
func (r SetConfigOptionRequest) Validate() error {
	var errs []error
	if r.ConfigID == "" {
		errs = append(errs, errors.New("configId is required"))
	}
	if r.Type == "" {
		errs = append(errs, errors.New("type is required"))
	}
	if r.Value == nil {
		errs = append(errs, errors.New("value is required"))
	}
	return errors.Join(append(errs, requireSessionID(r.SessionID))...)
}

// SetConfigOptionResponse carries the complete option list after a change.
type SetConfigOptionResponse struct {
	ConfigOptions []ConfigOption `json:"configOptions"`
}

// ConfigOption is a select or boolean session setting.
type ConfigOption struct {
	ConfigID     string              `json:"configId"`
	Name         string              `json:"name"`
	Description  string              `json:"description,omitempty"`
	Category     string              `json:"category,omitempty"`
	Type         string              `json:"type"`
	CurrentValue any                 `json:"currentValue"` // string for select, bool for boolean
	Options      []ConfigOptionValue `json:"options,omitempty"`
}

// ConfigOption types and categories.
const (
	ConfigTypeSelect  = "select"
	ConfigTypeBoolean = "boolean"

	CategoryModel        = "model"
	CategorySpeed        = "speed"
	CategoryThoughtLevel = "thought_level"
)

// ConfigOptionValue is a select value, or a labeled group when GroupID is set.
// Groups contain only values; the two shapes cannot be mixed in one options list.
type ConfigOptionValue struct {
	Value       string              `json:"value"`
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	GroupID     string              `json:"groupId,omitempty"`
	Options     []ConfigOptionValue `json:"options,omitempty"`
}

// MarshalJSON keeps value (including the empty placeholder) required on values,
// while group headers carry only the fields defined for groups in ACP v2.
func (v ConfigOptionValue) MarshalJSON() ([]byte, error) {
	if v.GroupID != "" {
		return jsonrpc.Marshal(struct {
			GroupID string              `json:"groupId"`
			Name    string              `json:"name"`
			Options []ConfigOptionValue `json:"options"`
		}{v.GroupID, v.Name, v.Options})
	}
	type value ConfigOptionValue
	return jsonrpc.Marshal(value(v))
}
