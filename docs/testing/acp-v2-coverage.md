# ACP v2 conformance matrix (non-auth)

This matrix tracks [#157](https://github.com/anesthetised/acplause/issues/157)
against the ACP [schema](../../testdata/schema/v2/schema.json) from
[2.0.0-beta.9](https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v2.0.0-beta.9)
at commit [`5ae7a2a5`](https://github.com/agentclientprotocol/agent-client-protocol/tree/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd).
See the [schema pin](../../testdata/schema/v2/VERSION)
and the [beta.9 field audit](acp-v2-field-audit.md) for optional fields,
forward compatibility, replay and cancellation. The [T3 smoke record](t3-first-class-smoke.md)
tracks actual client rendering separately.

[The inventory test](../../internal/acp/coverage_matrix_test.go) runs under
`just check` in CI. It checks one row per distinct `x-method` and its direction,
named `SessionUpdate` discriminator and capability property other than `_meta`.
It also checks the schema pin and local evidence paths in both documents.
Run it alone with `go test ./internal/acp -run '^TestCoverageMatrix$'`.
Behavior still needs focused tests. The [e2e validator](../../e2e/schema_test.go) checks each complete
stdout line against the pinned root schema and the specific response, error
or method parameter definition.

**Covered** means implemented and tested within the stated scope.
**Partial** marks an implementation gap. **Deferred** identifies a tracked
feature. **Unsupported** means no handler,
producer or capability today. **Excluded** refers to [ADR 0023](../adr/0023-external-credential-management.md).
The [historical beta.4 audit](#beta4-audit) records earlier decisions.

## Methods

| Method | Direction | Status | Evidence |
| --- | --- | --- | --- |
| `initialize` | client→agent | Covered | `e2e/protocol_test.go`, `internal/agent/methods_test.go` |
| `session/options` | client→agent | Covered | Read-only discovery and initial values on new and resumed sessions ([e2e](../../e2e/session_options_test.go), [handlers](../../internal/agent/options_test.go), ADR 0043). |
| `session/new` | client→agent | Covered | `e2e/sessions_test.go`, `internal/agent/methods_test.go` |
| `session/prompt` | client→agent | Covered | `e2e/lifecycle_test.go`, `e2e/prompt_images_test.go`, `e2e/prompt_retries_test.go` |
| `session/cancel` | client→agent | Covered | `e2e/lifecycle_test.go`, `internal/agent/queue_test.go` |
| `session/list` | client→agent | Covered | `e2e/sessions_test.go`, `e2e/store_test.go` |
| `session/resume` | client→agent | Covered | `e2e/replay_unix_test.go`, `internal/agent/resume_setup_test.go` |
| `session/close` | client→agent | Covered | `e2e/sessions_test.go`, `e2e/store_retake_test.go` |
| `session/delete` | client→agent | Covered | `e2e/delete_test.go` |
| `session/set_title` | client→agent | Covered | `e2e/session_title_test.go`, `internal/agent/title_test.go`, [ADR 0045](../adr/0045-session-titles.md). |
| `tool_call/cancel` | client→agent | Unsupported | No per-call cancel capability in `internal/acp/update.go`. Unhandled requests return `-32601` after initialization. |
| `terminal/cancel` | client→agent | Unsupported | No per-terminal cancel capability in `internal/acp/terminal.go`. The same unknown-method rule applies. |
| `session/set_config_option` | client→agent | Covered | [Mode changes](#mode-changes-during-foreground-work), `e2e/selection_test.go`, `e2e/mode_test.go`, `e2e/speed_test.go` |
| `session/update` | agent→client | Covered (see variants) | `e2e/replay_test.go`, `e2e/lifecycle_test.go` |
| `session/request_permission` | agent→client | Covered | `e2e/permission_test.go`, `e2e/remembered_permission_test.go`. All four option kinds for the native shell (ADRs 0029 and 0030), once-only elsewhere |
| `elicitation/create` | agent→client | Covered for forms in session scope with `toolCallId` | `e2e/elicitation_test.go`, `e2e/form_constraints_test.go`. Other scopes deferred in #139. |
| `elicitation/complete` | agent→client | Deferred #140 | no non-auth producer |
| `$/cancel_request` | both | Covered | `internal/jsonrpc/conn_test.go`, `internal/jsonrpc/cancellable_test.go`, `internal/jsonrpc/permission_test.go`, `internal/agent/elicitation_test.go`, `e2e/elicitation_test.go`. [Reserved form cancellation](../adr/0046-form-request-cancellation.md). |
| `auth/login` | client→agent | Excluded | ADR 0023 |
| `auth/logout` | client→agent | Excluded | ADR 0023 |
| `auth/status` | client→agent | Excluded | ADR 0023 |
| `auth/status_update` | agent→client | Excluded | ADR 0023 |

[Batch rejection][beta-batches] applies at the transport layer.
See `internal/jsonrpc/conn_test.go`, `e2e/protocol_test.go` and
`e2e/prompt_response_order_test.go`.

## `session/update` variants

| Variant | Status | Evidence |
| --- | --- | --- |
| `user_message` | Covered | `internal/agent/prompt_images_test.go`, `e2e/lifecycle_test.go` |
| `user_message_chunk` | Deferred #148 | single-message echo is used |
| `agent_message` | Covered | `e2e/replay_test.go` |
| `agent_message_chunk` | Covered | `e2e/lifecycle_test.go` |
| `agent_thought` | Covered | `e2e/replay_test.go` |
| `agent_thought_chunk` | Covered | `e2e/lifecycle_test.go` |
| `state_update` | Covered for `running`, `requires_action`, `idle` | `e2e/lifecycle_test.go`, `e2e/permission_test.go` |
| `tool_call_update` | Covered | `e2e/tools_test.go` |
| `tool_call_content_chunk` | Deferred #147 | no streaming producer |
| `terminal_update` | Covered | `e2e/terminal_test.go`, `internal/acp/terminal_test.go` |
| `terminal_output_chunk` | Covered | `e2e/terminal_test.go`, `internal/agent/terminal_test.go` |
| `plan_update` | Covered | `items` snapshots in `internal/acp/plan_test.go`, `e2e/plan_test.go`. No `markdown` producer. |
| `plan_removed` | Covered for unfinished plans on explicit cancellation (ADR 0041) | `e2e/plan_test.go`, `e2e/plan_unix_test.go`, `internal/agent/plan_test.go` |
| `available_commands_update` | Deferred #146 | the command list is static (ADR 0015) |
| `config_option_update` | Covered for client setters | [Ordered complete snapshots](../../e2e/config_updates_test.go). Agent-initiated catalog changes remain in #144 |
| `session_info_update` | Covered | `e2e/sessions_test.go`, `e2e/session_title_test.go` |
| `replay_complete` | Covered | `e2e/replay_test.go`, `internal/agent/resume_setup_test.go` |
| `usage_update` | Covered for complete updates | [Beta.9](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/prompt-lifecycle.mdx#session-usage-updates) allows partial updates. acplause sends `used`, `size` and `cost` together (`e2e/lifecycle_test.go`, `e2e/usage_test.go`). |
| `notice` | Covered | `e2e/turn_timeout_test.go`, `e2e/store_test.go` |
| `compaction_update` | Covered | `e2e/compaction_test.go`, `e2e/commands_test.go` |
| `compaction_summary_chunk` | Deferred #149 | snapshot form only |
| `subagent_update` | Unsupported | No owned child sessions or child replay in `internal/agent/replay.go`. |
| `session_message` | Unsupported | No inter-session message producer in `internal/acp/update.go`. |
| `session_message_chunk` | Unsupported | No inter-session stream or corresponding replay snapshot. |

## Capabilities

Names use the schema definition and property so that each `cancel` is
unambiguous. Acplause sends the agent group and reads the client group
during [initialization](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/initialization.mdx).
The last three markers belong to individual updates.

| Capability | Status | Evidence |
| --- | --- | --- |
| `AgentCapabilities.session` | Covered | All seven baseline methods (new, list, resume, close, prompt, cancel, update) above. `e2e/protocol_test.go` checks the advertised object. |
| `SessionCapabilities.options` | Covered | Discovery and initial settings in `e2e/session_options_test.go`. |
| `SessionCapabilities.delete` | Covered | `e2e/delete_test.go` |
| `SessionCapabilities.additionalDirectories` | Covered | `e2e/tools_test.go`, `internal/acp/options_test.go` |
| `SessionCapabilities.title` | Covered | `e2e/protocol_test.go`, `e2e/session_title_test.go`. |
| `SessionCapabilities.systemPrompt` | Unsupported | Even the baseline `append` mode is unavailable. `e2e/system_prompt_test.go` checks rejection. |
| `SessionSystemPromptCapabilities.mode` | Unsupported | No extra modes advertised in `internal/acp/initialize.go`. |
| `SessionSystemPromptModeCapabilities.override` | Unsupported | Setup rejects every non-null system prompt. |
| `SessionCapabilities.prompt` | Covered | `e2e/protocol_test.go`, `e2e/prompt_content_test.go` |
| `PromptCapabilities.image` | Covered for PNG/JPEG | `e2e/prompt_images_test.go` |
| `PromptCapabilities.embeddedContext` | Covered with blob limitations below | `e2e/lifecycle_test.go` |
| `PromptCapabilities.audio` | Deferred #153 | Unadvertised and rejected in `e2e/prompt_content_test.go`. |
| `SessionCapabilities.mcp` | Covered | `e2e/protocol_test.go`, `e2e/mcp_setup_validation_test.go` |
| `McpCapabilities.stdio` | Covered | `e2e/mcp_test.go` |
| `McpCapabilities.http` | Covered | Streamable HTTP in `e2e/mcp_http_test.go`. |
| `ClientCapabilities.elicitation` | Covered for forms | `internal/acp/elicitation_test.go` |
| `ElicitationCapabilities.form` | Covered | `e2e/elicitation_test.go` |
| `ElicitationCapabilities.url` | Deferred #140 | Never requested. URL support alone does not enable forms in `internal/acp/elicitation_test.go`. |
| `AgentCapabilities.auth` | Excluded | ADR 0023 |
| `AgentAuthCapabilities.status` | Excluded | ADR 0023 |
| `ClientCapabilities.auth` | Excluded | ADR 0023 |
| `ClientAuthCapabilities.terminal` | Excluded | ADR 0023 |
| `ToolCallCapabilities.cancel` | Unsupported | Omitted from tool patches and permission subjects. |
| `TerminalCapabilities.cancel` | Unsupported | Omitted from terminal patches. |
| `SubagentSessionCapabilities.cancel` | Unsupported | No child-session associations. Ordinary `session/cancel` remains available. |

## Content

| Surface | Status | Evidence |
| --- | --- | --- |
| `text`, `resource_link`, embedded text resource | Covered | `internal/acp/content.go`, `e2e/lifecycle_test.go` |
| `image` PNG/JPEG (prompts, MCP results) | Covered | `e2e/prompt_images_test.go`, `e2e/mcp_images_test.go` |
| Other image formats | Deferred #151 | `internal/media/image_test.go` checks unsupported formats. |
| `audio` | Deferred #152–#155 | MCP audio results are omitted. See `internal/agent/mcp.go`. |
| Embedded blob resources | Partial, #156 | Valid prompt blobs survive echo and replay. The model gets an omission marker. MCP blobs are omitted. `e2e/prompt_content_test.go`, `internal/agent/mcp.go` |
| Assistant image/audio output | Deferred #155 | No assistant media producer. |
| Unknown fields and `_meta` on prompt blocks | Covered on echo and replay | `e2e/prompt_content_test.go`, `e2e/opaque_content_test.go`, `internal/agent/prompt_images_test.go` |
| Optional prompt fields and list recovery | Covered | `internal/acp/prompt_content_test.go`, `e2e/prompt_content_test.go`, [ADR 0047](../adr/0047-prompt-field-recovery.md) |
| Unknown fields and `_meta` on stored ACP updates | Covered for known row kinds | `internal/agent/transcript_metadata_test.go`, `e2e/transcript_compat_test.go`, [ADR 0048](../adr/0048-replay-metadata.md) |
| MCP result metadata | Covered for transformed content | Protocol metadata is omitted. Application JSON survives projection and restart. `internal/agent/mcp_test.go`, `e2e/mcp_images_test.go` |
| Rejection of unadvertised prompt block types | Covered | Audio, custom and future types fail with `-32602` before insertion. `internal/acp/prompt_content_test.go`, `e2e/prompt_content_test.go` |
| Tool content `content`, `diff`, `terminal` | Covered | `e2e/tools_test.go`, `e2e/edit_batch_test.go`, `e2e/terminal_test.go` |
| Tool content `session` | Replay only | No child session reference producer. Stored references survive in `e2e/transcript_compat_test.go`. |

## Forms, permissions, configuration

| Surface | Status | Evidence |
| --- | --- | --- |
| String, integer, number, boolean, single and multi-select fields, titled choices, defaults, bounds | Covered | `internal/forms/constraints_test.go`, `internal/forms/typed_test.go`, `e2e/form_constraints_test.go`, `e2e/typed_questions_test.go` |
| String `pattern` | Absent in beta.9 | `e2e/form_constraints_test.go` checks rejection by `ask_user`. Revisit the premise of [#159](https://github.com/anesthetised/acplause/issues/159). |
| Session scope with `toolCallId` | Covered | `e2e/elicitation_test.go` |
| Session scope without a tool and request scope | Deferred #139 | No producer outside `ask_user`. |
| URL mode and completion | Deferred #140 | No URL flow. |
| Permission subjects `tool_call`, `command` | Covered | `e2e/permission_test.go` |
| Permission kinds `allow_once`, `reject_once` | Covered | `e2e/permission_test.go` |
| Permission kinds `allow_always`, `reject_always` | Covered for the native shell | `internal/agent/remember_test.go`, `e2e/remembered_permission_test.go` |
| Select config options (model, effort, mode), groups | Covered | `e2e/catalog_test.go`, `e2e/selection_test.go` |
| Boolean config options | Covered | `e2e/speed_test.go` |
| `command` slash command advertisement | Covered | `e2e/commands_test.go` checks `/compact` on new and resume |
| `text` command input | Deferred #145 | `e2e/commands_test.go` covers the argument-free command. |

## Mode changes during foreground work

[Beta.9](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-config-options.mdx#setting-a-config-option)
allows a change to take effect on future work. A mode change updates the
selection immediately. The current turn keeps its original tool policy
and queued prompts use the selection at insertion.
[Stdio tests](../../e2e/mode_test.go) cover pending permissions, questions,
live resume and MCP tools. [Agent tests](../../internal/agent/mode_test.go)
cover instruction refresh, cancellation and ordering with setup.
[ADR 0044](../adr/0044-turn-execution-mode.md)

## Beta.4 audit

For [#217](https://github.com/anesthetised/acplause/issues/217), the comparison
used the schema and protocol text from the alpha.9 and beta.4 pinned commits.
The stricter outgoing validation passes with the `command` discriminator on
both setup responses. The schema also tightens form scope and schema roots,
grouped select options, and diff changes. The existing tool-scoped forms,
select groups and diffs satisfy those shapes in e2e. Widened fields such as
signed terminal exit codes and compaction status patches still accept the
values acplause emits. System prompts, individual tool and terminal
cancellation, subagents and background work have no advertised producer or
capability here. [Upstream schema changelog][beta-changelog]

Both setup methods reject an unsupported non-null `systemPrompt` with `-32602`
before starting session setup or MCP connections. Tests cover cold and active
resumes, replay ordering, and omitted or null prompts.
[Stdio coverage](../../e2e/system_prompt_test.go) · [System prompt][beta-system-prompt]

Session setup advertises an effective model from the available catalog. New
sessions prefer the remembered choice and cold resumes prefer their saved
model. Both use `ACPLAUSE_DEFAULT_MODEL` when the saved choice is unavailable.
Since beta.8 an explicit initial model can also satisfy setup when neither
choice is usable. Discovery still requires a usable starting model.
[Initial settings](../../e2e/session_options_test.go) · [ADR 0043](../adr/0043-initial-session-options.md) ·
[ADR 0039](../adr/0039-model-default-policy.md) · [Stdio tests](../../e2e/selection_test.go) · [Alpha.9 defaults][alpha-defaults] · [Beta.4 defaults][beta-defaults]

Prompt retries share one insertion and retain the original message ID across
compaction and restart. Coverage includes validation, pending setup, cancellation
during commit, and retry after a lost response. [ADR 0033](../adr/0033-prompt-idempotency-keys.md) · [Retrying prompts][beta-retry]

Cursor resumes mark completed history before current-state synchronization and
live updates. The replay tests cover empty history, streaming through MCP
setup, client request ordering, and truncated delivery. Cold sessions accept
prompts after their successful resume response. An earlier prompt receives
`-32002` with the requested `data.sessionId`, including after the marker.
[Replay completion][beta-replay] · [Unknown sessions][beta-errors]

Foreground cancellation, deadline expiry and session close cancel pending
permission requests by ID. The stdio tests cover late replies, session
isolation and close ordering. The transport tests saturate both queues and
exercise response races and shutdown. [ADR 0034](../adr/0034-permission-request-cancellation.md) · [Cancellation][beta-cancel]

Initialization rejects other requests with `-32600` before dispatch and
allows repeats until a valid non-initialize request arrives. The agent reads
the version first and ignores unreadable fields during downgrade. Stdio tests
cover the repeat window, including unknown requests and invalid parameters.
[Stdio tests](../../e2e/protocol_test.go) · [Initialization guard][beta-init] · [Version negotiation][beta-version]

JSON-RPC dispatch rejects invalid request IDs and request or notification
forms before invoking a handler. It echoes valid IDs in their original spelling
and uses `id: null` when an error cannot identify a request. Invalid responses
leave pending calls available for valid replies. Explicit `params: null` remains
equivalent to omitted parameters for existing clients.
[Transport tests](../../internal/jsonrpc/envelope_test.go) · [Stdio tests](../../e2e/envelope_test.go) · [Communication model][beta-envelope] · [Beta.4 schema][beta-schema]

The beta.4 implementation rejected negative link sizes along with malformed
required fields. [ADR 0047](../adr/0047-prompt-field-recovery.md) introduced
optional-field recovery for beta.9. Accepted content keeps
its opaque fields in echo and replay. Stored opaque block types remain replayable.
Empty prompt arrays remain accepted as permitted by beta.4.
[Stdio coverage](../../e2e/prompt_content_test.go) · [Prompt contents][beta-prompt]

MCP setup rejects unsupported transports and duplicate names before connecting
peers. The streamable HTTP transport applies its own headers in preference to
configured values. Tests cover both setup methods and credential handling.
[ADR 0036](../adr/0036-validate-mcp-transport-at-setup.md) · [Stdio coverage](../../e2e/mcp_setup_validation_test.go) · [MCP servers][beta-mcp]

### Other follow-ups

- **Mixed-content command dispatch.** Alpha.9 already allowed commands to
  accompany other content. Beta.4
  specifies how to recognize a command in the first text block.
  Acplause recognizes `/compact` at the start of the first text block.
  New invocations with arguments or additional blocks receive `-32602` before
  insertion. Accepted commands retain the original content and message ID
  in replay.
  [ADR 0037](../adr/0037-compact-prompt-admission.md) · [Stdio tests](../../e2e/commands_test.go) · [Alpha.9 commands][alpha-commands] · [Beta.4 commands][beta-commands]
- **MCP partial setup.** The spec recommends continuing with the peers that
  did connect and notifying the user about failures. Both setup paths now
  publish the successful subset. A session can use built-in tools when all peers
  fail. One sanitized warning follows the setup response on the live stream.
  [ADR 0038](../adr/0038-partial-mcp-setup.md) · [Stdio tests](../../e2e/mcp_partial_setup_test.go) · [MCP servers][beta-mcp]
- **Configuration.** The spec recommends broadcasting the complete config when
  it changes, including client-initiated changes. [Set config](../../internal/agent/agent.go)
  now sends the complete list in a notification before the matching response
  when a setter changes the advertised configuration. Agent-initiated catalog
  refresh remains a [#144](https://github.com/anesthetised/acplause/issues/144) follow-up.
  [ADR 0040](../adr/0040-client-configuration-updates.md) · [Stdio tests](../../e2e/config_updates_test.go) · [Config changes][beta-config]
- **Session info.** Resume should send a current `session_info_update` even
  without replay, and active sessions should get updates when metadata
  changes. Both resume paths now report metadata immediately before current
  state, after the replay marker when requested. Live activity sends timestamp
  patches using the same values as `session/list` after a save.
  [Stdio tests](../../e2e/sessions_test.go) · [State synchronization][beta-sync] · [Session listing][beta-list]
- **Cancelled plans.** Agents should send `plan_removed` when a plan is
  cancelled or abandoned. acplause saves the removal of the current unfinished
  plan on explicit `session/cancel` before publishing it. Replay preserves the
  removal, including after an abrupt exit. A failed save preserves the plan.
  [ADR 0041](../adr/0041-remove-explicitly-cancelled-plans.md) · [Removing plans][beta-plan]


## Remaining blockers

Keep #157 open for the deferred features above.
The inventory records observed slices even where a broader issue remains
open, including boolean speed selection (#143) and client-triggered config
updates (#144). The media design in #150 precedes the remaining media
features. Unsupported surfaces above have no implied implementation decision.

[beta-schema]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/schema/v2/schema.json
[beta-changelog]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/schema/v2/CHANGELOG.md
[beta-prompt]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/prompt-lifecycle.mdx#1-user-message
[beta-retry]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/prompt-lifecycle.mdx#retrying-a-prompt
[beta-replay]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-setup.mdx#replay-complete
[beta-batches]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/transports.mdx#no-batches
[beta-cancel]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/cancellation.mdx
[beta-errors]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/error.mdx#unknown-sessions
[beta-envelope]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/overview.mdx#communication-model
[beta-init]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/initialization.mdx#before-initialization-completes
[beta-version]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/initialization.mdx#version-negotiation
[alpha-commands]: https://github.com/agentclientprotocol/agent-client-protocol/blob/3be9cfc8ea2dfe5a28973b461fd956b4045f24d3/docs/protocol/v2/slash-commands.mdx#running-commands
[beta-commands]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/slash-commands.mdx#running-commands
[beta-system-prompt]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-setup.mdx#system-prompt
[beta-mcp]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-setup.mdx#mcp-servers
[beta-config]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-config-options.mdx#from-the-agent
[alpha-defaults]: https://github.com/agentclientprotocol/agent-client-protocol/blob/3be9cfc8ea2dfe5a28973b461fd956b4045f24d3/docs/protocol/v2/session-config-options.mdx#default-values-and-graceful-degradation
[beta-defaults]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-config-options.mdx#default-values-and-graceful-degradation
[beta-sync]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-setup.mdx#current-state-synchronization
[beta-list]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/session-list.mdx#updating-session-metadata
[beta-plan]: https://github.com/agentclientprotocol/agent-client-protocol/blob/840484ff59b3deb1314d1a74e351cd16ef052b30/docs/protocol/v2/agent-plan.mdx#removing-plans
