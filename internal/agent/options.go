package agent

import (
	"cmp"
	"context"
	"errors"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/store"
	"github.com/anesthetised/acplause/internal/tools"
)

// sessionOptions waits for earlier changes without reserving a session,
// claiming ownership, starting MCP peers or producing any session updates.
func (a *Agent) sessionOptions(ctx context.Context, req acp.SessionOptionsRequest) (any, error) {
	reply := jsonrpc.NewReply(ctx)
	a.mu.Lock()
	previous := a.selectionSaved
	if req.SessionID != nil {
		previous = nil
		if op := a.operations[*req.SessionID]; op != nil {
			previous = op.done
		}
	}
	a.mu.Unlock()
	a.jobs.Go(func() {
		if err := a.waitForPriorChange(ctx, previous); err != nil {
			reply.Reject(err)
			return
		}
		options, err := a.queryOptions(ctx, req)
		switch {
		case ctx.Err() != nil || a.ctx.Err() != nil:
			reply.Reject(acp.ErrRequestCancelled())
		case err != nil:
			reply.Reject(err)
		default:
			reply.Resolve(acp.SessionOptionsResponse{ConfigOptions: options, AvailableCommands: availableCommands()})
		}
	})
	return reply, nil
}

func (a *Agent) queryOptions(ctx context.Context, req acp.SessionOptionsRequest) ([]acp.ConfigOption, error) {
	var stored store.SessionOptions
	if req.SessionID != nil {
		id := *req.SessionID
		var err error
		stored, err = a.cfg.Store.SessionOptions(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, acp.ErrSessionNotFound(id)
		}
		if err != nil {
			return nil, jsonrpc.NewError(jsonrpc.CodeInternalError, "cannot read session options: %v", err)
		}
		if stored.Cwd != req.Cwd {
			return nil, acp.ErrInvalidParams("cwd %q does not match the session's %q", req.Cwd, stored.Cwd)
		}
	}
	roots, err := tools.OpenRoots(append([]string{req.Cwd}, req.AdditionalDirectories...)...)
	if err != nil {
		return nil, acp.ErrInvalidParams("cannot open workspace: %v", err)
	}
	if err := roots.Close(); err != nil {
		a.cfg.Log.Warn("closing workspace", "err", err)
	}
	if stored.Owned {
		// The live catalog and fast mode belong to this generation only.
		if s, err := a.session(*req.SessionID); err == nil {
			return s.ConfigOptions(), nil
		}
	}
	c, err := a.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	saved := modelSelection{stored.Model, stored.Effort}
	if req.SessionID == nil {
		saved = a.savedSelection(ctx)
	}
	choice := c.initialSelection(saved, a.cfg.DefaultModel)
	if choice.model == "" {
		return nil, turnError(errNoInitialModel)
	}
	return (sessionConfig{modelSelection: choice, mode: cmp.Or(stored.Mode, modeBuild)}).options(c), nil
}

func (a *Agent) waitForPriorChange(ctx context.Context, previous <-chan struct{}) error {
	if previous == nil {
		return nil
	}
	select {
	case <-previous:
		return nil
	case <-ctx.Done():
		return acp.ErrRequestCancelled()
	case <-a.ctx.Done():
		return acp.ErrRequestCancelled()
	}
}

func (a *Agent) loadCatalog(ctx context.Context) (*catalog, error) {
	c, err := a.catalog()
	if ctx.Err() != nil || a.ctx.Err() != nil {
		return nil, acp.ErrRequestCancelled()
	}
	if err != nil {
		return nil, turnError(err)
	}
	return c, nil
}

func (a *Agent) savedSelection(ctx context.Context) modelSelection {
	model, effort, err := a.cfg.Store.Selection(ctx)
	if err != nil {
		a.cfg.Log.Warn("loading last model selection", "err", err)
		return modelSelection{}
	}
	return modelSelection{model, effort}
}

// setupOptions reserves a potential preference write in request order.
// Only successful setup publishes the accepted choice to the writer.
type setupOptions struct {
	entries    []acp.InitialSessionConfigOption
	accepted   modelSelection
	preference modelSelection
}

func (a *Agent) setupOptions(entries []acp.InitialSessionConfigOption, done <-chan struct{}) *setupOptions {
	opts := &setupOptions{entries: entries}
	for _, e := range entries {
		if e.ConfigID == configModel || e.ConfigID == configEffort {
			a.rememberSelection(done, &opts.preference)
			break
		}
	}
	return opts
}

// apply runs before replay. Invalid wire values were rejected at decode time.
// An unavailable option is ignored at its position, even if a later entry
// would make it available.
func (o *setupOptions) apply(c *catalog, cfg sessionConfig, busy bool) (sessionConfig, error) {
	for _, e := range o.entries {
		if err := cfg.set(c, e.ConfigID, e.Type, e.Value, busy); err == nil && (e.ConfigID == configModel || e.ConfigID == configEffort) {
			o.accepted = cfg.modelSelection
		}
	}
	if cfg.model == "" {
		return sessionConfig{}, turnError(errNoInitialModel)
	}
	return cfg, nil
}
