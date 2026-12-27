# ADR 0047: Recover optional prompt fields before insertion

- Status: accepted
- Date: 2026-12-27
- Issue: [#265](https://github.com/anesthetised/acplause/issues/265)
- Amends decision 4 of [ADR 0010](0010-image-prompts.md).
- Protocol: [beta.9 schema](../../testdata/schema/v2/schema.json), [prompt acceptance](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/prompt-lifecycle.mdx#2-prompt-accepted) and [validation](https://github.com/agentclientprotocol/agent-client-protocol/blob/5ae7a2a51d74f0856c2d4264db21bd23ef3c93fd/docs/protocol/v2/extensibility.mdx#validation).

## Context

The schema marks some optional content fields for fallback and three
incoming lists for item recovery. Rejecting a whole prompt over one bad
icon discards usable content. Echoing the invalid icon would give the
client a message that fails the outgoing schema.

## Decision

1. Apply these hints while decoding new `session/prompt` blocks. Omit
   malformed optional fields marked `x-deserialize-default-on-error`.
   Preserve explicit nulls where allowed. A valid `_meta` object stays
   opaque, including nested nulls and large numbers.
2. Skip invalid items only in `annotations.audience`, link `icons` and
   icon `sizes`. Preserve the order of survivors and retain an empty list
   when all items fail. A missing or invalid required `src` drops its
   icon. A bad optional field on an otherwise valid icon drops only that
   field.
3. Keep the whole prompt atomic. Missing or malformed required fields,
   invalid image data and unsupported block types still fail before
   insertion. Only interpret fields of the selected variant.
4. Keep valid blocks in their original representation. When recovery is
   needed, retain all other fields as raw JSON values. Use the resulting
   block for insertion, echo and replay. Derive model input from its
   typed fields. Historical blocks bypass recovery.

## Consequences

The client sees the content that entered the transcript. A repaired
object can have a different member order. Recovery does not fetch icons,
enable new content types or change idempotency, image limits or storage.
