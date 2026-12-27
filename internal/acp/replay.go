package acp

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
)

// replayFields retains unmodeled members, including _meta patches, as
// immutable JSON. Embedding the fallback leaves typed fields authoritative
// when recovery changes a status, result or terminal exit.
type replayFields struct {
	// Extra holds the unrecognized JSON members of this object.
	Extra *json.RawMessage `json:",embed"`
}

// Exact names keep differently cased extensions out of the known fields.
func unmarshalReplay(data []byte, v any) error {
	return jsonv2.Unmarshal(data, v, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false))
}

// UnmarshalJSON reads only fields belonging to the selected variant.
// Future variants may reuse names like content or patch for unrelated data.
func (c *ToolCallContent) UnmarshalJSON(data []byte) error {
	var tag struct {
		Type string `json:"type,case:strict"`
	}
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	type header struct {
		Type string `json:"type"`
		replayFields
	}
	item := ToolCallContent{Type: tag.Type}
	switch tag.Type {
	case "content":
		var v struct {
			header
			Content ContentBlock `json:"content"`
		}
		if err := unmarshalReplay(data, &v); err != nil {
			return err
		}
		item.Content, item.replayFields = v.Content, v.replayFields
	case "terminal":
		var v struct {
			header
			TerminalID string `json:"terminalId"`
		}
		if err := unmarshalReplay(data, &v); err != nil {
			return err
		}
		item.TerminalID, item.replayFields = v.TerminalID, v.replayFields
	case "diff":
		var v struct {
			header
			Changes []DiffChange `json:"changes"`
			Patch   *DiffPatch   `json:"patch"`
		}
		if err := unmarshalReplay(data, &v); err != nil {
			return err
		}
		item.Changes, item.Patch, item.replayFields = v.Changes, v.Patch, v.replayFields
	default:
		var v header
		if err := unmarshalReplay(data, &v); err != nil {
			return err
		}
		item.replayFields = v.replayFields
	}
	*c = item
	return nil
}
