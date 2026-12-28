# Concurrency model

[Documentation](README.md) · [Project overview](../README.md)

This explains how the code upholds the
[invariants in AGENTS.md](../AGENTS.md#invariants): which locks exist, the
order they are taken in, which goroutines run, who answers each request, and
how resume, lease loss and shutdown meet a running turn. Code is cited by file
and function; comments next to the code remain the detailed reference.

## Locks

### Acquisition order

Take locks only in this order. Locks on the same line are never held
together. A lock may be skipped, but never taken after a later one.

1. `Agent.ownershipMu`
2. `Session.flushMu`
3. `Agent.mu`
4. `Session.mu`
5. `replayStreams.mu`
6. `mcp.Manager.mu`
7. `mcp.server.mu` | `mcp.peer.mu`
8. `jsonrpc.Reply.mu`
9. `jsonrpc.Conn.mu`

Leaves, never held while another lock is taken: the pending prompt groups mutex
in `prompt_retries.go`, the catalog cache mutex in
`cacheCatalog`, `calibration.mu`, `mcp.httpTransport.mu`, and outside these packages
`tools.ShellObserver.mu` and the Windows-only `winproc.Job.mu`.

Where each edge comes from:

| Edge | Where |
| --- | --- |
| `ownershipMu` → `Agent.mu` | `agent.go`: `Agent.renew`, `Agent.dropLocked`, `Agent.acquire`, `Agent.publishRestored` |
| `ownershipMu` → `flushMu` | `Agent.dropLocked` drains a save; `Agent.acquire` holds the live session's `flushMu` across `Store.Acquire`; `Agent.publishRestored` calls `Session.flush` |
| `flushMu` → `Agent.mu` | `Agent.acquire` removes a session that lost ownership while holding its `flushMu` |
| `flushMu` → `Session.mu` | `Session.flush`, `Session.insert`, `Session.savePlanRemoval`, `Agent.saveTitle` and `Agent.acquire` fence session state and ownership against store writes |
| `Session.mu` → `Manager.mu` → `server.mu` | `turn.go`: `Session.request` → `Manager.Snapshot` |
| `ownershipMu` → `Session.mu` | `Agent.publishWarm` fences warm publication after the final durable ownership check |
| `Session.mu` → `Manager.mu` → `peer.mu` | `Session.syncResume` → `Change.Commit` → `peer.fail` (`mcp/catalog.go`) |
| `replayStreams.mu` → `Manager.mu` | Cursor resume commits the prepared catalog at replay completion |
| `Manager.mu` → `peer.mu` | `Manager.Recover` → `peer.err` |
| `Session.mu` → `replayStreams.mu` → `Conn.mu` | Replay registration, buffered live events, output obligations and the final enqueue check. Ordinary capacity acquisition precedes the enqueue check |
| `Session.mu` → `Reply.mu` → `Conn.mu` | `Session.submit` and `Session.insert` settle replies under `Session.mu`; `Reply.settle` delivers under `Reply.mu`, and delivery calls `Conn.untrack` |

### What each lock guards

| Lock | Guards | Why it exists |
| --- | --- | --- |
| `Agent.ownershipMu` (`agent.go`) | Ownership transitions: lease renewal and its loss handling, acquisition, publication and first save of a restored session, and the final ownership check and publication on warm resume | A renewal that finds a session lost must not interleave with a resume that reacquires it. Only background work takes it; turns never do |
| `Agent.mu` (`agent.go`) | `sessions`, `lost`, `operations`, `shuttingDown`, `selectionSaved` | The session map and the `sessionOperation` chain. Held briefly; never across I/O or while waiting for `Session.mu` |
| `pendingPrompts.mu` | Pending session/key groups and their waiters | The reader can attach a retry during setup, validation or a blocked commit. Settlement detaches the group before delivering its replies |
| `Session.flushMu` (`session.go`, `persist.go`) | Serialises session saves, prompt insertion, and plan removal | Each save takes the latest state, so saves cannot reorder. Ownership changes take it to drain an in-flight save, so an old write cannot revive this process's owner ID after a takeover |
| `Session.mu` (`session.go`) | Every mutable `Session` field except those below: settings, `history`, `transcript`, `state`, `queue`, `worker`, `claimed`, `stopTurn`, `closed`, toolbox pins, roots, remembered shell decisions, and the persistence marks `saved`, `dirty`, `lost`, `saveWarning` | Transcript changes and their live update are one step, so a resume snapshot and live updates cannot reorder |
| `mcp.Manager.mu` (`mcp/catalog.go`) | `servers`, `revision`, `closed`, `resources`, each server's `recoveryAttempted`; `preparing.Add` happens under it | Configuration publication is atomic; `Close` cannot miss a preparation in progress |
| `mcp.server.mu` (`mcp/catalog.go`) | The server's `tools` | `server.refresh` revokes stale definitions under it, and `Tool.Call`'s admit check runs under it: the dispatch linearization point. A call is either admitted for the definition it was bound to or refused |
| `mcp.peer.mu` (`mcp/client.go`) | `next`, `calls`, `failure` | `peer.complete` publishes a response before unlocking, so a later failure cannot overtake a received reply |
| `mcp.httpTransport.mu` (`mcp/http.go`) | `version`, `sessionID`, `closed`; `jobs.Add` happens under it | `Close` waits for every admitted HTTP job |
| `jsonrpc.Conn.mu` (`jsonrpc/conn.go`) | `inflight`, `calls`, `lastCall`, output admission and closure | Registers an outgoing waiter at enqueue. Delivery, cancellation and shutdown claim it exactly once |
| `jsonrpc.Reply.mu` (`jsonrpc/reply.go`) | `settled`, the stored result and the delivery binding | Only the first settlement counts, whether from work, the handler's return or a panic |
| catalog cache mutex (`catalog.go`: `cacheCatalog`) | The loaded catalog, its age, the load in flight | At most one load runs; callers wait on its channel outside the lock |
| `calibration.mu` (`calibration.go`) | Per-model byte/token ratios | Shared by every session of the process |

Not lock-guarded, by ownership instead:

- `Session.id`, `cwd`, `deps`, `catalog`, `ctx` and `cancel` are fixed once a
  session is published. `newSession`, `restoreSession` and the `session/new`
  goroutine in `Agent.newSession` write fields without locks only while the
  session is still private; publication under `Agent.mu` orders those writes.
- `Session.budget` belongs to the worker during one turn. Read-group workers
  only call `turnBudget.check`; `turnBudget.record` runs on the worker between
  rounds.
- `sessionOperation.err` is published by closing `done`. `prompt` is set on
  the read loop right after reservation; its readers are read-loop handlers
  or operation goroutines started later.
- The JSON-RPC read loop owns `Agent.initialized` and
  `Agent.otherRequestSeen`. It publishes negotiated capabilities after the
  successful initialize response enters the output queue. Session workers
  read `deps.forms` atomically.

### Where locks must not be held

| Must not hold | Across | How the code avoids it |
| --- | --- | --- |
| any agent lock | `Conn.CallPermission`, `Conn.CallCancellable` | `Session.requestPermission` and `Session.askUser` set state, release `Session.mu`, then call |
| `Session.mu` | store I/O | `Session.savePending`, `Session.claimTurn` and `Agent.saveTitle` use `flushMu` to order writes and leave `Session.mu` free during I/O |
| `Session.mu` | MCP `Prepare`, `Change.Discard`, `Manager.Close`, `Manager.Recover` | `Session.syncResume` prepares before locking and defers `Discard`. `Change.Commit` publishes and revokes bindings under the lock, with transport cleanup on a goroutine |
| `Session.mu` | `tools.New`, `Toolbox.Close`, `AGENTS.md` reads, model requests | `Session.syncResume`, `Session.releaseToolbox`, `Session.refreshInstructions` and `Session.converse` do this work unlocked |
| `Agent.mu` | waiting for `Session.mu`, which a live update holds across `Conn.Notify` | `Agent.setConfigOption` reads pending setup under `Agent.mu` and the operation worker admits the change under `Session.mu` (see [Session operations](#session-operations)) |
| `Session.mu` | waiting for setter output capacity | The setter captures its snapshot under the lock and enqueues output afterwards |
| `Session.mu` | writing a replay snapshot | `historyReplay.write` writes outside the lock; `Session.send` defers live updates meanwhile (see [Resume](#resume)) |
| `flushMu` or `Session.mu` | `Session.Close` | `Close` waits for the worker and admitted saves, which take both. `Agent.dropLocked` and `Agent.acquire` start it with `go` |
| `Agent.ownershipMu` | MCP preparation, replay history output, the catalog load, `restoreSession` | `Agent.open` takes the lock only in `Agent.acquire`, then waits for the catalog (up to `catalogTimeout` when none has loaded) and restores the private session. `Session.syncResume` prepares candidates and writes replay history before the final ownership check. Slow peers and stdout backpressure cannot delay that lock during preparation or history output |
| `Manager.mu` | connecting or closing a server | `Manager.Prepare` and `Manager.Recover` connect unlocked; `Manager.closeResource` closes before locking |

Live updates are the deliberate exception: `Session.send` notifies under
`Session.mu`, so a resume snapshot and live state cannot reorder.
`Conn.Notify` applies backpressure when the 256 ordinary slots are occupied.
The writer releases replay credits under the registry mutex on dequeue.

### Permission and form cancellation on stdout

Each connection has three FIFOs of 256 slots each. Before ordinary admission,
`Conn.CallPermission` reserves a slot for permission cancellation and
`Conn.CallCancellable` reserves one in a separate FIFO for form cancellation.
Both capacity waits run on the worker without transport or session locks.
Under `Conn.mu`, ordinary admission rechecks the context and connection,
registers the waiter, queues the request, and appends its FIFO pointer to
the writer's order channel. Every enqueue records one pointer there. Its
capacity is the sum of all three FIFO capacities, so a producer with a slot
can always publish the line and its order under the lock.

Under `Conn.mu`, delivery checks the pending call's context. A live
call accepts its response and releases the reservation. If the context
has ended, either delivery or the worker queues the original request ID in
the reserved slot and wakes the caller with the context error. Removing the
waiter under the same lock makes later responses harmless. The writer releases
that slot when it dequeues the notification. Session close waits for the
worker, so the cancellation enters the writer's queue before the close reply.

The worker checks cancellation again before tool execution
and under `Session.mu` before storing a remembered decision.
For an MCP tool, the permission context also checks the binding synchronously
when the reader delivers an answer. This covers answers received before the
binding's cancellation callback wakes the worker.

Transport shutdown seals all three FIFOs, releases pending calls and wakes
capacity waiters. The sole writer drains lines in order. After a failed
write it discards remaining lines and releases their slots. During service
the executable subscribes to SIGPIPE so a broken Unix stdout returns EPIPE.
It reports the writer's error after agent cleanup, including during the
final drain after stdin EOF.
[ADR 0034](adr/0034-permission-request-cancellation.md) · [ADR 0046](adr/0046-form-request-cancellation.md)

## Goroutines

Per connection:

| Goroutine | Started by | Ends |
| --- | --- | --- |
| Read loop: handlers in arrival order | `Conn.Serve`, on `main`'s goroutine | input ends or the signal context is cancelled |
| Line reader | `Conn.Serve` → `readLines` | input ends, transport shutdown interrupts a closable input, or at its next line after `Serve` returns |
| Writer, the only stdout writer | `jsonrpc.NewConn` → `Conn.writeLoop` | `Conn.Close`, after flushing all three FIFOs, or on write failure |
| Catalog load | `agent.New` (`go a.catalog()`), then one per load or stale reload in `cacheCatalog` | the load finishes (bounded by `catalogTimeout`) |
| Lease renewal | `agent.New` → `Agent.renewLeases` | `Agent.ctx` is cancelled |
| Selection save, chained in request order | `Agent.rememberSelection` | its save finishes |
| `session/new`, `session/options`, `session/list` work | `Agent.newSession`, `Agent.sessionOptions`, `Agent.listSessions`; tracked by `Agent.jobs` | reply settled |
| One per `sessionOperation` | `Agent.startOperation`; tracked by `Agent.jobs` | its work and `done` |
| Session closers | `Agent.Shutdown`, `Agent.dropLocked`, `Agent.acquire` | `Session.Close` returns |

Per session:

| Goroutine | Started by | Notes |
| --- | --- | --- |
| Worker | `Session.submit`, when the queue gains work and none runs | `Session.work` runs turns one at a time and exits when the queue is empty; `Session.worker` is closed then |
| Prompt withdrawal | `context.AfterFunc` in `Session.submit` | detaches a queued prompt whose request was cancelled |
| Queued prompt rejections | `Session.rejectQueuedLocked`, tracked by `Session.rejections` | settles detached replies off the reader and session lock. Close waits for their admission to stdout |
| Async save or cached retry check | `Session.flushAsync` or `Session.submit`; tracked by `Session.saves` | `Session.Close` waits for it before the lease can be released |
| Read-group workers | `orderedReads` in `parallel_reads.go` | up to `ACPLAUSE_READ_CONCURRENCY` (at most 8) built-in reads against the worker's pinned toolbox. Outcomes are committed on the worker in call order; all join before return |
| Terminal pump | `Session.executeTool` in `terminal.go`, per observed shell call | publishes shell output under `Session.mu` and saves at tool start; joined before the tool finishes |
| MCP close on loss | `Session.loseLocked` | |

The shell pipe can deliver bytes before `startShell` returns. The observer
buffers them immediately within its output cap. Under `ShellObserver.mu`,
a successful start publishes the command and working directory and wakes
the terminal pump. Until then, writes do not signal the pump and even a
timer-driven snapshot returns no output or dropped-byte count.

Per MCP server, all owned by the session's `mcp.Manager`:

| Goroutine | Started by |
| --- | --- |
| Parallel connects, at most four | `Manager.Prepare` |
| Reply sender for server-initiated requests | `newPeer` |
| `tools/list_changed` refresher | `connectServer` → `server.watch` |
| Stdio: process waiter, stdout reader, stdin writer, closer | `startStdio`, `stdioTransport.start` |
| HTTP: closer, one per POST (at most 64), one GET event stream | `httpTransport.start`, `httpTransport.launch`, `httpTransport.startGET` |
| `notifications/cancelled` after a caller stops waiting | `peer.callDispatch` |
| Retiring replaced or discarded servers | `Change.Commit`, `Change.Discard`, `Manager.Recover`, `Manager.Close` |

`context.AfterFunc` callbacks also run on their own goroutines: they are used
for cancellation links in `Agent.reserveOperation`, `Session.insert`,
`Session.executeToolCall`, `connectServer`, `Tool.Call`, and both transports.

## Replies and the insertion boundary

The [prompt admission tables](testing/prompt-admission.md) trace each stage
through activation, retry handling, cancellation and insertion to its tests.

Handlers that wait return a `*jsonrpc.Reply` and settle it later
(`jsonrpc/reply.go`). The reply is bound before the handler runs, so work may
settle it first; only the first settlement counts. A request's context ends
when it is answered, on `$/cancel_request`, or when `Serve` returns.

| Method | Settled by |
| --- | --- |
| `initialize` | the handler on the read loop |
| `session/set_config_option`, `session/set_title` | the session operation worker for admitted setters |
| `session/new` | the goroutine in `Agent.newSession` |
| `session/options` | the goroutine in `Agent.sessionOptions` |
| `session/list` | the job in `Agent.listSessions` |
| `session/resume` | the operation goroutine (`Agent.resumeSession`) |
| `session/close`, `session/delete` | the operation goroutine, or the close handler when there is no active session or earlier work to wait for. Close settles after cleanup even when cancelled. Delete may reject a cancelled waiter early and still runs terminal cleanup |
| `session/prompt`, before submission | `Agent.rejectLater` for an unavailable session, or `Agent.startOperation` for cancellation, failed activation or a stale generation |
| `session/prompt`, after submission | `Session.submit` (closed, lost, recorded key, setup failure, cancellation, command or model checks), `Session.resolveRecorded` (stored owner check), `Session.withdraw` or `Session.Cancel` (queued prompts), `Session.insert` on the worker |
| any handler that panics or a method that does not exist | `Conn` itself |

`session/cancel` is a notification. `Agent.cancelWaitingPrompts` only cancels
chained prompt contexts and never settles them, because a store commit racing
the cancellation may already have crossed insertion. Under the session lock,
`Session.Cancel` stops the active turn, removes queued submissions, detaches
their keyed groups and stops their watches. The next request can reuse a
withdrawn key immediately, even while the old waiters' replies await stdout
capacity.

The **insertion boundary** is `Session.insert` → `Session.claimTurn`
(`persist.go`), on the worker, under `flushMu` and `Session.mu`.
`claimTurn` stages the user message and the running state in one
ownership-checked `Store.Save`; its successful commit is the boundary. Without
a store, or after an ordinary storage failure, the in-memory fallback
crosses it too. Before the boundary, `insert` rejects: `errSessionLost`, `-32800`
Request cancelled, invalid images or an unusable model. After it, `insert`
resolves `messageId` under `Session.mu` before sending `user_message`, so the
response precedes the update on stdout. The turn's context
derives from `Session.ctx`, not from the request, so answering the request
does not stop the turn. `Session.runTurn` then sends exactly one idle
`state_update` under `Session.mu`, `cancelled` whenever the turn's context
ended. If explicit `session/cancel` caused the interruption, the worker
stages any unfinished plan's removal in the save batch at its original
transcript position. The worker holds `flushMu` for the ownership-checked
save and releases `Session.mu` during I/O. Live state remains active and
replay can still capture the original snapshot. After commit, the worker
replaces the in-memory snapshot and sends `plan_removed` and idle under
one acquisition of `Session.mu`. An ordinary save failure retains the
original snapshot and uses the usual warning before cancelled idle.
Ownership loss follows the existing retirement and final-update rules.
[ADR 0041](adr/0041-remove-explicitly-cancelled-plans.md)

After `claimTurn` succeeds, `Session.insert` copies the selected mode into
`turnMode` under `Session.mu` before acknowledging the prompt. A waiting
prompt has no mode snapshot yet. Setters and live resumes can change the
selection during a turn. `Session.request` uses the captured mode for the
system prompt, tool list and execution policy of each round. The worker
clears it under the same lock as the final idle update. Only the selected
mode is saved. [ADR 0044](adr/0044-turn-execution-mode.md)

The reader groups attempts with the same session and key before reserving
setup work or submitting to a live session. Each group occupies one queue
position. Cancelling any member signals the insertion context. Only the
insertion outcome settles the group once its worker has claimed it.
For an explicit `$/cancel_request`, the request-bound reply signals both
the group and its in-flight save on the reader. The signal takes only the
group registry lock. Immediately before opening the SQLite transaction, the
store checks the waiter contexts again to observe cancellation even while a
context callback is still pending.
A terminal operation detaches the old groups. Prompts arriving before a new
resume reservation receive the session-not-found error before joining a group.
Under `Session.mu`, insertion associates the key with the acknowledged message
ID and keeps it with the transcript row for later saves. Recorded retries can
return that ID even while the original turn runs.
A cache hit stops admitting waiters before checking the stored owner on a
goroutine under `flushMu`. Each later retry needs a fresh observation. Close
waits for admitted lookups before releasing the lease.

## Session operations

`sessionOperation` (`lifecycle.go`) orders the session methods that do work
off the read loop. Handlers cannot block, so without it a prompt sent after
`session/resume` could run before the resume published the session, a later
resume could overtake an earlier one, and a close could miss a session that a
pending resume publishes afterwards.

- `Agent.reserveOperation` runs on the read loop, under `Agent.mu`. It links
  the operation to the session's current tail (`previous`), makes it the new
  tail and adds it to `Agent.jobs`. The operation's context also ends with
  `Agent.ctx`.
- `Agent.startOperation` waits on a goroutine for `previous.done`. When its
  context ends first, prompt and setup operations can reject the reply early.
  Every operation waits for its predecessor before closing `done`, which
  publishes `err` under `Agent.mu` and removes the
  operation if it is still the tail.
- **Prompt.** During a cold resume, `Agent.prompt` rejects prompts until the
  writer starts the success response, even if the replay marker has already
  reached the client. Prompts received during the write wait for its success.
  An active session with no pending operations receives new work directly.
  Otherwise a prompt reserves its position in the chain. After predecessors
  finish, it passes the error of the nearest setup still pending at receipt
  to `Session.submit`. A recorded retry can recover its original ID despite
  that error. New work inherits the setup failure. The session owns the reply
  from submission onward.
- **Resume.** The reader reserves a cursor replay before starting any
  background work. A cursor received while an earlier resume, setter or terminal
  operation still owes conflicting updates receives acplause error `1001`.
  A cursor arriving after the last update has been enqueued can wait
  behind the operation for resource cleanup or lease release.
  Cursorless resumes continue to run in arrival order.
- **Close and delete** interrupt active sessions and pending setup. An
  interrupting reservation cancels its predecessors and waits for them to
  finish. The handler first removes the session from the map and calls
  `Session.sealOutput`, so later messages see it gone and the running turn
  stops at once. Closing an absent or inactive session succeeds. A close
  behind pending terminal cleanup waits for that cleanup without cancelling
  it. `Agent.terminalSession` catches a session that a cancelled resume
  published late, closes it and releases the lease. `delete` also removes
  the record. A cancelled close returns `-32800` after its predecessor, active
  worker and lease release finish.
- **Session options.** A query captures the preceding preference write
  (new session) or operation (existing session) on the reader. Its worker
  waits off-loop and reads a snapshot without acquiring a lease. Live
  settings are used only for a locally owned, active session. Setup with
  explicit model or effort entries reserves a preference write at receipt.
  Only an accepted choice from successful setup supplies a value.
- **Set title.** A setter reserves the same operation order and output
  obligation as a config change. The worker looks up the session after
  preceding operations. For a live session, `flushMu` fences insertion and
  ordinary saves through publication of the committed title under `Session.mu`.
  Only the title changes. The worker queues the optional patch and response
  together after releasing the session locks. Stored sessions need no
  activation or lease acquisition. [ADR 0045](adr/0045-session-titles.md)
- **Set config option.** The reader reserves ordering and an output obligation.
  The worker waits for preceding operations, then mutates and captures the
  complete snapshot under `Session.mu`. A mode change updates the selection
  for future turns while the active turn keeps its execution mode.
  The worker waits for capacity without session locks and queues the optional
  notification and successful response in one writer item. Wire admission
  releases the obligation under `replayStreams.mu`.

## Resume

`Agent.open` calls `Agent.acquire`, which runs `Store.Acquire` and the loss
handling below under `ownershipMu`, and under the live session's `flushMu`
when there is one, so old saves finish before ownership changes. Loading the
catalog and restoring happen after both are released.

- **Continuously owned live session** (`Store.Acquire` reports it already
  owned and it is not lost): the same `Session` is reused and a running turn
  continues. Initial settings apply to a copy of the live configuration
  before replay. The operation chain serializes setters and prompt admission
  behind setup. The copy becomes visible with the roots and MCP commit.
  `Session.syncResume` builds the new toolbox and prepares MCP
  servers unlocked. `Agent.publishWarm` checks durable ownership before the
  commit under `Session.mu` and retires the stale generation on loss.
  A toolbox the worker has
  pinned is closed by `Session.releaseToolbox` once the worker lets go.
  `Change.Commit` keeps healthy servers whose configuration is unchanged,
  with their bindings, including a matching connection that recovers during
  preparation, and adds peers that complete setup. It fails the
  remaining old connections, including predecessors of failed replacements,
  which ends their calls with an "outcome may be unknown" error. The current
  model round keeps its own binding snapshot (`modelRound`), so it is never
  redirected to a new server. `server.refresh` revokes definition changes
  from `tools/list_changed` separately. A call already admitted runs on.
- **Replay.** The reader registers the cursor and reserves one ordinary writer
  slot before looking up the session. The registry mutex orders registration
  against the final enqueue of live updates and new permission or elicitation
  requests. Calls relinquish unused capacity before waiting for replay. A
  waiting live sender wakes on cursor registration and rechecks admission.
- The worker takes a transcript cut under `Session.mu` and sends immutable
  history entries outside that lock. Restoration replaces the cut with the
  authoritative transcript. After setup the worker captures current metadata
  and state under the same lock, in live-event order. Once history is admitted,
  catalog publication and enqueueing the reserved item with the marker and
  owed live updates share the replay registry lock. An overflow or cancellation
  that wins that lock leaves the previous configuration intact. Each message
  is a separate NDJSON line. Cursorless resumes send metadata and state directly.
  Successful setup with omitted peers owes one live warning after the response.
  A new cursor receives a retryable conflict until the warning is admitted.
  The warning waits for output capacity outside `Session.mu`. Close joins setup
  output before replying, and the warning stays out of the transcript.
- Overflow cancels the affected replay and uses its reserved item for the
  error and all owed live events, including the trigger. Every history
  enqueue checks the generation and cancellation again. The writer releases
  charged frames, bytes and the completion reservation when it takes the
  item. The limits and retry behavior are in
  [ADR 0035](adr/0035-resume-write-and-replay-admission.md).
- **Discontinuous ownership.** Acquisition withdraws queued prompts and registers
  any claimed turn's remaining output under the old session's lock before marking
  it lost and removing it from the map. Close and acquisition share this
  obligation. Cancelling the cursor leaves it in force until the final idle
  enters the stream or the worker withdraws the claim before insertion.
  The resume worker joins its cleanup outside the
  agent and session locks before queuing replacement state. With a cursor,
  buffered completion updates from the retiring turn follow the marker, including its
  final idle. The replacement state follows them. A new session is restored
  from the store, repairing a turn its last process left unfinished. It stays
  private until `Agent.publishRestored` saves it under `ownershipMu` and
  publishes it under `Agent.mu` for lease tracking, unless the request was
  cancelled, the agent is shutting down or the session was lost meanwhile.
  On failure `Agent.resume` closes the restored session and releases its
  lease. Its activation stays pending while the success response waits in
  the output queue. During the response's own write, prompt and config requests
  reserve operations in reader order. Only a full successful write activates
  the generation and releases the waiting operations. The writer only changes
  atomic state and signals completion. Close, deletion, shutdown and lease
  loss fence the generation. Staged key groups can be withdrawn before the
  write finishes. Later requests can reuse a withdrawn key.

## Lease loss

Loss is detected at these points:

- `Agent.renew`, every `store.LeaseRenewal`, under `ownershipMu`. For each
  lost ID, `Agent.dropLocked` revokes activation, records the loss under
  `Agent.mu`, and cancels the operation chain captured at the check. A resume
  reserved after the check can still restore the session. The agent drains
  `flushMu` and starts close on a goroutine. Resume, close and shutdown can
  join that cleanup until the old generation queues its final update.
- `Session.flush`, `Session.claimTurn`, or a recorded retry receiving
  `store.ErrLost`, under `flushMu` and `Session.mu`. `Session.loseLocked`
  revokes activation while the session remains cached. A prompt received
  while that lost generation still has a pending operation gets `-32002`
  with its session ID. With no pending operation it receives the ownership
  error.
- `Agent.acquire`, when the live session was not continuously owned.
- `Agent.publishWarm`, when the lease changed during setup or replay. The
  current resume reports lease loss and later resume reservations can still
  reacquire the session.

`Session.loseLocked` sets `lost`, cancels `Session.ctx` and closes MCP servers
on a goroutine. A running turn's context is cancelled, so the turn ends with
an idle `cancelled` state; save-failure and turn time-limit notices are
suppressed. `Session.flush` stops saving. `Session.submit`, `Session.insert`
and `Session.updatePlan` refuse with `errSessionLost`. A prompt whose
`claimTurn` committed before the loss is acknowledged and then cancelled.
`Agent.release` skips lost sessions, since the lease belongs to the other
process.

## Shutdown

`cmd/acplause` calls `Agent.Shutdown` after `Conn.Serve` returns, then
`Conn.Close`. `Serve` returning cancels every pending request context, so
queued prompts are withdrawn and waiting operations rejected. `Shutdown`:

1. cancels `Agent.ctx`, the parent of every session context and operation;
2. sets `shuttingDown` and empties the session map;
3. closes sessions and releases their leases in parallel. Close joins each
   worker and admitted save, including its final foreground updates;
4. joins `Agent.jobs`, including cleanup started by lease renewal, then waits
   for the last queued model-selection save.
   Staged selection writes hold their arrival position until the config
   operation succeeds or is withdrawn. Already accepted preferences can
   finish saving after session cancellation.

The store closes after `Shutdown` returns.
