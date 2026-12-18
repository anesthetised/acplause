# ADR 0043: Accept an explicit initial model during session setup

- Status: accepted
- Date: 2026-12-18
- Issue: [#249](https://github.com/anesthetised/acplause/issues/249)
- Extends [ADR 0039](0039-model-default-policy.md) and [ADR 0005](0005-remember-model-selection.md)
- Protocol: [ACP v2 beta.8 initial options][options] and [usable defaults][defaults]

## Context

A client can know a model ID from a previous session and send it on
`session/new` or `session/resume`. Requiring a usable saved or launcher
model before considering that request would prevent a client from replacing
a model that disappeared from the provider's catalog. Picking an arbitrary
catalog entry could send a prompt to an unauthorized model.

## Decision

1. Resolve the starting configuration as in ADR 0039. A missing model can
   remain unresolved while processing initial options. Apply entries once
   in order. An effort or speed setting before the first usable model has
   no effect. An explicit model must be in the tool-capable catalog.
2. Require a usable model before creating the session, starting MCP peers
   or replaying history. Otherwise return `-32603` with launcher guidance.
   A cold resume never substitutes the global preference for the session's
   own saved choice.
3. Advertise `session.options`. Discovery reports a usable starting
   configuration and the available commands without applying changes.
   With no usable starting model, discovery returns the same error. Clients
   that already know the model ID can send it directly during setup.
4. Remember the resulting model and effort after successful setup if the
   client explicitly supplied an accepted model or effort, including a
   same-value choice. Use the same request ordering as individual setters.
   Discovery, implicit defaults, ignored entries and failed setup alone
   leave the preference unchanged.
5. Apply resume entries to a private configuration before replay. Publish
   live changes with the existing resume commit so failed setup cannot
   expose staged choices. Setup returns the complete configuration without
   a redundant `config_option_update` on the requesting connection.

## Consequences

A fresh client that needs discovery still requires a launcher default.
Clients that resend a model automatically can update the preference for
other workspaces sharing the data directory. Mode stays session-specific.
Fast mode stays local to the live model and must be requested again after
a cold resume.

[options]: https://github.com/agentclientprotocol/agent-client-protocol/blob/0514d64fa228df0b9def0446829d49046fc2e0f4/docs/protocol/v2/session-config-options.mdx#options-before-a-session-exists
[defaults]: https://github.com/agentclientprotocol/agent-client-protocol/blob/0514d64fa228df0b9def0446829d49046fc2e0f4/docs/protocol/v2/session-config-options.mdx#default-values-and-graceful-degradation
