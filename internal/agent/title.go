package agent

import (
	"context"
	"errors"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/store"
)

// setSessionTitle orders renames with resume, close and delete without
// opening a stored session or waiting for the current turn to finish.
func (a *Agent) setSessionTitle(ctx context.Context, req acp.SetSessionTitleRequest) (any, error) {
	op := a.reserveOperation(ctx, req.SessionID, false, false)
	op.setter = true
	op.owed = a.deps.replays.owe(req.SessionID)
	a.startOperation(req.SessionID, op, func(ctx context.Context) error {
		a.mu.Lock()
		s := a.sessions[req.SessionID]
		a.mu.Unlock()
		changed, err := a.saveTitle(ctx, s, req)
		if err != nil {
			return err
		}
		var update acp.Update
		if changed {
			update = acp.SessionInfoUpdate{Title: req.Title}
		}
		op.publishSetter(s, acp.SetSessionTitleResponse{Title: req.Title}, update)
		return nil
	})
	return op.reply, nil
}

// saveTitle fences prompt insertion and ordinary saves through publication
// in memory. A failed write must never expose an uncommitted title.
func (a *Agent) saveTitle(ctx context.Context, s *Session, req acp.SetSessionTitleRequest) (bool, error) {
	if s != nil {
		s.flushMu.Lock()
		defer s.flushMu.Unlock()
	}
	owned, err := a.cfg.Store.SetTitle(ctx, req.SessionID, req.Title, s != nil)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, acp.ErrSessionNotFound(req.SessionID)
	case errors.Is(err, store.ErrBusy):
		return false, errSessionBusy()
	case err != nil:
		return false, jsonrpc.NewError(jsonrpc.CodeInternalError, "cannot save the session title")
	case !owned || s == nil:
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := s.title != req.Title && !s.closed && !s.lost
	s.title = req.Title
	return changed, nil
}
