# ADR 0044: Keep one execution mode for each turn

- Status: accepted
- Date: 2026-12-27
- Issue: [#255](https://github.com/anesthetised/acplause/issues/255)
- Supersedes the idle-only rule in decisions 3 and 7 of [ADR 0013](0013-plan-build-mode.md) and the mode guards in decision 4 of [ADR 0040](0040-client-configuration-updates.md)
- Protocol: [ACP v2 beta.9 configuration changes][changes] and [initial values][initial]

## Context

ACP allows a client to change settings during foreground work. An agent
can apply the new value to future work. Rejecting a valid mode change
because a turn is running or waiting for permission conflicts with this rule.
Switching policy between model calls could give a Plan turn write access
or change the conditions of an outstanding Build permission request.

## Decision

1. Accept valid Plan and Build selections during a turn. Publish and save
   the selection using the existing session configuration paths. A setter
   waits for earlier operations in arrival order. Cold activation and
   generation checks still apply. A live resume commits its initial mode
   together with its other settings under [ADR 0043](0043-initial-session-options.md).
2. Capture the selected mode when the worker inserts the user message.
   Every model round in that turn uses it for the system prompt, tool list
   and execution checks. Permission requests still require explicit approval.
   Project instructions and MCP bindings retain their existing refresh rules.
3. Each queued prompt takes the latest committed selection at its own
   insertion. Only the session selection persists. Ending or cancelling
   a turn leaves that selection intact.

## Consequences

The mode shown to the client can differ from the mode of the running turn.
Switching to Plan leaves the current Build turn able to request and use
tools. To stop it, the client can cancel the turn. Switching to Build
leaves a running Plan turn restricted until it ends.

[changes]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-config-options.mdx#setting-a-config-option
[initial]: https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/session-config-options.mdx#initial-values
