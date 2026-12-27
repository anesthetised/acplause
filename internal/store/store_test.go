package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

var ctx = context.Background()

func open(t *testing.T, dir, owner string) *Store {
	t.Helper()
	s, err := Open(dir, owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func session(id, state string) Session {
	return Session{ID: id, Cwd: "/w", Dirs: []string{"/x"}, Title: "t", UpdatedAt: time.Unix(100, 5), Model: "m", Effort: "default", State: state}
}

func rows(data ...string) []Row {
	var out []Row
	for i, d := range data {
		out = append(out, Row{Seq: i, Data: []byte(d)})
	}
	return out
}

func strs(b [][]byte) []string {
	var out []string
	for _, x := range b {
		out = append(out, string(x))
	}
	return out
}

func TestOpenCreatesPrivateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	open(t, dir, "a")
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, File): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		// Go's Windows chmod controls only the read-only attribute; POSIX
		// owner-only modes are a Unix contract, not a Windows ACL assertion.
		if runtime.GOOS == "windows" {
			want = 0o666
			if info.IsDir() {
				want = 0o777
			}
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", path, got, want)
		}
	}
}

func TestSaveAndAcquireRoundTrip(t *testing.T) {
	dir := t.TempDir()
	a := open(t, dir, "a")
	if err := a.Create(ctx, session("s1", "idle")); err != nil {
		t.Fatal(err)
	}
	sess := session("s1", "running")
	sess.Title, sess.Cost, sess.Dirs = "renamed", 0.25, nil
	if err := a.Save(ctx, sess, rows(`"h0"`, `"h1"`), rows(`"t0"`), nil); err != nil {
		t.Fatal(err)
	}
	// Later saves replace entries at the same position.
	if err := a.Save(ctx, sess, nil, []Row{{Seq: 0, Data: []byte(`"t0'"`)}, {Seq: 1, Data: []byte(`"t1"`)}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(ctx, "s1"); err != nil {
		t.Fatal(err)
	}

	l, err := open(t, dir, "b").Acquire(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Title != "renamed" || l.Cost != 0.25 || l.State != "running" || len(l.Dirs) != 0 || l.Dirs == nil ||
		!l.UpdatedAt.Equal(time.Unix(100, 5)) || l.Cwd != "/w" || l.Model != "m" {
		t.Fatalf("session: %+v", l.Session)
	}
	if !slices.Equal(strs(l.History), []string{`"h0"`, `"h1"`}) || !slices.Equal(strs(l.Transcript), []string{`"t0'"`, `"t1"`}) {
		t.Fatalf("entries: %q %q", l.History, l.Transcript)
	}
	if _, err := a.Acquire(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestSaveReplacesHistorySuffix(t *testing.T) {
	s := open(t, t.TempDir(), "a")
	sess := session("s", "idle")
	if err := s.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, sess, rows(`"old"`, `"answer"`, `"prompt"`, `"result"`), rows(`"original replay"`), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, sess, rows(`"summary"`, `"latest prompt"`), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, sess, []Row{{Seq: 2, Data: []byte(`"new answer"`)}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	l, err := s.Acquire(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(strs(l.History), []string{`"summary"`, `"latest prompt"`, `"new answer"`}) ||
		!slices.Equal(strs(l.Transcript), []string{`"original replay"`}) {
		t.Fatalf("stale history or damaged replay: %q, %q", l.History, l.Transcript)
	}
}

func TestSessionOptionsReadOnly(t *testing.T) {
	dir := t.TempDir()
	a, b := open(t, dir, "a"), open(t, dir, "b")
	a.now = func() time.Time { return time.Now().Add(-2 * leaseTTL) }
	local := session("local", "idle")
	local.Mode = "plan"
	if err := a.Create(ctx, local); err != nil {
		t.Fatal(err)
	}
	a.now = time.Now // The expired lease still names a as owner.
	if err := b.Create(ctx, session("busy", "running")); err != nil {
		t.Fatal(err)
	}
	if err := b.Create(ctx, session("idle", "idle")); err != nil {
		t.Fatal(err)
	}

	// Make entry loads and writes (including lease changes) fail.
	a.db.SetMaxOpenConns(1)
	if _, err := a.db.ExecContext(ctx, `DROP TABLE history; DROP TABLE transcript; PRAGMA query_only = ON`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"busy", "idle", "local"} {
		want := SessionOptions{Cwd: "/w", Model: "m", Effort: "default", Mode: "build"}
		if id == "local" {
			want.Mode, want.Owned = "plan", true
		}
		if got, err := a.SessionOptions(ctx, id); err != nil || got != want {
			t.Errorf("SessionOptions(%q) = %+v, %v, want %+v", id, got, err, want)
		}
	}
	if _, err := a.SessionOptions(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestOwnershipBetweenProcesses(t *testing.T) {
	dir := t.TempDir()
	a, b := open(t, dir, "a"), open(t, dir, "b")
	if err := a.Create(ctx, session("s1", "running")); err != nil {
		t.Fatal(err)
	}

	// Busy in a: b can neither take nor delete it.
	if _, err := b.Acquire(ctx, "s1"); !errors.Is(err, ErrBusy) {
		t.Fatalf("acquire busy: %v", err)
	}
	if err := b.Delete(ctx, "s1"); !errors.Is(err, ErrBusy) {
		t.Fatalf("delete busy: %v", err)
	}

	// Idle in a: b takes it over, and a finds out.
	if err := a.Save(ctx, session("s1", "idle"), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Acquire(ctx, "s1"); err != nil {
		t.Fatalf("takeover: %v", err)
	}
	if err := a.Save(ctx, session("s1", "running"), rows(`"late"`), nil, nil); !errors.Is(err, ErrLost) {
		t.Fatalf("save after takeover: %v", err)
	}
	if lost, err := a.Renew(ctx, []string{"s1"}); err != nil || !slices.Equal(lost, []string{"s1"}) {
		t.Fatalf("renew after takeover: %v %v", lost, err)
	}
	if lost, err := b.Renew(ctx, []string{"s1"}); err != nil || len(lost) != 0 {
		t.Fatalf("renew by owner: %v %v", lost, err)
	}
	if err := a.Release(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if lost, _ := b.Renew(ctx, []string{"s1"}); len(lost) != 0 {
		t.Fatal("release by a non-owner dropped b's lease")
	}

	// A lease left to expire is taken in any state.
	if err := b.Save(ctx, session("s1", "running"), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return time.Now().Add(leaseTTL + time.Second) }
	l, err := a.Acquire(ctx, "s1")
	if err != nil || l.State != "running" {
		t.Fatalf("expired lease: %+v %v", l, err)
	}
	if l, _ := a.Acquire(ctx, "s1"); l == nil {
		t.Fatal("owner cannot reacquire its own session")
	}
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()
	a := open(t, dir, "a")
	if err := a.Delete(ctx, "never"); err != nil {
		t.Fatalf("unknown: %v", err)
	}
	if err := a.Create(ctx, session("s1", "running")); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(ctx, session("s1", "running"), rows(`1`), rows(`2`), nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "s1"); err != nil {
		t.Fatalf("own session: %v", err)
	}
	if err := a.Delete(ctx, "s1"); err != nil {
		t.Fatalf("already deleted: %v", err)
	}
	if lost, err := a.Renew(ctx, []string{"s1"}); err != nil || !slices.Equal(lost, []string{"s1"}) {
		t.Fatalf("renew after delete: %v %v", lost, err)
	}

	db, err := sql.Open("sqlite", filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM history) + (SELECT count(*) FROM transcript)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("entries left: %d %v", n, err)
	}
}

func TestList(t *testing.T) {
	a := open(t, t.TempDir(), "a")
	for i, id := range []string{"old", "mid", "new"} {
		s := session(id, "idle")
		s.UpdatedAt = time.Unix(int64(i), 0)
		if id == "mid" {
			s.Cwd = "/other"
		}
		if err := a.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(ss []Session) (out []string) {
		for _, s := range ss {
			out = append(out, s.ID)
		}
		return out
	}
	page, more, err := a.List(ctx, "", 0, 2)
	if err != nil || !more || !slices.Equal(ids(page), []string{"new", "mid"}) {
		t.Fatalf("first page: %v %v %v", ids(page), more, err)
	}
	page, more, _ = a.List(ctx, "", 2, 2)
	if more || !slices.Equal(ids(page), []string{"old"}) || !slices.Equal(page[0].Dirs, []string{"/x"}) {
		t.Fatalf("last page: %+v %v", page, more)
	}
	if page, _, _ = a.List(ctx, "/w", 0, 10); !slices.Equal(ids(page), []string{"new", "old"}) {
		t.Fatalf("cwd filter: %v", ids(page))
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	dir := t.TempDir()
	if err := open(t, dir, "a").Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := Open(dir, "a"); err == nil {
		t.Fatal("opened a newer schema")
	}
}

func TestSelectionSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	a := open(t, dir, "a")
	if model, effort, err := a.Selection(ctx); err != nil || model != "" || effort != "" {
		t.Fatalf("initial selection: %q %q %v", model, effort, err)
	}
	if err := a.SetSelection(ctx, "m", "high"); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b := open(t, dir, "b")
	if model, effort, err := b.Selection(ctx); err != nil || model != "m" || effort != "high" {
		t.Fatalf("reopened selection: %q %q %v", model, effort, err)
	}
	if err := b.SetSelection(ctx, "other", "default"); err != nil {
		t.Fatal(err)
	}
	if model, effort, err := b.Selection(ctx); err != nil || model != "other" || effort != "default" {
		t.Fatalf("updated selection: %q %q %v", model, effort, err)
	}
}

func TestMigrateSessionDatabaseAddsSettings(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(migrations[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	// Insert using the old shape: current Create requires the new columns.
	if _, err := db.Exec(`INSERT INTO sessions VALUES
		('existing', '/w', '[]', 'old', 0, 'm', 'default', 0, 'idle', '', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded := open(t, dir, "new")
	if _, err := upgraded.Acquire(ctx, "existing"); err != nil {
		t.Fatalf("existing session after migration: %v", err)
	}
	if model, effort, err := upgraded.Selection(ctx); err != nil || model != "" || effort != "" {
		t.Fatalf("migration invented a selection: %q %q %v", model, effort, err)
	}
	if err := upgraded.SetSelection(ctx, "m", "default"); err != nil {
		t.Fatalf("settings after migration: %v", err)
	}
}

// A new turn and a takeover racing for an idle session: exactly one wins.
func TestTakeoverRacesNewTurn(t *testing.T) {
	dir := t.TempDir()
	a, b := open(t, dir, "a"), open(t, dir, "b")
	if err := a.Create(ctx, session("s1", "idle")); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		turn, takeover := make(chan error, 1), make(chan error, 1)
		go func() { turn <- a.Save(ctx, session("s1", "running"), nil, nil, nil) }()
		go func() {
			_, err := b.Acquire(ctx, "s1")
			takeover <- err
		}()
		errTurn, errTakeover := <-turn, <-takeover
		switch {
		case errTurn == nil && errors.Is(errTakeover, ErrBusy):
		case errors.Is(errTurn, ErrLost) && errTakeover == nil:
		default:
			t.Fatalf("round %d: turn %v, takeover %v", i, errTurn, errTakeover)
		}
		// Hand the idle session back to a for the next round.
		if errTakeover == nil {
			if err := b.Release(ctx, "s1"); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Acquire(ctx, "s1"); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.Save(ctx, session("s1", "idle"), nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrateModeFromPreviousSchema(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, migration := range migrations[:2] {
		if _, err := db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 2;
 INSERT INTO sessions VALUES ('old', '/w', '[]', 'kept', 0, 'm', 'high', 0, 'idle', 'old-owner', 0);
 INSERT INTO history VALUES ('old', 0, 'history');
 INSERT INTO transcript VALUES ('old', 0, 'transcript');
 INSERT INTO settings VALUES (1, 'm', 'high');`); err != nil {
		t.Fatal(err)
	}
	upgraded := open(t, dir, "new-owner")
	l, err := upgraded.Acquire(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	if len(l.TranscriptKeys) != 0 || l.Mode != "build" || l.Title != "kept" || !slices.Equal(strs(l.History), []string{"history"}) || !slices.Equal(strs(l.Transcript), []string{"transcript"}) {
		t.Fatalf("migration lost state: %+v", l)
	}
	var version int
	if err := upgraded.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("version=%d: %v", version, err)
	}
	if model, effort, err := upgraded.Selection(ctx); err != nil || model != "m" || effort != "high" {
		t.Fatalf("selection changed: %q %q %v", model, effort, err)
	}
}

func TestModeIsSessionOwnedAndTransactional(t *testing.T) {
	dir := t.TempDir()
	a, b := open(t, dir, "a"), open(t, dir, "b")
	build, plan := session("build", "idle"), session("plan", "idle")
	plan.Mode = "plan"
	for _, sess := range []Session{build, plan} {
		if err := a.Create(ctx, sess); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"build": "build", "plan": "plan"} {
		l, err := b.Acquire(ctx, id)
		if err != nil || l.Mode != want {
			t.Fatalf("takeover %s: %+v %v", id, l, err)
		}
	}
	plan.Mode = "build"
	if err := a.Save(ctx, plan, rows("stale"), nil, nil); !errors.Is(err, ErrLost) {
		t.Fatalf("stale save: %v", err)
	}
	plan.Mode = "invalid"
	if err := b.Save(ctx, plan, rows("invalid"), nil, nil); err == nil {
		t.Fatal("invalid mode saved")
	}
	l, err := b.Acquire(ctx, "plan")
	if err != nil || l.Mode != "plan" || len(l.History) != 0 {
		t.Fatalf("failed saves mutated session: %+v %v", l, err)
	}
	plan.Mode = "build"
	if err := b.Save(ctx, plan, rows("kept"), nil, nil); err != nil {
		t.Fatal(err)
	}
	l, err = b.Acquire(ctx, "plan")
	if err != nil || l.Mode != "build" || !slices.Equal(strs(l.History), []string{"kept"}) {
		t.Fatalf("mode save: %+v %v", l, err)
	}
}

func TestModeMigrationFailureDoesNotAdvanceVersion(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, migration := range migrations[:2] {
		if _, err := db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN mode TEXT; PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(dir, "new"); err == nil {
		_ = s.Close()
		t.Fatal("conflicting migration succeeded")
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 2 {
		t.Fatalf("failed migration advanced version to %d: %v", version, err)
	}
}

func TestTranscriptKeyIdentity(t *testing.T) {
	s := open(t, t.TempDir(), "owner")
	for _, id := range []string{"first", "second"} {
		sess := session(id, "idle")
		if err := s.Create(ctx, sess); err != nil {
			t.Fatal(err)
		}
		tr := rows("original", "upper", "composed", "decomposed", "nul")
		for i, key := range []string{"k", "K", "é", "e\u0301", "k\x00tail"} {
			tr[i].Key = key
		}
		if err := s.Save(ctx, sess, rows("original"), tr, nil); err != nil {
			t.Fatal(err)
		}
		// Dirty snapshots may rewrite the same immutable user message.
		if err := s.Save(ctx, sess, nil, tr, nil); err != nil {
			t.Fatal(err)
		}
		for _, conflict := range []Row{
			{Seq: 5, Data: []byte("duplicate"), Key: "k"},
			{Seq: 0, Data: []byte("changed"), Key: "k"},
			{Seq: 0, Data: []byte("unkeyed")},
			{Seq: 0, Data: []byte("original"), Key: "other"},
		} {
			if err := s.Save(ctx, sess, rows("rolled back"), []Row{conflict}, nil); !errors.Is(err, ErrKeyConflict) {
				t.Fatalf("expected identity conflict, got %v", err)
			}
		}
		l, err := s.Acquire(ctx, id)
		if err != nil || len(l.TranscriptKeys) != len(tr) || string(l.History[0]) != "original" {
			t.Fatalf("failed to retain original rows: %+v, %v", l, err)
		}
		for i, row := range tr {
			if l.TranscriptKeys[i] != row.Key || string(l.Transcript[i]) != string(row.Data) {
				t.Fatalf("changed transcript row %d", i)
			}
		}
	}
}

func TestSetTitleDoesNotTakeOwnership(t *testing.T) {
	dir := t.TempDir()
	a, b := open(t, dir, "a"), open(t, dir, "b")
	now := time.Now()
	a.now = func() time.Time { return now }
	b.now = a.now
	row := session("s", "idle")
	if _, err := a.SetTitle(ctx, row.ID, "missing", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing session: %v", err)
	}
	if err := a.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetTitle(ctx, row.ID, "unfenced", false); err == nil {
		t.Fatal("allowed a local write before publication")
	}
	if owned, err := a.SetTitle(ctx, row.ID, "local", true); err != nil || !owned {
		t.Fatalf("local rename: owned=%v err=%v", owned, err)
	}
	if _, err := b.SetTitle(ctx, row.ID, "foreign", false); !errors.Is(err, ErrBusy) {
		t.Fatalf("foreign idle lease: %v", err)
	}
	if err := a.CheckOwner(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(leaseTTL)
	if owned, err := b.SetTitle(ctx, row.ID, "after expiry", false); err != nil || owned {
		t.Fatalf("expired lease: owned=%v err=%v", owned, err)
	}
	if err := a.Save(ctx, row, nil, nil, nil); !errors.Is(err, ErrLost) {
		t.Fatalf("expired writer: %v", err)
	}
	for _, st := range []*Store{a, b} {
		lost, err := st.Renew(ctx, []string{row.ID})
		if err != nil || !slices.Equal(lost, []string{row.ID}) {
			t.Fatalf("renew: lost=%v err=%v", lost, err)
		}
	}
	loaded, err := a.Acquire(ctx, row.ID)
	if err != nil || loaded.Title != "after expiry" || loaded.AlreadyOwned || !loaded.UpdatedAt.Equal(row.UpdatedAt) {
		t.Fatalf("reacquired session: %+v, %v", loaded, err)
	}
}
