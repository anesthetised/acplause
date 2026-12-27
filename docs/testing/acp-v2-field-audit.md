# ACP v2 beta.9 field audit

This companion to the [coverage matrix](acp-v2-coverage.md) records the
non-auth review for [#261](https://github.com/anesthetised/acplause/issues/261).
It follows the [pinned schema](../../testdata/schema/v2/schema.json) and
[protocol text][protocol] at [the same commit](../../testdata/schema/v2/VERSION).
It covers what acplause reads, forwards, saves or produces. Client rendering
and optional features with no producer have separate entries in the matrix.

**The main conformance gap is cancellation of a pending form when stdout is
backed up.** The current queue can drop a required cancellation. Prompt
metadata recovery and the limits of forwarding also need review below.

## How to read the schema

For each method, inspect its request, response or notification in `$defs`,
then the referenced objects and tagged alternatives. Check `required`,
nullable types, defaults and the three deserialization annotations separately.

- `x-deserialize-default-on-null` allows recovery on input even for fields
  whose wire type is an array. A sender should omit an optional empty
  collection or send `[]` where allowed.
- `x-deserialize-default-on-error` marks fields for fallback when unreadable.
  `x-deserialize-skip-invalid-items` concerns individual list members.
  Neither changes the schema that [stdout validation](../../e2e/schema_test.go)
  applies. The table distinguishes receiver behavior from arrays acplause
  only produces.
- [Open variants][extensions] admit custom `_` names and future standard names.
  An unknown property carries no authority. A malformed known variant cannot
  use an open fallback. An unsupported operation that requires understanding
  a variant fails with `-32602`.

## Requests from the client

| Object or field | Behavior and evidence |
| --- | --- |
| [Initialization][init] | Read `protocolVersion` first. For v2 require string `info.name` and `version`, ignore optional `title` and metadata. Newer clients can downgrade with unreadable info. Missing, null or malformed `capabilities`, `elicitation` or `form` leave forms disabled. Only an object at the exact form path enables them. Unknown siblings do not interfere. See `internal/acp/initialize.go`, `internal/acp/elicitation_test.go`, `e2e/protocol_test.go` and `e2e/elicitation_test.go`. |
| [Workspace][setup] and [discovery][options] | New, resume and options require absolute `cwd`. Absent, null or empty `additionalDirectories` supply no extra roots. Invalid entries reject the request. Resume takes the requested list as a whole. Options with absent or null `sessionId` previews a new session, otherwise it queries the named session without acquiring it. See `internal/acp/options_test.go`, `e2e/resume_test.go` and `e2e/session_options_test.go`. |
| New and resume `systemPrompt` | Absent or null uses agent instructions. Every other value fails before setup, including append, override and unknown modes. See `e2e/system_prompt_test.go`. |
| [MCP configuration][mcp] | Omitted, null and empty `mcpServers`, stdio `args` and `env`, and HTTP `headers` each mean an empty list. No item skipping. Null arguments, missing or null entry values, duplicate server names and unknown transports fail before connecting. Empty string values survive. The decoder retains raw objects but setup projects only recognized fields. The resume list replaces prior peers. Configs and credentials stay out of history. See `internal/acp/mcp_test.go`, `e2e/mcp_setup_validation_test.go`, `e2e/mcp_lifecycle_test.go`. Connection failures after validation allow partial setup in `e2e/mcp_partial_setup_test.go`. |
| [Initial settings][initial] and setter | Absent, null or empty `configOptions` requests no overrides. Malformed entries, duplicate IDs and unsupported types reject the whole request even on unknown IDs. Valid entries apply in order, ignoring unavailable IDs, types mismatched to the option and unavailable values at that point. The live setter rejects such choices. `id` takes a string and `boolean` preserves false. See `internal/acp/options_test.go`, `internal/agent/options.go`, `e2e/session_options_test.go`, `e2e/speed_test.go`. |
| [Rename][titles] | `session/set_title` requires a session ID and nonblank title. Surrounding whitespace is trimmed. `_meta` and unknown properties do not affect storage. A missing row returns `-32002` with its ID. A changed live title emits a title-only patch, leaving the activity timestamp unchanged. The result carries the saved title even for an inactive session. See `internal/agent/title_test.go`, `e2e/session_title_test.go` and [ADR 0045](../adr/0045-session-titles.md). |
| [List][list], close, delete and session cancellation | Absent or null list `cwd` means unfiltered. Empty or relative paths fail. Missing, null and empty `cursor` start at offset zero. Invalid encodings or offsets fail. Close, delete and cancel take a session ID and no optional operational inputs. See `internal/agent/agent.go`, `e2e/sessions_test.go`, `e2e/delete_test.go`, `e2e/lifecycle_test.go`. |
| [Prompt][prompt] and retry | Missing or null `prompt` fails. Clients must send at least one block, though the agent tolerates `[]`. No block skipping. Unadvertised, custom and future blocks reject the submission before insertion. Absent or null `idempotencyKey` disables deduplication. Supplied keys require 1–255 Unicode characters. A retained key returns the original ID across compaction and restart. See `internal/acp/content.go`, `e2e/prompt_content_test.go`, `e2e/prompt_retries_test.go`. |

### Content, annotations and metadata

[Prompt content][content] has two paths. `internal/acp/content.go` keeps raw
block JSON for echo and replay. `internal/acp/prompt_content.go` validates
new submissions. Only fields belonging to the selected variant affect
interpretation. For example, an unrelated `text` object on a link is opaque.
The tests in `e2e/opaque_content_test.go` also restore older custom and future
blocks that new submissions cannot use.

- On supported blocks, omitted and null `annotations` and `_meta` need no
  value. Annotations can carry string `audience` roles, `lastModified` and
  `priority` from zero through one. Custom and future roles and icon themes,
  opaque keys, explicit nulls and large JSON integers survive in the block.
  See `internal/acp/prompt_content_test.go` and `e2e/prompt_content_test.go`.
- Image `uri` is optional. Links require a name and absolute URI. Optional
  `title`, `description`, `mimeType`, unsigned `size` and `icons` are retained.
  Icons require `src` and may include `mimeType`, `sizes`, `theme` and `_meta`.
  Embedded resources require a URI and text or base64 blob. Their MIME type
  and metadata are optional. No icon fetch occurs. Model input uses text,
  link labels and URIs, embedded text, omission markers for blobs and
  separately validated images. See `internal/agent/text.go`,
  `e2e/lifecycle_test.go` and `e2e/prompt_images_test.go`.
- **Recovery differs from the annotations.** The validator rejects malformed
  optional block fields such as negative link size, invalid priority, a
  relative image URI or array-valued `_meta`. It also rejects invalid entries
  in all three incoming lists marked for skipping (`audience`, `icons`,
  `sizes`). It never echoes a partly repaired block. The operational
  `prompt` array itself has no such annotation.
- Request, capability and response `_meta` outside echoed content is ignored.
  No trace context or custom capability is inferred. Under the [patch rules][meta],
  omission leaves entity metadata alone, null clears all keys and a null
  member removes that key. Chunk metadata belongs to the chunk. The agent
  emits no entity metadata patches or clears. A block's metadata stays
  nested in the content. No general-purpose metadata merge is implemented.
- `internal/agent/mcp.go` builds new tool content from MCP results. It
  flattens text, links and embedded text and reconstructs validated images.
  It retains structured JSON within the output limit. The projection drops original
  per-block annotations, image URIs and `_meta`. For images this is an
  intentional trust boundary. `e2e/mcp_images_test.go` requires exactly
  the type, MIME type and validated data on each reconstructed image.

## Agent requests and client replies

| Surface | Behavior and evidence |
| --- | --- |
| [Permission][tools] | Sends a title and offered options with a tool patch or a command, cwd and tool call ID. No separate description or terminal ID. Only `selected` with a matching offered allow ID grants permission. Cancelled, unknown, mis-cased, malformed or unmatched answers never authorize. Raw permission replies are not replayed. See `internal/acp/permission.go`, `e2e/permission_test.go` and `e2e/remembered_permission_test.go`. |
| [Form schema][forms] | Session and tool IDs identify a form. Optional title, description, required list, choice descriptions, bounds, formats and defaults are emitted when applicable. Zero bounds, false defaults and empty selections survive. Single choices use `enum` or `oneOf`, multi-select uses string `enum` or titled `anyOf`. See `internal/forms/constraints_test.go`, `internal/forms/typed_test.go`, `e2e/form_constraints_test.go`. |
| Form response | Only `accept` consumes `content`. Omitted or null content supplies no answers. Required answers must exist, unanswered optional fields stay absent, defaults never fill answers and null field values fail. Decline, cancel and unknown actions all fail the tool without accepting answers. See `internal/forms/answers.go`, `internal/forms/questions_test.go`, `e2e/elicitation_test.go`. |

## Outgoing snapshots, patches and replay

The remaining non-auth skip-invalid-items lists are **sent** to clients.
Their receiver recovery rules do not justify skipping malformed setup
entries, permission options or form constraints. The agent constructs
the following shapes and the e2e harness validates emitted examples.

| Producer | Output and evidence |
| --- | --- |
| Setup, list and config | Options, new and resume send complete config and command lists. Optional empty lists are omitted. Selects carry flat values or groups, optional descriptions and categories. Booleans omit options. The setter returns the complete list and changes trigger a replacement update. Static `/compact` omits input. List always sends a sessions array, omits empty roots, absent titles and the last page's `nextCursor`. Activity patches can update `updatedAt` alone. See `e2e/catalog_test.go`, `e2e/config_updates_test.go`, `e2e/commands_test.go`, `e2e/sessions_test.go`. |
| Messages and plans | Message and thought chunks append to their IDs. Replay replaces content from snapshots. Plans replace all entries for an ID, with persisted removal on explicit cancellation of unfinished work. Stored plan snapshots retain raw unknown fields, metadata and variants. See `e2e/replay_test.go`, `internal/acp/plan_test.go`, `e2e/plan_test.go`. |
| Tools and terminals | Tool patches merge name, title, kind, status, content, locations and raw input/output when present. Locations may omit line. Diffs have changes and an optional Git patch. Terminal starts with command and cwd. Independently encoded byte chunks append until a bounded output snapshot replaces them. Exit status can be empty, carry a signal or retain exit code zero. No terminal size or individual cancel marker. See `internal/acp/update.go`, `e2e/tools_test.go`, `e2e/terminal_test.go`, `internal/acp/terminal_test.go`. |
| [State, usage and notices][lifecycle] | State replaces the previous snapshot. Idle can omit the stop reason during synchronization. Only error stops carry an error. No `unknown` state producer. Omitted `background` means unreported. Usage sends used, size and cumulative USD cost together when counts and window are known. Notices with optional descriptions and usage are live, outside transcript replay. See `e2e/store_test.go`, `e2e/lifecycle_test.go`, `e2e/usage_test.go`. |
| Compaction | Status patches identify the same compaction. Summary content or failure details accompany the outcome when available. The retained snapshot replaces intermediate statuses. See `internal/agent/compact.go`, `e2e/compaction_test.go`. |

[Resume][replay] with absent or null `replayFrom` sends current metadata and
state without history or marker. Only `type: "start"` requests replay.
Malformed or unsupported cursors fail with `-32602`. A completed replay,
including an empty one, ends with one marker before held live updates,
new client requests and current synchronization. Truncation has no marker.
Cold admission depends on successful response delivery. See
`e2e/sessions_test.go`, `e2e/replay_test.go`, `internal/agent/replay_admission_test.go`
and [ADR 0035](../adr/0035-resume-write-and-replay-admission.md).

**Storage boundary.** `internal/agent/persist.go` recognizes the agent's own
transcript entry kinds. An unknown stored kind fails restoration. Typed
outer updates and tool-content wrappers can lose unknown properties on
decode. Raw blocks and plans have stronger preservation. The agent does
not accept arbitrary `session/update` streams from clients.

## JSON-RPC and cancellation

- [Batches][transport] fail once with `-32600` and null ID, without running
  members. After initialization unknown requests get `-32601` and unknown
  notifications are ignored. Null params are treated as omitted. Names are
  case-sensitive. Invalid response envelopes do not consume pending calls.
  A result may carry `error: null`. Optional error data is normally absent
  or null, with structured details for unsupported versions and unknown
  sessions. See `internal/jsonrpc/envelope_test.go`, `internal/jsonrpc/conn_test.go`,
  `e2e/envelope_test.go` and `e2e/protocol_test.go`.
- [Request cancellation][cancel] matches the sender's pending request by
  ID value. Unknown or settled IDs have no effect. The original request
  still receives one response. Cancellation before insertion withdraws
  pending attempts sharing a key with `-32800`. After insertion they succeed
  with the message ID. `session/cancel` stops foreground work and withdraws
  queued prompts. Final tool results precede idle with `cancelled`. See
  `e2e/lifecycle_test.go`, `internal/agent/prompt_retries_test.go` and
  `e2e/prompt_response_order_test.go`.
- [ADR 0034](../adr/0034-permission-request-cancellation.md) reserves capacity
  for each admitted permission's cancellation. Late answers cannot resume
  work. Close waits for cleanup even when the close request is cancelled.
  Forms use ordinary capacity. See `internal/jsonrpc/permission_test.go`,
  `e2e/permission_test.go` and `e2e/elicitation_test.go`.

## Follow-ups

1. **[Guarantee cancellation for admitted forms](https://github.com/anesthetised/acplause/issues/264).** [Beta.9][form-cancel]
   requires individual cancellation when the originating work is cancelled
   and cancellation of all pending session elicitations before a close reply.
   `TestCallCancellableBackpressure` in `internal/jsonrpc/cancellable_test.go`
   demonstrates that `internal/jsonrpc/conn.go` can drop the notification on
   a full ordinary queue. Reconcile ADR 0034 with this requirement and test
   cancellation, close ordering, late answers and shutdown under saturation.
2. **[Resolve optional prompt recovery](https://github.com/anesthetised/acplause/issues/265).** Compare strict rejection with the
   schema's fallback and item-skipping annotations. Any change must keep
   accepted content faithful across echo and restart while ensuring valid
   outgoing frames. Test mixed valid and invalid icons, sizes and audiences,
   separately from required fields and unsupported blocks.
3. **[Define metadata retention at projection boundaries](https://github.com/anesthetised/acplause/issues/266).** Review which MCP
   metadata can safely follow transformed content under [extensibility][meta].
   Cover nested metadata, annotations and redaction in projection and restart
   tests. Before adding new transcript producers, specify how older readers
   handle new kinds and preserve opaque wrapper fields.

[titles]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-titles.mdx
[protocol]: https://github.com/agentclientprotocol/agent-client-protocol/tree/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2
[extensions]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/extensibility.mdx#validation
[meta]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/extensibility.mdx#the-_meta-field
[init]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/initialization.mdx
[setup]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-setup.mdx
[options]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-config-options.mdx#querying-options
[initial]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-config-options.mdx#how-the-agent-handles-initial-values
[mcp]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-setup.mdx#mcp-servers
[list]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-list.mdx#pagination
[prompt]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/prompt-lifecycle.mdx#1-user-message
[content]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/content.mdx
[tools]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/tool-calls.mdx#requesting-permission
[forms]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/elicitation.mdx#form-mode
[lifecycle]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/prompt-lifecycle.mdx
[replay]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-setup.mdx#replay-complete
[transport]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/transports.mdx#no-batches
[cancel]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/cancellation.mdx
[form-cancel]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/elicitation.mdx#session-cancellation
