# ADR 0045: Rename stored sessions without taking ownership

- Status: accepted
- Date: 2026-12-27
- Issue: [#262](https://github.com/anesthetised/acplause/issues/262)
- Extends [ADR 0004](0004-sqlite-storage.md) and [ADR 0035](0035-resume-write-and-replay-admission.md)
- Protocol: [ACP beta.9 session titles](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-titles.mdx)

## Context

Clients can rename sessions from a list of past conversations or during a
turn. Resuming a session to rename it could displace another window, load
the catalog or start MCP servers. An ordinary save from the previous owner
could also overwrite a title changed outside that window.

## Decision

1. Advertise `session.title`. Trim surrounding whitespace, keep the remaining
   plain text and reject empty titles with `-32602`. A missing session returns
   `-32002` with its ID. Return the stored title only after a successful commit.
2. Write the existing title column in a dedicated transaction. Keep the
   last conversation activity time and list ordering. A stored rename leaves
   the session inactive. A live rename takes the same save lock as prompt
   insertion through the update of the in-memory title. The existing first
   prompt rule generates a title only while the title is empty.
3. Reject a live foreign lease with `-32603`, even when idle. Clear an expired
   foreign lease in the rename transaction so the stale writer cannot save or
   renew. Never claim the lease. Refuse an unfenced change to a local row
   during the short interval between creation and publication.
4. Serialize with other session operations. After a successful change to a
   live title, queue a title-only `session_info_update` immediately before
   the response. A repeated title needs no patch. A failed write leaves the
   live title alone. A cancellation that races a successful commit cannot
   turn that commit into a failure.

## Consequences

Users can rename a session before the first prompt and after closing it.
To rename a session held by another window, use that window or close the
session there first. The operation needs no schema migration, model request,
or change to tool permissions.
