package e2e

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// A reader that predates a new storage kind must leave the session intact
// for a version that understands it.
func TestUnknownTranscriptKindSurvivesFailedResume(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	llm := newMockLLM(t)
	a, sid, cwd := started(t, llm, withDataDir(dir))
	a.stop()
	db, err := sql.Open("sqlite", filepath.Join(dir, "acplause.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A partial restore would repair the pending tool before encountering
	// the unreadable entry. Neither row may change on a failed resume.
	rows := []string{
		`{"kind":"tool_call_update","update":{"toolCallId":"c","status":"pending"}}`,
		`{"kind":"future_update","update":{"payload":{"value":9007199254740993}}}`,
	}
	if _, err := db.Exec(`UPDATE sessions SET state='running' WHERE id=?`, sid); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if _, err := db.Exec(`INSERT INTO transcript(session_id,seq,data) VALUES(?,?,?)`, sid, i, row); err != nil {
			t.Fatal(err)
		}
	}
	b := start(t, llm, withDataDir(dir))
	b.initialize()
	failure := b.fails("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}, -32602)
	if strings.Contains(failure.Message, "future_update") || !strings.Contains(failure.Message, "unknown stored update kind") {
		t.Fatalf("unexpected resume diagnostic: %s", failure.Message)
	}
	// Check before stopping the process so shutdown cannot release the lease.
	var state, owner string
	var lease int64
	if err := db.QueryRow(`SELECT state,owner,lease_until FROM sessions WHERE id=?`, sid).Scan(&state, &owner, &lease); err != nil || state != "running" || owner != "" || lease != 0 {
		t.Fatalf("failed resume changed state or kept ownership: %q, %q, %d, %v", state, owner, lease, err)
	}
	for i, row := range rows {
		var got string
		if err := db.QueryRow(`SELECT data FROM transcript WHERE session_id=? AND seq=?`, sid, i).Scan(&got); err != nil || got != row {
			t.Fatalf("transcript row %d changed: %q, %v", i, got, err)
		}
	}
}

func TestStoredACPExtensionsOnReplay(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	llm := newMockLLM(t)
	a, sid, cwd := started(t, llm, withDataDir(dir))
	a.stop()
	db, err := sql.Open("sqlite", filepath.Join(dir, "acplause.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Simulate a newer writer using the same storage kinds. Its data is ACP
	// history and must not go through MCP projection during replay.
	const fields = `"toolCallId":"c","status":"completed","_meta":{"example.test/clear":null,"example.test/value":{"id":9007199254740993}},"future":false,"content":[` +
		`{"type":"content","content":{"type":"text","text":"restored","_meta":{"example.test/a":[null]}},"_meta":null},` +
		`{"type":"session","sessionId":"child","_meta":{"example.test/x":1}},` +
		`{"type":"_widget","content":false,"changes":42,"_meta":{"example.test/unknown":true}}]`
	if _, err := db.Exec(`INSERT INTO transcript(session_id,seq,data) VALUES(?,0,?)`, sid, `{"kind":"tool_call_update","update":{`+fields+`}}`); err != nil {
		t.Fatal(err)
	}
	b := start(t, llm, withDataDir(dir))
	b.initialize()
	b.ok("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}, nil)
	m := b.take(func(m *message) bool { return m.Method == "session/update" && sessionOf(m) == sid })
	assertJSON(t, m.Params, `{"sessionId":"`+sid+`","update":{"sessionUpdate":"tool_call_update",`+fields+`}}`)
	if !strings.Contains(string(m.Params), "9007199254740993") || strings.Count(string(m.Params), `"sessionUpdate"`) != 1 {
		t.Fatal("replay changed extension data or the discriminator")
	}
	if replay := b.untilIdle(sid); !replay[0].is("replay_complete") || llm.requestCount() != 0 {
		t.Fatal("unexpected work while replaying stored tool content")
	}
}
