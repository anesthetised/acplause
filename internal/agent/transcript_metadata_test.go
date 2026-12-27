package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/store"
)

func checkTranscriptJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	decode := func(data string) any {
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		var value any
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if !reflect.DeepEqual(decode(string(got)), decode(want)) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestStoredUpdateExtensions(t *testing.T) {
	for _, row := range []string{
		`{"kind":"user_message","update":{"messageId":"m","content":[{"type":"text","text":"ok","_meta":{"example.test/key":9007199254740993}}],"_meta":{"example.test/outer":{"nested":null}},"MessageId":false}}`,
		`{"kind":"agent_message","update":{"messageId":"a","content":[],"_meta":null,"future":[true]}}`,
		`{"kind":"agent_thought","update":{"messageId":"t","content":[],"_meta":{"example.test/remove":null}}}`,
		`{"kind":"terminal_update","update":{"terminalId":"t","output":{"data":"AA==","_meta":{"example.test/inner":"x"}},"exitStatus":{"exitCode":0,"future":null},"_meta":null,"size":{"cols":80,"rows":24}}}`,
		`{"kind":"compaction_update","update":{"compactionId":"c","status":"completed","_meta":{"example.test/key":[1]},"future":true}}`,
		`{"kind":"tool_call_update","update":{
			"toolCallId":"t","status":"completed","_meta":{"example.test/outer":9007199254740993},
			"locations":[{"path":"/tmp/path","extra":3,"_meta":null}],
			"content":[
				{"type":"content","content":{"type":"text","text":"ok","future":1},
				 "_meta":{"example.test/key":2},"terminalId":false},
				{"type":"session","sessionId":"s","_meta":null},
				{"type":"_widget","content":false,"payload":1},
				{"type":"future","patch":42,"_meta":{}},
				{"type":"terminal","terminalId":"tt","changes":"opaque","_meta":{"example.test/k":0}},
				{"type":"diff","changes":[{"operation":"move","path":"/b","oldPath":"/a","_meta":{"key":1}}],
				 "patch":{"format":"git_patch","text":"diff","_meta":null},"future":[]}
			]}}`,
		`{"kind":"plan_update","update":{"plan":{"type":"items","planId":"p","entries":[]},"_meta":{"example.test/removed":true},"other":42},"planRemoved":true}`,
	} {
		u, err := decodeEntry([]byte(row))
		if err != nil {
			t.Errorf("%s: %v", row, err)
			continue
		}
		t.Run(reflect.TypeOf(u).Name(), func(t *testing.T) {
			back, err := encodeEntry(u)
			if err != nil {
				t.Fatal(err)
			}
			checkTranscriptJSON(t, back, row)
			if _, ok := u.(acp.PlanRemoved); ok {
				wire, err := jsonrpc.Marshal(acp.SessionNotification{SessionID: "s", Update: u})
				if err != nil {
					t.Fatal(err)
				}
				checkTranscriptJSON(t, wire, `{"sessionId":"s","update":{"sessionUpdate":"plan_removed","planId":"p","_meta":{"example.test/removed":true},"other":42}}`)
			}
		})
	}
}

func TestStoredUpdateCannotOverrideIdentity(t *testing.T) {
	for _, row := range []string{
		`{"kind":"agent_message","update":{"messageId":"a","content":[],"session\u0055pdate":"user_message"}}`,
		`{"kind":"future","Kind":"agent_message","update":{"messageId":"a","content":[]}}`,
		`{"kind":"plan_update","planRemoved":true,"update":{"plan":{"type":"items","planId":"a","entries":[]},"planId":"b"}}`,
	} {
		if _, err := decodeEntry([]byte(row)); err == nil {
			t.Errorf("accepted conflicting identity: %s", row)
		}
	}
}

func TestRepairKeepsStoredMetadata(t *testing.T) {
	loaded := store.Loaded{Session: store.Session{ID: "recovered", Cwd: t.TempDir(), State: "running"}, Transcript: [][]byte{
		[]byte(`{"kind":"terminal_update","update":{"terminalId":"t","output":{"data":"YQ==","future":null},"_meta":{"example.test/id":9007199254740993}}}`),
		[]byte(`{"kind":"tool_call_update","update":{"toolCallId":"call","status":"pending","content":[{"type":"terminal","terminalId":"t","_meta":{"example.test/link":1}},{"type":"content","content":{"type":"text","text":"stale"}}],"rawOutput":"stale","extra":{"n":null},"_meta":null}}`),
		[]byte(`{"kind":"compaction_update","update":{"compactionId":"c","status":"in_progress","extra":42,"_meta":{}}}`),
	}}
	s, err := restoreSession(t.Context(), deps{}, newCatalog(nil), &loaded)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, _, rows, _, err := s.pending(nil)
	if err != nil || len(rows) != 3 {
		t.Fatalf("repair: %d rows, %v", len(rows), err)
	}
	for _, row := range rows {
		loaded.Transcript[row.Seq] = row.Data
	}
	loaded.State = "idle"
	restarted, err := restoreSession(t.Context(), deps{}, newCatalog(nil), &loaded)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	for i, want := range []string{
		`{"terminalId":"t","output":{"data":"YQ==","future":null},"exitStatus":{},"_meta":{"example.test/id":9007199254740993}}`,
		`{"toolCallId":"call","status":"failed","content":[{"type":"terminal","terminalId":"t","_meta":{"example.test/link":1}},{"type":"content","content":{"type":"text","text":"` + interrupted + `"}}],"rawOutput":"` + interrupted + `","extra":{"n":null},"_meta":null}`,
		`{"compactionId":"c","status":"failed","error":"acplause exited before compaction finished.","extra":42,"_meta":{}}`,
	} {
		got, err := jsonrpc.Marshal(restarted.transcript[i])
		if err != nil {
			t.Fatal(err)
		}
		checkTranscriptJSON(t, got, want)
	}
}
