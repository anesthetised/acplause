# Configuration

[Documentation](README.md) · [Project overview](../README.md)

| Variable                | Default                         | Description                           |
| ----------------------- | ------------------------------- | ------------------------------------- |
| `ACPLAUSE_API_KEY`      |                                 | API key; unset sends no `Authorization` |
| `ACPLAUSE_BASE_URL`     | `https://openrouter.ai/api/v1`  | absolute HTTP(S) API root             |
| `ACPLAUSE_API`          | `chat`                         | model endpoint, `chat` or `responses` |
| `ACPLAUSE_DEFAULT_MODEL` | unset                          | fallback model ID from the provider's tool-capable catalog |
| `ACPLAUSE_READ_CONCURRENCY` | `1`                         | concurrent built-in reads, integer `1..8` |
| `ACPLAUSE_MAX_ROUNDS`   | `200`                           | model requests per turn; `0` disables |
| `ACPLAUSE_BASH_TIMEOUT` | `30m`                           | shell tool timeout (bash/PowerShell); `0` disables |
| `ACPLAUSE_MCP_TIMEOUT`  | `1h`                            | MCP call timeout; `0` disables        |
| `ACPLAUSE_TURN_TIMEOUT` | `0`                             | accepted turn timeout; `0` disables   |
| `ACPLAUSE_IDLE_TIMEOUT` | `2m` headers, `5m` stream       | overrides both waits for provider data, `0` disables both |
| `ACPLAUSE_MAX_TURN_TOKENS` | `0`                          | reported input+output tokens per turn; `0` disables |
| `ACPLAUSE_MAX_TURN_COST_USD` | `0`                        | reported USD per turn; `0` disables |
| `ACPLAUSE_DATA_DIR`    | `~/.acplause`                    | session database directory            |
| `ACPLAUSE_LOG_LEVEL`    | `info`                          | logs go to stderr                     |

Point your ACP v2 client at the `acplause` binary with these variables set.
Use [setup diagnostics](troubleshooting.md) to check the configuration.
See [parallel reads](tools.md#parallel-reads) for the read concurrency policy
and [model selection](usage.md#model-and-reasoning-selection) for session settings.

## Model API

Set `ACPLAUSE_BASE_URL` to an API root such as `http://localhost:1234/v1`
or `https://example.com/gateway/api/v1`. acplause appends each endpoint
path to this root. Both the server and `doctor` require a host and reject
userinfo, query strings and fragments. The server checks the URL before
opening the session store and reports errors without printing the value.

The launcher sets `ACPLAUSE_API` for every model request, including summarization.
An unset or empty value selects `chat` (`/chat/completions`). Use `responses`
(`/responses`) for compatible providers whose models require it for tool use.
Both settings load the model catalog from `/models` at `ACPLAUSE_BASE_URL`.
Restart after changing the setting. To run both APIs at once, configure two
provider instances in your ACP client.

Responses requests use local session history with `store: false`. Encrypted
reasoning returned by the provider can be replayed after restarting acplause.
If Responses rejects that reasoning with HTTP 400 `invalid_encrypted_content`,
acplause retries the request once without encrypted reasoning in its input.
Switching APIs carries forward messages and tool results. Structured reasoning
is specific to the API that produced it. See
[ADR 0042](adr/0042-responses-api-backend.md).

## Default model

Set `ACPLAUSE_DEFAULT_MODEL` to the exact ID of a model that supports tools in
the `/models` response from `ACPLAUSE_BASE_URL`. Restart the agent after changing
its launch environment. A new session uses the launcher default when your
last explicit model choice is missing or unavailable. A session restored from
disk uses it when its saved model is missing or unavailable. Both cases use
the provider's default reasoning effort for the fallback. A session already
open in the same process keeps its selection when reattached.

On a fresh data directory, `session/options` needs a valid launcher default
to show the available models. A client that knows a tool-capable model ID
can supply it directly in [initial settings](usage.md#model-and-reasoning-selection)
on creation or resume, even without a launcher default.
Once a client saves an explicit model choice, that choice takes precedence on
future new sessions while it stays available. An empty environment value leaves
the launcher default unset.

## Credentials and authentication scope

The ACP client, launcher or operator supplies `ACPLAUSE_API_KEY` in the
agent process's environment. acplause reads it at startup and uses it for
provider requests. Leave it unset for a compatible endpoint that accepts
unauthenticated requests. After changing the key, restart the agent with the
updated environment; resuming a saved session does not restore credentials.

Provider sign-in and credential management are deliberately outside acplause's
scope. It has no login/logout commands, browser or device-code flows, OAuth
token refresh, credential store or OS keychain integration, and implements no
ACP authentication methods. Obtain, store and rotate credentials outside the
agent, using the provider and your chosen client or launch environment.

This keeps the agent independent of provider-specific account flows and lets
each client choose how to manage secrets. It also avoids a second credential
store alongside session storage. Using the supplied key is supported;
implementing its acquisition and lifecycle is excluded by design. See
[ADR 0023](adr/0023-external-credential-management.md) for the rationale and
trade-offs.

The key is sent only to `ACPLAUSE_BASE_URL`, as `Authorization: Bearer`.
Redirects are not followed: a provider that redirects fails until the final API
root is configured. Commands the shell tool runs inherit the environment without
`ACPLAUSE_API_KEY`. This prevents accidental exposure, not a deliberate read:
commands run as the same user. See [ADR 0022](adr/0022-provider-key-exposure.md).

MCP credentials are supplied separately through the client's server
configuration; see [MCP credentials](mcp.md#credentials). Provider credentials
do not grant permission to edit files or run tools: those actions retain the
[client permission flow](tools.md#permissions).

## Request and tool limits

The defaults allow sustained tool work, long builds and tests, and delegated
MCP tasks. An unset or empty variable selects its default; explicit `0`
disables only that limit. Negative values are rejected. Cancellation still
stops a turn and its active tools when limits are disabled. MCP setup,
discovery and cleanup keep their separate deadlines. Summary requests also
count toward `ACPLAUSE_MAX_ROUNDS` when it is enabled. See
[ADR 0008](adr/0008-long-task-limits.md).

## Turn timeout

`ACPLAUSE_TURN_TIMEOUT` accepts a nonnegative Go duration such as `15m`.
It starts after prompt insertion, excluding queue, setup and insertion waiting,
and resets for the next accepted prompt. It covers model requests, built-in/MCP
tools, permission/form waiting and automatic/manual compaction. Expiry cancels
active work and ends once with `idle(cancelled)`, preceded by a live warning
notice explaining the turn deadline. User/session cancellation takes priority
and does not produce that timeout notice. Notices are not conversation replay.

## Provider response sizes

Chat Completions and Responses share fixed limits. The model catalog, an
individual SSE line and a complete SSE event each allow 16 MiB. A response
stream allows 64 MiB including keepalives. Each tool call allows 8 MiB of
decoded arguments across all its fragments.

An overrun ends the request with a protocol error that names the limit.
The agent discards the entire tool round and does not retry the request.
Text already streamed to the editor can remain visible. For large changes,
ask the model to split the work across calls. See
[ADR 0050](adr/0050-provider-response-limits.md) for byte accounting.

## Provider stalls and rate limits

By default, each request has `2m` to receive HTTP response headers. For Chat
Completions and Responses, acplause then allows `5m` for the first stream
bytes and another `5m` each time it waits for more. A model can pause while
reasoning. Any bytes, including SSE keepalive comments such as
`: OPENROUTER PROCESSING`, count as activity. Time spent processing a chunk
or sending updates to the editor does not count toward the next wait.

Set `ACPLAUSE_IDLE_TIMEOUT` to a nonnegative Go duration to override **both**
limits. For example, `2m` explicitly limits stream pauses to two minutes.
Use `0` to disable both limits. Cancellation and the optional turn deadline
still apply.

If the provider stays silent, the timeout error names the wait and its limit.
acplause retries a timeout while waiting for headers. Once the stream starts,
acplause never replays it and a timeout ends the turn once with `idle(error)`.

Transient failures (HTTP 408, 429, 5xx and connection errors) are retried up to
three times with a 500 ms doubling backoff. When the response carries a
`Retry-After` header, in seconds or as an HTTP date, acplause waits that long
instead, capped at 30 seconds. Cancelling the turn ends the wait.

## Token and cost budgets

`ACPLAUSE_MAX_TURN_TOKENS` accepts a nonnegative base-10 `uint64` count;
`ACPLAUSE_MAX_TURN_COST_USD` accepts a finite nonnegative number as parsed by
Go's `strconv.ParseFloat`. Unset, empty and `0` disable each limit independently.
Invalid, negative, overflowing and nonfinite settings, and a nonzero value too
small to represent (it would otherwise disable the limit), fail startup without
echoing their input.

These counters reset after prompt insertion and include ordinary and
automatic/manual summary responses. Tokens count reported input+output once,
including their reasoning/cached subsets rather than adding those again.
Explicit zero tokens or free cost are valid. An enabled metric requires its
accounting fields; missing, null, invalid or overflowing accounting stops work
with an explicit error. Disabled metrics do not require those fields.

At or above either cap, the turn ends with `idle(error)`, even for a final answer
that needs no more work. Assistant output is retained; returned tool calls get
failed results without approvals or execution. No further request starts.
Responses supplies token counts. With `ACPLAUSE_API=responses`, leave
`ACPLAUSE_MAX_TURN_COST_USD` unset or zero. A configured USD cap stops the turn
after the first response because USD accounting is unavailable.

Cancelled contexts still end with `idle(cancelled)`. Summary usage counts even
if validation fails or the summary cannot be installed; unfinished compaction
never replaces history. Cumulative session cost reporting remains separate.

A request can overshoot token/USD caps by one response. These limits use
reported usage, with provider and floating-point precision limits; they are not
prepaid or hard billing ceilings, and failed requests can incur unreported
charges. There is no pricing lookup, estimate-based token charge, model switch
or persistent allowance. See [ADR 0020](adr/0020-turn-budgets.md).
