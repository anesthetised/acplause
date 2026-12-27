package e2e

import (
	"database/sql"
	"path/filepath"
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
	const row = `{"kind":"future_update","update":{"payload":{"value":9007199254740993}}}`
	if _, err := db.Exec(`INSERT INTO transcript(session_id,seq,data) VALUES(?,0,?)`, sid, row); err != nil {
		t.Fatal(err)
	}
	b := start(t, llm, withDataDir(dir))
	b.initialize()
	b.fails("session/resume", map[string]any{"sessionId": sid, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}, -32602)
	b.stop()
	var got string
	if err := db.QueryRow(`SELECT data FROM transcript WHERE session_id=? AND seq=0`, sid).Scan(&got); err != nil || got != row {
		t.Fatalf("unrecognized transcript row changed: %q, %v", got, err)
	}
}
