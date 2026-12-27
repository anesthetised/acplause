# ADR 0048: Preserve ACP replay metadata and limit MCP result projection

- Status: accepted
- Date: 2026-12-27
- Issue: [#266](https://github.com/anesthetised/acplause/issues/266)
- Clarifies [ADR 0004](0004-sqlite-storage.md) recovery and decisions 4 and 9 of [ADR 0007](0007-mcp-servers.md). Amends the omission markers in its decision 10.
- Protocol: [beta.9 content][content], [metadata forwarding][meta] and [metadata patches][patches]

## Context

Replay sends an existing ACP object to a client. Its extensions may have
meaning only to that client. An MCP tool result goes through a different
operation. The agent combines text, renders links and builds validated
images. Copying a source block's metadata to that output could expose
server details or attach annotations to unrelated content.

## Decisions

1. Preserve unknown members and `_meta` on stored ACP updates and their
   nested objects. Keep nulls, empty collections and large numbers in
   opaque values. Leave metadata on its original object, including patch
   clears. Decode only the fields of the selected tool content variant.
   Replay can carry a variant that acplause cannot produce.
2. Keep typed fields authoritative during recovery. A failed tool replaces
   its unfinished preview and output, retaining terminal references and
   their metadata. Repaired terminal exits and compaction statuses survive
   the next restart. Never reapply an old snapshot over those changes.
3. Keep the existing SQLite format. The row kind determines the ACP
   discriminator. Reject conflicting identities and fail resume on an
   unknown kind before repairing or rewriting the transcript. A new
   producer needs a compatibility plan for older readers. Keep the
   [ADR 0041](0041-remove-explicitly-cancelled-plans.md) empty snapshot for
   plan removal, with removal metadata outside the synthetic plan.
4. Build new ACP content from the exact MCP fields needed for display.
   Omit protocol `_meta`, annotations, image URIs and unknown properties.
   Preserve link and embedded text resource URIs in the rendered text.
   Emit only type, MIME type and validated data on images under
   [ADR 0009](0009-image-tool-results.md). Use fixed omission labels
   instead of quoting an arbitrary type or MIME value in diagnostics.
5. Treat `structuredContent` as application JSON, including any keys named
   `_meta`, `annotations` or `uri`. Preserve it within the existing 256 KiB
   limits on text and ACP `rawOutput`. Configuration, environment values,
   headers and upstream session IDs remain private to the MCP connection.

## Consequences

No migration or new entry kind is needed. Older binaries may discard
extensions when they rewrite known rows. The agent does not merge metadata
across entities or infer new permissions from it. Tool output is conversation
data. A tool that returns credentials as text or application JSON exposes
them to the model, client and local history.

[content]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/content.mdx
[meta]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/extensibility.mdx#the-_meta-field
[patches]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/extensibility.mdx#metadata-patches
