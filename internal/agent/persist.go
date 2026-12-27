package agent

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/llm"
	"github.com/anesthetised/acplause/internal/store"
)

// Store persists sessions and model selection; *store.Store implements it
// (ADRs 0004 and 0005).
type Store interface {
	Create(ctx context.Context, sess store.Session) error
	Save(ctx context.Context, sess store.Session, history, transcript []store.Row, cancelled func() bool) error
	SessionOptions(ctx context.Context, id string) (store.SessionOptions, error)
	CheckOwner(ctx context.Context, id string) error
	Acquire(ctx context.Context, id string) (*store.Loaded, error)
	Renew(ctx context.Context, ids []string) (lost []string, err error)
	Release(ctx context.Context, id string) error
	SetTitle(ctx context.Context, id, title string, allowOwned bool) (owned bool, err error)
	Delete(ctx context.Context, id string) error
	List(ctx context.Context, cwd string, offset, limit int) ([]store.Session, bool, error)
	Selection(ctx context.Context) (model, effort string, err error)
	SetSelection(ctx context.Context, model, effort string) error
}

// interrupted is the result of tool calls a dead process left unfinished.
const interrupted = "acplause exited before this tool call finished."

// A stored removal keeps the legacy empty plan snapshot for older readers.
// Additional fields describe the removal and stay outside that synthetic plan.
type storedRemoval struct {
	Plan  acp.PlanItems    `json:"plan"`
	Extra *json.RawMessage `json:",embed"`
}

// entry is a transcript update as stored, with its kind.
type entry struct {
	Kind        string          `json:"kind,case:strict"`
	Update      json.RawMessage `json:"update,case:strict"`
	PlanRemoved bool            `json:"planRemoved,omitempty,case:strict"`
}

func encodeEntry(u acp.Update) ([]byte, error) {
	var e entry
	var body any = u
	switch v := u.(type) {
	case acp.UserMessage:
		e.Kind = "user_message"
	case acp.AgentMessage:
		e.Kind = "agent_message"
	case acp.AgentThought:
		e.Kind = "agent_thought"
	case acp.CompactionUpdate:
		e.Kind = "compaction_update"
	case acp.ToolCallUpdate:
		e.Kind = "tool_call_update"
	case acp.PlanUpdate:
		e.Kind = "plan_update"
	case acp.PlanRemoved:
		// Older agents can still read the row and replay an empty snapshot.
		e.Kind, e.PlanRemoved = "plan_update", true
		body = storedRemoval{
			Plan:  acp.PlanItems{Type: "items", PlanID: v.PlanID, Entries: []acp.PlanEntry{}},
			Extra: v.Extra,
		}
	case acp.TerminalUpdate:
		e.Kind = "terminal_update"
	default:
		return nil, fmt.Errorf("cannot store a %T", u)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	e.Update = raw
	return json.Marshal(e)
}

func decodeEntry(data []byte) (acp.Update, error) {
	var e entry
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	// SessionNotification adds the discriminator from the stored kind. A
	// second discriminator in the body could change the meaning on replay.
	var tag struct {
		SessionUpdate json.RawMessage `json:"sessionUpdate,case:strict"`
		PlanID        json.RawMessage `json:"planId,case:strict"`
	}
	if err := json.Unmarshal(e.Update, &tag); err != nil {
		return nil, err
	}
	if tag.SessionUpdate != nil {
		return nil, errors.New("stored update contains a sessionUpdate discriminator")
	}
	switch e.Kind {
	case "user_message":
		return decodeStored[acp.UserMessage](e.Update)
	case "agent_message":
		return decodeStored[acp.AgentMessage](e.Update)
	case "agent_thought":
		return decodeStored[acp.AgentThought](e.Update)
	case "compaction_update":
		return decodeStored[acp.CompactionUpdate](e.Update)
	case "tool_call_update":
		return decodeStored[acp.ToolCallUpdate](e.Update)
	case "terminal_update":
		return decodeStored[acp.TerminalUpdate](e.Update)
	case "plan_update":
		if !e.PlanRemoved {
			return decodeStored[acp.PlanUpdate](e.Update)
		}
		// The removal gets its planId from the legacy snapshot below.
		if tag.PlanID != nil {
			return nil, errors.New("stored plan removal contains a second plan ID")
		}
		snapshot, err := decodeStored[storedRemoval](e.Update)
		if err != nil {
			return nil, err
		}
		if snapshot.Plan.PlanID == "" {
			return nil, errors.New("stored plan removal is missing a plan ID")
		}
		removal := acp.PlanRemoved{PlanID: snapshot.Plan.PlanID}
		removal.Extra = snapshot.Extra
		return removal, nil
	default:
		return nil, errors.New("unknown stored update kind")
	}
}

// Exact names let a future property such as Status coexist with status
// without changing how recovery interprets the call.
func decodeStored[T any](data []byte) (T, error) {
	var value T
	err := jsonv2.Unmarshal(data, &value, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false))
	return value, err
}

// record describes the session for the store. Requires s.mu.
func (s *Session) record() store.Session {
	return store.Session{
		ID: s.id, Cwd: s.cwd, Dirs: s.dirs, Title: s.title, UpdatedAt: s.updatedAt,
		Model: s.model, Mode: s.mode, Effort: s.effort, Cost: s.cost, State: string(s.state.State),
	}
}

// pending collects what changed since the last save and marks it saved.
// A replacement goes in the batch without changing the live transcript.
// Requires s.mu; undo restores the marks if the save fails.
func (s *Session) pending(replacement *store.Row) (sess store.Session, history, transcript []store.Row, undo func(), err error) {
	from, dirty := s.saved, s.dirty
	for i, m := range s.history[1+s.saved:] { // the system prompt is rebuilt, not stored
		data, err := json.Marshal(m)
		if err != nil {
			return sess, nil, nil, nil, err
		}
		history = append(history, store.Row{Seq: from + i, Data: data})
	}
	for _, i := range slices.Sorted(maps.Keys(dirty)) {
		if replacement != nil && replacement.Seq == i {
			continue
		}
		if s.transcript[i] == nil {
			continue // a message that has not started streaming
		}
		data, err := encodeEntry(s.transcript[i])
		if err != nil {
			return sess, nil, nil, nil, err
		}
		transcript = append(transcript, store.Row{Seq: i, Data: data, Key: s.transcriptKeys[i]})
	}
	if replacement != nil {
		transcript = append(transcript, *replacement)
	}
	s.saved, s.dirty = len(s.history)-1, map[int]bool{}
	undo = func() {
		s.saved = min(s.saved, from)
		maps.Copy(s.dirty, dirty)
	}
	return s.record(), history, transcript, undo, nil
}

// flush saves what changed. Saves are serialised and each one takes the
// latest state, so they cannot reorder. A session lost to another process
// stops saving; other failures notify the client and retry on the next flush.
func (s *Session) flush() {
	if s.deps.store == nil {
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lost {
		s.savePending(nil)
	}
}

// savePending requires flushMu and mu. It releases mu during I/O and
// reports whether the generation may publish a successfully saved replacement.
func (s *Session) savePending(replacement *store.Row) bool {
	sess, history, transcript, undo, err := s.pending(replacement)
	if err == nil {
		s.mu.Unlock()
		err = s.deps.store.Save(context.WithoutCancel(s.ctx), sess, history, transcript, nil)
		s.mu.Lock()
	}
	if err == nil {
		s.saveWarning = false
		return !s.lost
	}
	if errors.Is(err, store.ErrLost) || errors.Is(err, store.ErrKeyConflict) {
		// Rebuild from the authoritative transcript on the next resume.
		s.loseLocked()
		return false
	}
	if undo != nil {
		undo()
	}
	s.warnSave(err)
	return false
}

// savePlanRemoval keeps the plan and running state visible while the worker
// waits for storage. It takes flushMu before reacquiring mu and returns with
// mu held so the worker can publish the result and idle in the same replay cut.
func (s *Session) savePlanRemoval(slot int, removal acp.PlanRemoved) bool {
	if s.deps.store == nil {
		return true
	}
	data, err := encodeEntry(removal)
	if err != nil {
		s.warnSave(err)
		return false
	}
	s.mu.Unlock()
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	return !s.lost && s.savePending(&store.Row{Seq: slot, Data: data})
}

// warnSave reports a failure episode without exposing storage details. Requires
// s.mu. Notices are live only, so they cannot make a failed save grow history.
func (s *Session) warnSave(err error) {
	s.deps.log.Warn("saving session", "session", s.id, "err", err)
	if !s.saveWarning && !s.closed && !s.lost {
		s.send(acp.Notice{
			Severity: "warning", Title: "Session changes could not be saved",
			Description: "Work continues in memory. Recent changes may be lost if acplause exits. Saving will be retried automatically.",
		})
		s.saveWarning = true
	}
}

// resolveRecorded verifies an already-inserted message against the current owner.
// flushMu orders the check and its result with a local reacquisition. Close waits
// for this admitted lookup before releasing the lease.
func (s *Session) resolveRecorded(reply requestReply, id string) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	// SQLite can transfer an idle session immediately after the read. Cover
	// only retries already admitted by the time we make that observation.
	if g, ok := reply.(*promptGroup); ok {
		g.owner.mu.Lock()
		g.detachLocked()
		g.owner.mu.Unlock()
	}
	err := s.deps.store.CheckOwner(context.WithoutCancel(s.ctx), s.id)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.lost:
		reply.Reject(errSessionLost())
	case errors.Is(err, store.ErrLost):
		s.loseLocked()
		reply.Reject(errSessionLost())
	case err != nil:
		reply.Reject(jsonrpc.NewError(jsonrpc.CodeInternalError, "cannot verify session ownership: %v", err))
	default:
		reply.Resolve(acp.PromptResponse{MessageID: id})
	}
}

// flushAsync saves without blocking a handler on the read loop. Requires
// s.mu so Close cannot release ownership before an admitted save finishes.
func (s *Session) flushAsync() {
	if s.closed {
		return
	}
	s.saves.Add(1)
	go func() {
		defer s.saves.Done()
		s.flush()
	}()
}

// restoreSession rebuilds a session from the store after setup resolves its
// model and effort. It repairs interrupted turns so each tool call has a result.
func restoreSession(parent context.Context, d deps, c *catalog, l *store.Loaded) (*Session, error) {
	s, err := newSession(parent, d, c, l.Cwd, l.Dirs)
	if err != nil {
		return nil, err
	}
	s.mode = cmp.Or(l.Mode, modeBuild)
	s.history[0].Content = systemPrompt(s.cwd, s.dirs, s.instructions, s.mode)
	s.id, s.title, s.updatedAt, s.cost = l.ID, l.Title, l.UpdatedAt, l.Cost
	s.model, s.effort = l.Model, cmp.Or(l.Effort, effortDefault)
	for _, data := range l.History {
		var m llm.Message
		if err := json.Unmarshal(data, &m); err != nil {
			s.Close()
			return nil, fmt.Errorf("session %s history: %w", l.ID, err)
		}
		s.history = append(s.history, m)
	}
	for i, data := range l.Transcript {
		u, err := decodeEntry(data)
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("session %s transcript: %w", l.ID, err)
		}
		if key := l.TranscriptKeys[i]; key != "" {
			msg, ok := u.(acp.UserMessage)
			if !ok || msg.MessageID == "" {
				s.Close()
				return nil, fmt.Errorf("session %s transcript: key without a user message ID", l.ID)
			}
			s.keys[key] = msg.MessageID
			s.transcriptKeys[i] = key
		}
		switch plan := u.(type) {
		case acp.PlanUpdate:
			s.planIndex[plan.Plan.PlanID] = len(s.transcript)
		case acp.PlanRemoved:
			s.planIndex[plan.PlanID] = len(s.transcript)
		}
		s.transcript = append(s.transcript, u)
	}
	s.saved = len(l.History)
	if l.State != string(acp.StateIdle) {
		s.repair()
	}
	return s, nil
}

// repair finishes what a dead process left: terminals end with unknown
// status, compactions fail, and tool calls fail with matching history results.
func (s *Session) repair() {
	for i, u := range s.transcript {
		if terminal, ok := u.(acp.TerminalUpdate); ok && terminal.ExitStatus == nil {
			terminal.ExitStatus = &acp.TerminalExitStatus{}
			s.transcript[i] = terminal
			s.dirty[i] = true
		}
		if c, ok := u.(acp.CompactionUpdate); ok && c.Status == acp.CompactionInProgress {
			c.Status, c.Error = acp.CompactionFailed, "acplause exited before compaction finished."
			s.transcript[i] = c
			s.dirty[i] = true
		}
		if call, ok := u.(acp.ToolCallUpdate); ok && (call.Status == acp.ToolPending || call.Status == acp.ToolInProgress) {
			var content []acp.ToolCallContent
			for _, item := range call.Content {
				if item.Type == "terminal" {
					content = append(content, item)
				}
			}
			content = append(content, acp.ToolText(interrupted))
			s.transcript[i] = call.Merge(acp.ToolCallUpdate{
				Status:    acp.ToolFailed,
				Content:   content,
				RawOutput: jsonString(interrupted),
			})
			s.dirty[i] = true
		}
	}
	answered := map[string]bool{}
	for _, m := range s.history {
		if m.Role == llm.RoleTool {
			answered[m.ToolCallID] = true
		}
	}
	for _, m := range slices.Clone(s.history) {
		for _, call := range m.ToolCalls {
			if !answered[call.ID] {
				s.history = append(s.history, toolResult(call.ID, interrupted))
			}
		}
	}
}

// claimTurn stages the prompt and running state in one ownership-checked
// transaction. Requires flushMu and mu; releases mu during I/O so protocol
// handlers stay responsive. A successful commit is the insertion boundary:
// cancellation after it still acknowledges the prompt, then ends the turn.
func (s *Session) claimTurn(ctx context.Context, sub *submission, msg acp.UserMessage, user llm.Message, updated time.Time) error {
	if ctx.Err() != nil || sub.cancelled() {
		return acp.ErrRequestCancelled()
	}
	if s.deps.store == nil {
		return nil
	}
	sess, history, transcript, undo, err := s.pending(nil)
	if err == nil {
		var h, t []byte
		h, err = json.Marshal(user)
		if err == nil {
			t, err = encodeEntry(msg)
		}
		if err == nil {
			history = append(history, store.Row{Seq: len(s.history) - 1, Data: h})
			transcript = append(transcript, store.Row{Seq: len(s.transcript), Data: t, Key: sub.key})
			sess.State, sess.UpdatedAt = string(acp.StateRunning), updated
			if sess.Title == "" {
				sess.Title = title(msg.Content)
			}
			s.mu.Unlock()
			err = s.deps.store.Save(ctx, sess, history, transcript, sub.cancelled)
			s.mu.Lock()
		}
	}
	if err == nil {
		s.saved++ // the staged user message is now durable
		s.saveWarning = false
		return nil
	}
	if undo != nil {
		undo()
	}
	if errors.Is(err, store.ErrLost) {
		s.loseLocked()
		return errSessionLost()
	}
	if errors.Is(err, store.ErrKeyConflict) {
		s.loseLocked()
		return jsonrpc.NewError(jsonrpc.CodeInternalError, "%v", store.ErrKeyConflict)
	}
	if ctx.Err() != nil || sub.cancelled() || errors.Is(err, context.Canceled) {
		return acp.ErrRequestCancelled()
	}
	// Other storage failures retain the existing in-memory fallback.
	s.warnSave(err)
	return nil
}

func errSessionBusy() *jsonrpc.Error {
	return jsonrpc.NewError(jsonrpc.CodeInternalError, "%v", store.ErrBusy)
}

func errSessionLost() *jsonrpc.Error {
	return jsonrpc.NewError(jsonrpc.CodeInternalError, "%v", store.ErrLost)
}

// markLost stops the session from saving: another process owns it now.
func (s *Session) markLost() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loseLocked()
}

// loseLocked revokes work as soon as any ownership check detects a takeover.
// Requires s.mu; cleanup must run outside it because transports may wait on I/O.
func (s *Session) loseLocked() {
	s.activation.Store(activationLost)
	s.lost = true
	s.cancel()
	go s.mcp.Close()
}

func (s *Session) isLost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lost
}
