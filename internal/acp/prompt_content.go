package acp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/anesthetised/acplause/internal/jsonrpc"
)

// UnmarshalJSON applies receiver recovery only to new prompt blocks. Decoding
// a transcript must never reinterpret historical content as a new submission.
func (r *PromptRequest) UnmarshalJSON(data []byte) error {
	type wire PromptRequest
	return jsonv2.Unmarshal(data, (*wire)(r), json.DefaultOptionsV1(),
		jsonv2.WithUnmarshalers(jsonv2.UnmarshalFunc(decodePromptBlock)))
}

// decodePromptBlock checks the selected variant before ContentBlock reads its
// model-facing fields. Only schema-marked optional fields may be discarded.
func decodePromptBlock(data []byte, b *ContentBlock) error {
	var block promptObject
	if err := json.Unmarshal(data, &block.fields); err != nil {
		return err
	}
	var kind string
	if json.Unmarshal(block.fields["type"], &kind) != nil || kind == "" {
		return errors.New("content block type is required")
	}
	switch kind {
	case ContentText:
		if block.fields["text"].Kind() != '"' {
			return errors.New("text is required")
		}
	case ContentImage:
		if block.fields["data"].Kind() != '"' {
			return errors.New("data is required")
		}
		if block.fields["mimeType"].Kind() != '"' {
			return errors.New("mimeType is required")
		}
		block.optional("uri", promptURI)
	case ContentResourceLink:
		if block.fields["name"].Kind() != '"' {
			return errors.New("name is required")
		}
		if err := block.requireURI("uri"); err != nil {
			return err
		}
		block.optional("title", promptString)
		block.optional("description", promptString)
		block.optional("mimeType", promptString)
		block.optional("size", promptSize)
		block.optional("icons", promptList(promptIcon))
	case ContentResource:
		raw := block.fields["resource"]
		var res promptObject
		if raw.Kind() != '{' || json.Unmarshal(raw, &res.fields) != nil {
			return errors.New("resource is required")
		}
		if err := res.requireURI("resource.uri"); err != nil {
			return err
		}
		if res.fields["text"].Kind() != '"' {
			var blob string
			if res.fields["blob"].Kind() != '"' || json.Unmarshal(res.fields["blob"], &blob) != nil {
				return errors.New("resource must contain a text or blob string")
			}
			decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(blob))
			if _, err := io.Copy(io.Discard, decoder); err != nil {
				return errors.New("resource.blob must be valid base64")
			}
		}
		res.optional("mimeType", promptString)
		res.optional("_meta", promptMeta)
		if res.changed {
			block.fields["resource"] = res.encode(raw)
			block.changed = true
		}
	default:
		return fmt.Errorf("unsupported content block type %q", kind)
	}
	block.optional("annotations", promptAnnotations)
	block.optional("_meta", promptMeta)
	return b.UnmarshalJSON(block.encode(data))
}

// Keep the original JSON unless a field actually needs recovery. Raw values
// preserve extension payloads and integers that would lose precision as floats.
type promptObject struct {
	fields  map[string]json.RawMessage
	changed bool
}

func (o *promptObject) encode(original json.RawMessage) json.RawMessage {
	if !o.changed {
		return original
	}
	// Every member is a complete JSON value from the decoded request.
	data, _ := jsonrpc.Marshal(o.fields)
	return data
}

// Optional fields accept explicit null. A nil return means the field was
// malformed and should be omitted, not converted to a different JSON type.
func (o *promptObject) optional(name string, recoverValue func(json.RawMessage) json.RawMessage) {
	raw := o.fields[name]
	if raw == nil || raw.Kind() == 'n' {
		return
	}
	fixed := recoverValue(raw)
	if fixed == nil {
		delete(o.fields, name)
		o.changed = true
	} else if !bytes.Equal(raw, fixed) {
		o.fields[name] = fixed
		o.changed = true
	}
}

func (o *promptObject) requireURI(name string) error {
	raw := o.fields["uri"]
	if raw == nil || raw.Kind() == 'n' {
		return fmt.Errorf("%s is required", name)
	}
	if promptURI(raw) == nil {
		return fmt.Errorf("%s must be an absolute URI", name)
	}
	return nil
}

func promptURI(raw json.RawMessage) json.RawMessage {
	var uri string
	if json.Unmarshal(raw, &uri) != nil {
		return nil
	}
	u, err := url.Parse(uri)
	if err != nil || !u.IsAbs() {
		return nil
	}
	// url.Parse accepts malformed IPv6 literals that fail wire validation.
	if host := u.Hostname(); strings.Contains(host, ":") {
		if addr, err := netip.ParseAddr(host); err != nil || !addr.Is6() || addr.Zone() != "" || !strings.HasPrefix(u.Host, "[") {
			return nil
		}
	}
	return raw
}

func promptString(raw json.RawMessage) json.RawMessage {
	if raw.Kind() != '"' {
		return nil
	}
	return raw
}

func promptMeta(raw json.RawMessage) json.RawMessage {
	if raw.Kind() != '{' {
		return nil
	}
	return raw
}

func promptSize(raw json.RawMessage) json.RawMessage {
	if _, err := jsonrpc.ParseUnsignedInteger(raw, 64); err != nil {
		return nil
	}
	return raw
}

func promptPriority(raw json.RawMessage) json.RawMessage {
	if raw.Kind() != '0' {
		return nil
	}
	// Compare with 0 and 1 in decimal. Rounding 1.00000000000000001
	// to a double would leave an invalid priority in the raw echo.
	mantissa, exponent, _ := strings.Cut(strings.ToLower(string(raw)), "e")
	whole, fraction, _ := strings.Cut(strings.TrimPrefix(mantissa, "-"), ".")
	digits := strings.TrimRight(whole+fraction, "0")
	if digits == "" {
		return raw
	}
	significant := strings.TrimLeft(digits, "0")
	// ParseInt saturates outside 32 bits, well beyond the line length.
	exp, _ := strconv.ParseInt(exponent, 10, 32)
	point := int64(len(whole)-(len(digits)-len(significant))) + exp
	if raw[0] == '-' || point > 1 || point == 1 && significant != "1" {
		return nil
	}
	return raw
}

func promptAnnotations(raw json.RawMessage) json.RawMessage {
	var a promptObject
	if json.Unmarshal(raw, &a.fields) != nil {
		return nil
	}
	a.optional("audience", promptList(promptString))
	a.optional("lastModified", promptString)
	a.optional("priority", promptPriority)
	a.optional("_meta", promptMeta)
	return a.encode(raw)
}

func promptIcon(raw json.RawMessage) json.RawMessage {
	var icon promptObject
	if json.Unmarshal(raw, &icon.fields) != nil || promptURI(icon.fields["src"]) == nil {
		return nil
	}
	icon.optional("mimeType", promptString)
	icon.optional("theme", promptString)
	icon.optional("sizes", promptList(promptString))
	icon.optional("_meta", promptMeta)
	return icon.encode(raw)
}

// Only audience, icons and sizes opt into skipping individual invalid items.
// An empty list after filtering is still a list.
func promptList(item func(json.RawMessage) json.RawMessage) func(json.RawMessage) json.RawMessage {
	return func(raw json.RawMessage) json.RawMessage {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return nil
		}
		kept := list[:0]
		changed := false
		for _, v := range list {
			fixed := item(v)
			if !bytes.Equal(v, fixed) {
				changed = true
			}
			if fixed != nil {
				kept = append(kept, fixed)
			}
		}
		if !changed {
			return raw
		}
		data, _ := jsonrpc.Marshal(kept)
		return data
	}
}
