# ADR 0050: Bound provider response sizes

- Status: accepted
- Date: 2026-12-28
- Issue: [#275](https://github.com/anesthetised/acplause/issues/275)
- Applies to both backends in [ADR 0042](0042-responses-api-backend.md).
- Complements the turn budgets in [ADR 0020](0020-turn-budgets.md).

## Context

A provider can keep a request alive with a continuous stream of bytes. The
idle timeout cannot limit an unterminated SSE line, a multiline event or a
sequence of tool argument fragments. A token budget depends on reported
usage and may only be available after the response has arrived.

## Decisions

1. Apply fixed byte limits per HTTP response after transport decoding.
   Each limit is inclusive. One MiB is 1,048,576 bytes.

   | Input | Limit | What counts |
   | --- | ---: | --- |
   | Model catalog | 16 MiB | The full successful `/models` body, including trailing whitespace |
   | SSE line | 16 MiB | The field and value, excluding the line ending |
   | SSE event | 16 MiB | All lines including comments, fields and intervening line endings, excluding the final line ending and blank delimiter |
   | Response stream | 64 MiB | All bytes consumed through the terminal event, including keepalives and delimiters |
   | Arguments of one tool call | 8 MiB | UTF-8 bytes of the decoded argument string, including whitespace |

2. Check argument fragments cumulatively per call. Check each complete
   Responses snapshot independently, including terminal output. A provider
   may send the same string several times. Each copy counts toward the
   stream limit but only once per snapshot toward the argument limit.
3. On overflow, close the response and return a non-retryable protocol error
   naming the limit. Discard the whole completion, including any earlier
   calls in that round. Never execute truncated arguments. Text and reasoning
   already sent to the client can remain visible.
4. Keep cancellation, idle timeouts and turn budgets unchanged. Stop at
   the existing protocol terminator without waiting for the provider to
   close the connection.

## Consequences

These limits allow large tool inputs while bounding how much data the client
accepts even when a provider omits usage. A larger valid result will fail
and may require a smaller request. Decoding and assembling the response
can require more memory than its wire size. Error envelopes retain their
existing smaller read limit.
