package acp

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

// SessionOptionsRequest queries a prospective session. A nil SessionID
// requests the defaults for a new session.
type SessionOptionsRequest struct {
	Cwd                   string   `json:"cwd,case:strict"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty,case:strict"`
	SessionID             *string  `json:"sessionId,omitempty,case:strict"`
}

// Validate implements jsonrpc's params validation.
func (r SessionOptionsRequest) Validate() error {
	return errors.Join(
		requireAbsolute("cwd", r.Cwd),
		requireAbsoluteAll("additionalDirectories", r.AdditionalDirectories),
	)
}

// SessionOptionsResponse is an advisory snapshot of the session's settings and commands.
type SessionOptionsResponse struct {
	ConfigOptions     []ConfigOption     `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand `json:"availableCommands,omitempty"`
}

// InitialSessionConfigOption supplies one ordered setting during session setup.
type InitialSessionConfigOption struct {
	ConfigID string          `json:"configId"`
	Type     string          `json:"type"`
	Value    json.RawMessage `json:"value"`
}

// UnmarshalJSON distinguishes missing or null IDs from arbitrary string IDs
// and keeps extension values opaque until the request is validated.
func (o *InitialSessionConfigOption) UnmarshalJSON(data []byte) error {
	var entry struct {
		ConfigID *string         `json:"configId,case:strict"`
		Type     *string         `json:"type,case:strict"`
		Value    json.RawMessage `json:"value,case:strict"`
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return err
	}
	if entry.ConfigID == nil || entry.Type == nil || entry.Value == nil {
		return errors.New("configOptions entries require configId, type and value")
	}
	*o = InitialSessionConfigOption{ConfigID: *entry.ConfigID, Type: *entry.Type, Value: entry.Value}
	return nil
}

// Validate the declared wire type even for unknown IDs. Whether an option
// accepts the value depends on earlier entries and is checked during setup.
func validateInitialConfigOptions(options []InitialSessionConfigOption) error {
	seen := make(map[string]bool, len(options))
	for i, option := range options {
		if seen[option.ConfigID] {
			return fmt.Errorf("configOptions[%d]: duplicate configId", i)
		}
		seen[option.ConfigID] = true
		kind := jsontext.Value(option.Value).Kind()
		switch option.Type {
		case ConfigValueID:
			if kind != '"' {
				return fmt.Errorf("configOptions[%d]: id value must be a string", i)
			}
		case ConfigValueBoolean:
			if kind != 't' && kind != 'f' {
				return fmt.Errorf("configOptions[%d]: boolean value must be a boolean", i)
			}
		default:
			return fmt.Errorf("configOptions[%d]: unsupported value type", i)
		}
	}
	return nil
}
