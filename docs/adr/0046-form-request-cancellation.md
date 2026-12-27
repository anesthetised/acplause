# ADR 0046: Reserve cancellation capacity for pending forms

- Status: accepted
- Date: 2026-12-27
- Issue: [#264](https://github.com/anesthetised/acplause/issues/264)
- Extends [ADR 0011](0011-structured-user-questions.md) and supersedes the form exception in decision 4 of [ADR 0034](0034-permission-request-cancellation.md).
- Protocol: [ACP beta.9 elicitation cancellation](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/elicitation.mdx#session-cancellation) and [closing active sessions](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-setup.mdx#closing-active-sessions).

## Context

When cancelled work stops waiting for a form, the agent must cancel the
individual request. Closing a session requires cancelling all its pending
forms before replying. A full ordinary queue could drop that notification.
Waiting for space could stall the worker or the reader delivering a racing
answer. Sharing permission reservations would let forms exhaust the capacity
available to permissions across sessions.

## Decision

1. Give each connection 256 form cancellation slots alongside its 256
   permission cancellation slots and 256 ordinary slots. Before sending
   `elicitation/create`, the worker reserves a form slot, then waits for
   ordinary capacity. Both waits observe cancellation and shutdown outside
   the locks. A request that loses admission, including to a replay barrier,
   releases its slots and emits nothing.
2. Apply the response rules of ADR 0034 to both kinds of request. Under
   `Conn.mu`, a response to a live call releases its reservation. If the
   context has ended, the worker or reader uses the reservation to enqueue
   one `$/cancel_request` with the original ID before waking the caller.
   Remove the waiter in the same critical section. Ignore late responses.
3. Keep one enqueue order across all three queues. The writer releases
   each queued slot on dequeue. Session close joins the worker, so the
   cancellation and final foreground updates precede the close reply.
   Transport shutdown releases pending reservations, wakes blocked senders
   and drains queued output in order while writes succeed.

## Consequences

Each connection allocates an extra fixed buffer and 256 additional entries
in the writer's order channel. A 257th form waits until a reservation is
free. Both request types still use ordinary capacity for the request itself.
While the connection is open, a stalled stdout can delay delivery but cannot
prevent enqueueing cancellation of an admitted form. A broken transport can
still prevent the client from receiving queued messages.
