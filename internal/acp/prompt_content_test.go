package acp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/anesthetised/acplause/internal/jsonrpc"
)

func TestPromptContentValidation(t *testing.T) {
	for _, tt := range []struct {
		name, block, reason string
	}{
		{"audio", `{"type":"audio","mimeType":"audio/wav","data":"AA=="}`, "unsupported content block type"},
		{"custom", `{"type":"_widget","payload":{"text":[]}}`, "unsupported content block type"},
		{"future", `{"type":"future_variant"}`, "unsupported content block type"},
		{"missing text", `{"type":"text"}`, "text is required"},
		{"null text", `{"type":"text","text":null}`, "text is required"},
		{"wrong case", `{"type":"text","Text":"opaque"}`, "text is required"},
		{"wrong case type", `{"Type":"text","text":"x"}`, "content block type is required"},
		{"missing image data", `{"type":"image","mimeType":"image/png"}`, "data is required"},
		{"missing image MIME type", `{"type":"image","data":"AA=="}`, "mimeType is required"},
		{"missing link name", `{"type":"resource_link","uri":"file:///x"}`, "name is required"},
		{"null link name", `{"type":"resource_link","uri":"file:///x","name":null,"Name":"ignored"}`, "name is required"},
		{"missing link URI", `{"type":"resource_link","name":"x","URI":"file:///x"}`, "uri is required"},
		{"relative link", `{"type":"resource_link","uri":"./x","name":"x"}`, "absolute URI"},
		{"missing resource", `{"type":"resource","resource":null}`, "resource is required"},
		{"missing resource contents", `{"type":"resource","resource":{"uri":"file:///x"}}`, "text or blob"},
		{"missing resource URI", `{"type":"resource","resource":{"text":"x"}}`, "uri is required"},
		{"relative resource URI", `{"type":"resource","resource":{"uri":"./x","text":"body"}}`, "absolute URI"},
		{"invalid resource blob", `{"type":"resource","resource":{"uri":"file:///x","blob":"!"}}`, "base64"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var request PromptRequest
			err := jsonrpc.DecodeParams([]byte(`{"sessionId":"s","prompt":[`+tt.block+`]}`), &request)
			if err == nil || jsonrpc.AsError(err).Code != jsonrpc.CodeInvalidParams || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("got %v, want invalid params containing %q", err, tt.reason)
			}
		})
	}
}

func TestPromptContentPreservesExtensions(t *testing.T) {
	const blocks = `[{"type":"text","text":"","Text":false,"annotations":{"audience":["_local","future_role"],"priority":0,"future":{}},"_meta":{"example.test/data":9007199254740993}},{"type":"resource_link","uri":"custom:item#here","name":"","size":18446744073709551615,"icons":[{"src":"https://example.test/icon","theme":"_custom"}]},{"type":"resource_link","uri":"file:///x","name":"x","size":null},{"type":"resource","resource":{"uri":"file:///x","text":"","blob":false}},{"type":"resource","resource":{"uri":"file:///x","blob":"AA==","text":42}}]`
	var request PromptRequest
	if err := jsonrpc.DecodeParams([]byte(`{"sessionId":"s","prompt":`+blocks+`}`), &request); err != nil {
		t.Fatal(err)
	}
	if request.Prompt[0].Text != "" || request.Prompt[3].Resource.Text == nil || request.Prompt[4].Resource.Text != nil {
		t.Fatalf("unexpected projection: %#v", request.Prompt)
	}
	if got, err := json.Marshal(request.Prompt); err != nil || string(got) != blocks {
		t.Fatalf("round trip = %s, %v", got, err)
	}
}

func TestPromptRecovery(t *testing.T) {
	for _, tc := range []struct{ name, block, want string }{
		{"annotations", `{"type":"text","text":"ok","annotations":{"priority":2,"lastModified":false,"audience":[null,"assistant",3,"_new","future"],"_meta":[],"extra":null},"_meta":{"example.test/id":9007199254740993},"Priority":false}`,
			`{"type":"text","text":"ok","annotations":{"audience":["assistant","_new","future"],"extra":null},"_meta":{"example.test/id":9007199254740993},"Priority":false}`},
		{"wrong shapes", `{"type":"text","text":"ok","annotations":false,"_meta":[],"uri":42,"icons":[null]}`, `{"type":"text","text":"ok","uri":42,"icons":[null]}`},
		{"image", `{"type":"image","data":"AA==","mimeType":"image/png","uri":"relative","_meta":false,"annotations":{"audience":true,"priority":null}}`, `{"type":"image","data":"AA==","mimeType":"image/png","annotations":{"priority":null}}`},
		{"link", `{"type":"resource_link","name":"x","uri":"file:///x","title":[],"description":{},"mimeType":false,"size":-1,"icons":[null,{},{"src":"relative"},{"src":"custom:here","sizes":["24x24",2,null,"any"],"theme":"_custom","_meta":{"k":null},"mimeType":false},{"src":"file:///y","sizes":[false],"theme":0,"_meta":[],"other":3}]}`,
			`{"type":"resource_link","name":"x","uri":"file:///x","icons":[{"src":"custom:here","sizes":["24x24","any"],"theme":"_custom","_meta":{"k":null}},{"src":"file:///y","sizes":[],"other":3}]}`},
		{"list types", `{"type":"resource_link","name":"x","uri":"file:///x","size":1.5,"icons":{},"annotations":{"audience":[false],"priority":"1"}}`,
			`{"type":"resource_link","name":"x","uri":"file:///x","annotations":{"audience":[]}}`},
		{"max size", `{"type":"resource_link","name":"x","uri":"file:///x","size":18446744073709551615,"icons":[{"src":"custom:here","sizes":false}]}`,
			`{"type":"resource_link","name":"x","uri":"file:///x","size":18446744073709551615,"icons":[{"src":"custom:here"}]}`},
		{"overflow", `{"type":"resource_link","name":"x","uri":"file:///x","size":18446744073709551616,"icons":[1]}`, `{"type":"resource_link","name":"x","uri":"file:///x","icons":[]}`},
		{"string size", `{"type":"resource_link","name":"x","uri":"file:///x","size":"2"}`, `{"type":"resource_link","name":"x","uri":"file:///x"}`},
		{"resource", `{"type":"resource","resource":{"uri":"file:///z","text":"body","blob":false,"mimeType":0,"_meta":[],"future":1},"_meta":null}`,
			`{"type":"resource","resource":{"uri":"file:///z","text":"body","blob":false,"future":1},"_meta":null}`},
		{"blob", `{"type":"resource","resource":{"uri":"file:///z","blob":"AA==","text":false,"mimeType":[],"_meta":{"nested":null}}}`,
			`{"type":"resource","resource":{"uri":"file:///z","blob":"AA==","text":false,"_meta":{"nested":null}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req PromptRequest
			if err := jsonrpc.DecodeParams([]byte(`{"sessionId":"s","prompt":[`+tc.block+`]}`), &req); err != nil {
				t.Fatal(err)
			}
			got, err := jsonrpc.Marshal(req.Prompt[0])
			if err != nil {
				t.Fatal(err)
			}
			decode := func(data string) any {
				dec := json.NewDecoder(strings.NewReader(data))
				dec.UseNumber()
				var v any
				if err := dec.Decode(&v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			if !reflect.DeepEqual(decode(string(got)), decode(tc.want)) {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPromptRecoveryBounds(t *testing.T) {
	for _, tc := range []struct {
		field          string
		check          func(json.RawMessage) json.RawMessage
		valid, invalid []string
	}{
		{"priority", promptPriority, []string{"-0", "0.001", "0.999999999999999999", "1.00", "10e-1", "0.01E+2", "12e-2"}, []string{"-1e-500", "1.00000000000000001", "1e10", "0.11E+1", "true", `"1"`}},
		{"size", promptSize, []string{"-0", "2.0", "2e1", "18446744073709551615"}, []string{"-1", "0.9", "18446744073709551616", "1e9999", `"0"`}},
		{"uri", promptURI, []string{`"https://[::1]:80/img"`, `"file:///tmp/icon"`, `"custom:item"`}, []string{`"relative"`, `"http://[::::]/img"`, `"broken://%" `, `false`}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			for _, in := range tc.valid {
				if got := tc.check(json.RawMessage(in)); string(got) != in {
					t.Errorf("changed valid %s to %s", in, got)
				}
			}
			for _, in := range tc.invalid {
				if tc.check(json.RawMessage(in)) != nil {
					t.Errorf("kept invalid %s", in)
				}
			}
		})
	}
}
