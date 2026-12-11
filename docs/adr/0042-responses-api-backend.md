# ADR 0042: Optional Responses API backend

- Status: accepted
- Date: 2026-12-09
- Issue: [#244](https://github.com/anesthetised/acplause/issues/244)
- Amends: [ADR 0001](0001-scope.md) decision 2
- Sources: OpenAI [Responses create](https://developers.openai.com/api/reference/resources/responses/methods/create),
  [function calling](https://developers.openai.com/api/docs/guides/function-calling)
  and [reasoning](https://developers.openai.com/api/docs/guides/reasoning) guides

## Context

Recent OpenAI reasoning models reject function tools combined with a reasoning
effort on `/chat/completions`. The error message advises
`/v1/responses`. On an aggregator backend the rejection is intermittent even
when acplause sends no reasoning field. The likely cause is routing across
upstream channels, some of which apply an effort. The suggested
`reasoning_effort: "none"` is rejected by the affected model, so Chat
Completions has no reliable configuration for tool use. Probes on 2026-12-09
are recorded in #244.

The same backend served `/v1/responses` reliably in those probes. A stateless
tool loop worked end to end: encrypted reasoning items and function calls came
back in `output`. Sending them back with `function_call_output` was accepted.
Images inside a `function_call_output` reached the model, and
`max_output_tokens` produced `response.incomplete`. A rejected request was an
HTTP 400 JSON error envelope like those from Chat Completions.

OpenAI requires reasoning items returned with tool calls to be passed back
with the tool outputs. Chat Completions cannot carry them. Responses can,
without server-side state, through `encrypted_content`.

Live T3 tests reproduced HTTP 400 with the structured code
`invalid_encrypted_content` when the provider received an unchanged item it had
previously issued. An otherwise identical request completed after removing
the encrypted item. See the [runtime record](../testing/t3-first-class-smoke.md).

## Decision

1. **Process-wide selection.** `ACPLAUSE_API` takes `chat` (default) or
   `responses`; anything else is a configuration error at startup. It applies
   to every model and request of the process, including compaction. There is
   no ACP config option, per-model routing or automatic fallback. Running both
   APIs side by side means two provider instances in the client.
2. **One client seam.** `llm.Client.Chat` keeps its signature and builds
   either a Chat Completions body or a Responses body. It returns the same
   `Completion`. Retries, the idle timeout, error kinds and `Models` are
   shared, so `internal/agent` does not change.
3. **Stateless only.** Requests send `store: false` and
   `include: ["reasoning.encrypted_content"]`. They never use
   `previous_response_id` or `conversation`. The full history is sent every
   round, as today, so resume and compaction keep working without
   provider state.
4. **Request mapping.**
   - System messages become `instructions`.
   - User and assistant text become `message` items.
   - Assistant `ToolCalls` become `function_call` items with the stored
     `call_id`, name and argument string.
   - Tool results become `function_call_output` items. A result that carries
     images ([ADR 0009](0009-image-tool-results.md)) becomes an array of
     `input_text` and `input_image` parts. Prompt images
     ([ADR 0010](0010-image-prompts.md)) become `input_image` parts. In both
     cases this happens only when the catalog reports vision, as on the Chat
     Completions path.
   - Tools are sent in the flat `{type: "function", name, description,
     parameters, strict: false}` shape to preserve optional parameters.
   - `MaxTokens` becomes `max_output_tokens`, and effort becomes
     `reasoning.effort`. A reasoning request also sets
     `reasoning.summary: "auto"`.
   - `SpeedPriority` becomes `service_tier: "priority"`. The OpenRouter
     `:nitro` suffix stays on Chat Completions. On Responses, OpenRouter and
     CometAPI offer Fast only for catalog entries that advertise `service_tier`.
5. **Reasoning items are stored verbatim** in the assistant message's
   existing `ReasoningDetails`, in output order. Local order metadata in the
   same field lets replay interleave reasoning items, text and function calls
   in the original order while keeping the reasoning items unchanged. Reasoning details
   whose `type` the selected API does not produce are dropped when sending,
   so switching `ACPLAUSE_API` on stored sessions degrades to lost reasoning
   continuity, not a rejected request. No database migration is needed.
6. **Rejected encrypted reasoning.** If a Responses request carrying encrypted
   reasoning receives HTTP 400 with code `invalid_encrypted_content`, make one
   more request to `/responses` with encrypted reasoning items omitted from
   its input. Keep the rest of the request and the stored history intact.
   This recovery applies before streaming and uses the structured error code.
   If the recovery request fails, surface its error.
7. **Streaming.**
   - `response.output_text.delta` becomes `DeltaText`.
   - `response.reasoning_summary_text.delta` and
     `response.reasoning_text.delta` become `DeltaReasoning`.
   - Function call arguments are assembled per output item, and completed
     items are taken from `response.output_item.done`.
   - `response.completed` with a function call finishes as `tool_calls`,
     otherwise as `stop`.
   - `response.incomplete` maps `max_output_tokens` to `length` and
     `content_filter` to `content_filter`.
   - `response.failed` and `error` events become `*Error` through the
     existing status and code classification.
   - A stream that ends without a terminal event is a protocol error.
     Unknown event types are ignored.
8. **Usage.** `input_tokens`, `output_tokens` and `total_tokens` map to the
   existing token fields. Cost stays unreported, because Responses has none.
   The token budget works. An enabled USD budget stops the turn when the
   first response has no USD accounting, as specified by
   [ADR 0020](0020-turn-budgets.md).

## Consequences

- Reasoning models that need Responses can call tools and carry their reasoning
  across tool rounds. A rejected encrypted item costs one extra request when
  recovery applies, and the recovery request loses that encrypted context.
- Two request and stream mappings must be maintained and tested. The mock LLM
  in e2e serves both, selected by the agent's `ACPLAUSE_API`.
- Backends without `/responses`, including most non-OpenAI providers, keep
  the default `chat`. Choosing `responses` for them fails on the first
  request with the provider's error.
- Catalog metadata is unchanged. The model catalog still comes from `/models`.
  Backends that publish no `supported_parameters` or input modalities still
  hide the effort option and replace images with markers, on either API.
  That gap is separate from this decision.
- The ACP wire is unchanged.

## Alternatives considered

- **Retry the Chat Completions compatibility error.** Rejected: its text
  identifies no request element to remove, and resending the same request
  can hit the same incompatible route.
- **Add `none` effort.** Rejected: the affected model does not accept it, and
  it would disable reasoning.
- **Per-model or automatic API selection.** Deferred: catalogs do not report
  which API a model needs. Switching APIs within a session also loses
  reasoning continuity.
- **Server-side state (`previous_response_id`).** Rejected: it ties history
  to provider retention. It would also break cold resume, compaction and data
  directory ownership.
