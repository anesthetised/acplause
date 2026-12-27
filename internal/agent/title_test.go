package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
)

// titleStore controls the commit boundary without blocking SQLite for other operations.
type titleStore struct {
	Store
	started   chan struct{}
	committed chan struct{}
	release   chan struct{}
}

func (st *titleStore) SetTitle(ctx context.Context, id, title string, allowOwned bool) (bool, error) {
	switch title {
	case "fail":
		return false, errors.New("private storage detail")
	case "cancel":
		close(st.started)
		<-ctx.Done()
		return false, ctx.Err()
	case "committed":
		owned, err := st.Store.SetTitle(ctx, id, title, allowOwned)
		close(st.committed)
		<-st.release
		return owned, err
	}
	return st.Store.SetTitle(ctx, id, title, allowOwned)
}

func TestSessionTitleCommitBoundary(t *testing.T) {
	st := &titleStore{started: make(chan struct{}), committed: make(chan struct{}), release: make(chan struct{})}
	model := make(scriptedModel, 1)
	model.reply("ok", "stop", nil)
	c := startAgent(t, t.TempDir(), model, nil, func(store Store) Store {
		st.Store = store
		return st
	})
	t.Cleanup(func() {
		select {
		case <-st.release:
		default:
			close(st.release)
		}
	})
	c.initialize()
	cwd := t.TempDir()
	id := c.newSession(cwd)
	const method = acp.MethodSessionSetTitle
	params := func(title string) acp.SetSessionTitleRequest {
		return acp.SetSessionTitleRequest{SessionID: id, Title: title}
	}
	c.sessionNotFound(method, map[string]any{"sessionId": "absent", "title": "valid"})
	c.fails(method, params("  "), jsonrpc.CodeInvalidParams)
	var result acp.SetSessionTitleResponse
	c.ok(method, params(" original "), &result)
	if result.Title != "original" {
		t.Fatalf("stored title = %q", result.Title)
	}
	c.waitFor(id, func(n notification) bool { return n.Update.Title == result.Title })
	c.ok(method, params("original"), nil)
	if err := c.fails(method, params("fail"), jsonrpc.CodeInternalError); strings.Contains(err.Message, "private") {
		t.Fatalf("storage details leaked: %v", err)
	}
	cancelled := c.send(method, params("cancel"))
	issue50Wait(t, st.started)
	c.notify(jsonrpc.CancelRequestMethod, map[string]int{"requestId": c.lastID()})
	if r := c.await(cancelled); r.Error == nil || r.Error.Code != acp.CodeRequestCancelled {
		t.Fatalf("cancelled rename: %+v", r)
	}
	select {
	case n := <-c.updates:
		t.Fatalf("unchanged or failed rename sent %+v", n)
	default:
	}
	s, err := c.agent.session(id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	title := s.title
	s.mu.Unlock()
	if title != "original" {
		t.Fatalf("uncommitted title visible: %q", title)
	}

	set := c.send(method, params("committed"))
	issue50Wait(t, st.committed)
	c.notify(jsonrpc.CancelRequestMethod, map[string]int{"requestId": c.lastID()})
	c.fails(acp.MethodSessionResume, map[string]any{"sessionId": id, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}, replayConflict)
	prompt := c.prompt(id, "generated")
	c.fenceReader()
	close(st.release)
	if r := c.await(set); r.Error != nil || string(r.Result) != `{"title":"committed"}` {
		t.Fatalf("committed rename withdrawn: %+v", r)
	}
	if r := c.await(prompt); r.Error != nil {
		t.Fatal(r.Error)
	}
	updates := c.untilIdle(id)
	if updates[0].Update.Kind != "session_info_update" || updates[0].Update.Title != "committed" {
		t.Fatalf("first update: %+v", updates[0])
	}
	c.ok(acp.MethodSessionClose, map[string]string{"sessionId": id}, nil)
	var list acp.ListSessionsResponse
	c.ok(acp.MethodSessionList, nil, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].Title != "committed" {
		t.Fatalf("saved title lost: %+v", list)
	}
	c.ok(method, params("closed"), &result)
	if result.Title != "closed" {
		t.Fatalf("stored rename: %+v", result)
	}
	c.sessionNotFound(acp.MethodSessionSetConfig, map[string]any{"sessionId": id, "configId": "mode", "type": "id", "value": "plan"})
}
