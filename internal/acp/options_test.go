package acp

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/anesthetised/acplause/internal/jsonrpc"
)

func TestSessionOptionsRequest(t *testing.T) {
	dir := t.TempDir()
	cwd, _ := json.Marshal(dir)
	base := `{"cwd":` + string(cwd)
	for _, suffix := range []string{`}`, `,"sessionId":null}`, `,"SessionId":"ignored","mcpServers":42,"future":true}`} {
		var req SessionOptionsRequest
		if err := jsonrpc.DecodeParams([]byte(base+suffix), &req); err != nil || req.Cwd != dir || req.SessionID != nil {
			t.Errorf("new session options %s: %+v, %v", suffix, req, err)
		}
	}
	var req SessionOptionsRequest
	params := base + `,"sessionId":"s","additionalDirectories":[` + string(cwd) + `]}`
	if err := jsonrpc.DecodeParams([]byte(params), &req); err != nil || req.SessionID == nil || *req.SessionID != "s" ||
		len(req.AdditionalDirectories) != 1 || req.AdditionalDirectories[0] != dir {
		t.Fatalf("existing session options: %+v, %v", req, err)
	}

	for _, params := range []string{
		`{}`, `{"cwd":"relative"}`, `{"Cwd":` + string(cwd) + `}`,
		base + `,"sessionId":42}`, base + `,"additionalDirectories":{}}`,
		base + `,"additionalDirectories":["relative"]}`, base + `,"additionalDirectories":[null]}`,
	} {
		err := jsonrpc.DecodeParams([]byte(params), &SessionOptionsRequest{})
		if err == nil || jsonrpc.AsError(err).Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%s: want invalid params, got %v", params, err)
		}
	}
}

func TestInitialConfigOptions(t *testing.T) {
	cwd, _ := json.Marshal(t.TempDir())
	base := `{"cwd":` + string(cwd) + `,"sessionId":"s","ConfigOptions":42`
	for _, suffix := range []string{`}`, `,"configOptions":[]}`, `,"configOptions":null}`} {
		for _, req := range []any{&NewSessionRequest{}, &ResumeSessionRequest{}} {
			if err := jsonrpc.DecodeParams([]byte(base+suffix), req); err != nil {
				t.Errorf("%T %s: %v", req, suffix, err)
			}
		}
	}

	params := []byte(base + `,"configOptions":[
		{"configId":"model","type":"boolean","value":false,"Type":42,"future":true},
		{"configId":"_other","type":"id","value":"x","_meta":{"foo":1}},
		{"configId":"","type":"id","value":""}
	]}`)
	want := []InitialSessionConfigOption{
		{ConfigID: "model", Type: ConfigValueBoolean, Value: json.RawMessage("false")},
		{ConfigID: "_other", Type: ConfigValueID, Value: json.RawMessage(`"x"`)},
		{ConfigID: "", Type: ConfigValueID, Value: json.RawMessage(`""`)},
	}
	var create NewSessionRequest
	var resume ResumeSessionRequest
	for _, req := range []any{&create, &resume} {
		if err := jsonrpc.DecodeParams(params, req); err != nil {
			t.Fatalf("%T: %v", req, err)
		}
	}
	if !reflect.DeepEqual(create.ConfigOptions, want) || !reflect.DeepEqual(resume.ConfigOptions, want) {
		t.Fatalf("initial options changed: new %+v, resume %+v", create.ConfigOptions, resume.ConfigOptions)
	}
}

func TestInvalidInitialConfigOptions(t *testing.T) {
	cwd, _ := json.Marshal(t.TempDir())
	for _, options := range []string{
		`{}`, `[null]`, `[42]`, `[{}]`,
		`[{"configId":null,"type":"id","value":"x"}]`,
		`[{"ConfigId":"x","type":"id","value":"x"}]`,
		`[{"configId":42,"type":"id","value":"x"}]`,
		`[{"configId":"x","value":"x"}]`,
		`[{"configId":"x","type":null,"value":"x"}]`,
		`[{"configId":"x","type":42,"value":"x"}]`,
		`[{"configId":"x","type":"id"}]`,
		`[{"configId":"x","type":"id","value":null}]`,
		`[{"configId":"x","type":"id","value":true}]`,
		`[{"configId":"x","type":"boolean","value":null}]`,
		`[{"configId":"x","type":"boolean","value":"false"}]`,
		`[{"configId":"x","type":"boolean","value":1}]`,
		`[{"configId":"x","type":"future","value":{}}]`,
		`[{"configId":"x","type":"_custom","value":null}]`,
		`[{"configId":"x","type":"boolean","value":true},{"configId":"\u0078","type":"id","value":"y"}]`,
	} {
		params := []byte(`{"cwd":` + string(cwd) + `,"sessionId":"s","configOptions":` + options + `}`)
		for _, req := range []any{&NewSessionRequest{}, &ResumeSessionRequest{}} {
			err := jsonrpc.DecodeParams(params, req)
			if err == nil || jsonrpc.AsError(err).Code != jsonrpc.CodeInvalidParams {
				t.Errorf("%T %s: want invalid params, got %v", req, options, err)
			}
		}
	}
}

func TestInitialConfigOptionDecodesExtensionBeforeValidation(t *testing.T) {
	var opt InitialSessionConfigOption
	if err := json.Unmarshal([]byte(`{"configId":"x","type":"_custom","value":{"n":1}}`), &opt); err != nil {
		t.Fatal(err)
	}
	if opt.Type != "_custom" || string(opt.Value) != `{"n":1}` {
		t.Fatalf("lost extension: %+v", opt)
	}
}

func TestSessionOptionsEncoding(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{AgentCapabilities{Session: &SessionCapabilities{Options: &Supported{}}}, `{"session":{"options":{}}}`},
		{SessionOptionsResponse{}, `{}`},
		{SessionOptionsResponse{
			ConfigOptions:     []ConfigOption{{ConfigID: "flag", Name: "Flag", Type: ConfigTypeBoolean, CurrentValue: false}},
			AvailableCommands: []AvailableCommand{{Type: "command", Name: "compact", Description: "Compact"}},
		}, `{"configOptions":[{"configId":"flag","name":"Flag","type":"boolean","currentValue":false}],"availableCommands":[{"type":"command","name":"compact","description":"Compact"}]}`},
	} {
		got, err := jsonrpc.Marshal(tc.value)
		if err != nil || string(got) != tc.want {
			t.Errorf("%T: got %s, %v, want %s", tc.value, got, err, tc.want)
		}
	}
}
