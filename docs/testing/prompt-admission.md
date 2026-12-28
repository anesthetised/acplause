# Prompt admission

Follow one `session/prompt` from receipt to its reply. A **generation** is
the local `Session` instance for a session ID. A later resume can replace
that instance. A **group** contains pending attempts with the same session
ID and idempotency key. Each attempt keeps its own JSON-RPC reply.

The tables describe current behavior. Read each stage in order. A rejection
before insertion produces no user message or turn. An inserted prompt gets
a `messageId` even if cancellation arrives before the reply.

## 1. Receipt and ordering

[`Agent.prompt`](../../internal/agent/agent.go) observes the generation and
the preceding operation on the read loop. [`pendingPrompts.join`](../../internal/agent/prompt_retries.go)
registers each keyed attempt before any wait. [Session operations](../../internal/agent/lifecycle.go)
wait off the reader. A replay marker alone cannot activate a cold session.

| At receipt | Next step | Regression test |
| --- | --- | --- |
| Invalid key or invalid required content | Reject with `-32602` before looking up a retry. Recover only the optional fields and list items allowed by [ADR 0047](../adr/0047-prompt-field-recovery.md). | [TestPromptKeyValidation](../../internal/acp/acp_test.go), [TestPromptContentAdmissionAndReplay](../../e2e/prompt_content_test.go) |
| Absent or detached generation, terminal operation, or cold response still queued | Return `-32002` with the session ID. A known ownership loss with no pending operation returns `-32603`. | [TestColdActivationAtResumeResponseWrite][resume], [TestLostGenerationRejectsPromptDuringAcquire][resume] |
| Active or writing generation with an existing pending key | Join the group. The first attempt supplies the prompt and queue position. | [TestKeyedAttemptsWhileQueued][keys], [TestKeyedPromptCancellationDuringSetup][queue] |
| Cold response being written | Stage work in order against this generation. A complete write releases it. A short or failed write, close or lease loss prevents execution. A late successful write cannot restore lost ownership. | [TestAdmissionsDuringColdResponseWrite][resume] |
| Active session with earlier operations | Wait for predecessors and recheck the generation. Only a resume still pending at receipt can pass its failure to the prompt, even across a setter or another prompt. | [TestPromptWaitsForPendingResume][queue], [TestPromptBehindSetterInheritsPendingResumeError][config], [TestPromptAfterFailedResumeAndSuccessfulSetter][config] |
| Active session with no predecessor | Submit directly to the session. | [TestQueuedPromptsRunInOrder][lifecycle] |

## 2. Submission and withdrawal

[`Session.submit`][session] checks closure and ownership loss first. A
recorded key takes precedence over a pending setup error. In particular,
a retry can recover a previous ID when a new prompt would fail.

| Condition | Result | Regression test |
| --- | --- | --- |
| Recorded key | Return the original ID without a new turn. With a store, verify ownership off the reader. A retry arriving after the group detaches needs another check. Close waits for admitted checks. | [TestRecordedRetryArrivingAfterOwnershipRead][keys], [TestRecordedRetryCheckAndClose][keys], [TestRecordedRetryDetectsOwnershipLoss][keys] |
| New key or unkeyed prompt | Reject a setup error first, then cancellation, invalid `/compact` usage or a missing model. Otherwise append one FIFO entry. | [TestRetainedRetryAfterFailedSetup][keys], [TestCompactCommandPreservesQueueAndRetryPrecedence](../../e2e/commands_test.go), [TestCompactCommandRequiresSelectedModel](../../internal/agent/commands_test.go) |
| Request cancelled while queued | Withdraw the entry. Cancellation of any member withdraws the group. A later attempt can reuse the released key. | [TestCancelRequestWithdrawsQueuedPrompt][queue], [TestKeyedAttemptsWhileQueued][keys] |
| `session/cancel` | Signal waiting operations and the active turn. Remove queued entries and detach their keys before sending rejection replies, even under stdout backpressure. | [TestCancelDispatchesNextSessionWithFullOutput](../../internal/agent/cancel_backpressure_test.go) |
| Close or delete | Detach old groups. Retries must pass through admission for the next generation. | [TestKeyedRetryAcrossCloseAndResume][keys] |

## 3. Insertion and settlement

The worker claims one queue entry. [`Session.insert`][session] validates
images and calls [`claimTurn`](../../internal/agent/persist.go). Only the
worker can settle an in-flight insertion because cancellation can race the
return from a successful SQLite commit.

| Event | Observable outcome | Regression test |
| --- | --- | --- |
| Invalid image or incompatible model at insertion | Reject before insertion. A queued image uses the model selected when the worker checks it. | [TestImagePromptQueuedModelChange][images], [TestImagePromptRejectsBeforeInsertion][images] |
| Save reports lost ownership or a key conflict | Reject the insertion and retire the stale generation. Ownership loss takes precedence over cancellation. | [TestQueuedPromptReportsLossNotCancellation][persist], [TestKeyConflictRejectsInsertion][keys] |
| Cancellation wins before commit | Every pending attempt gets `-32800`. No echo or running state is emitted. A fresh attempt can use the key. | [TestKeyedSaveChecksWaitersAtTransactionStart][keys], [TestKeyedRetryCancellationAtCommit][keys] |
| Ordinary save failure without cancellation | Warn and accept in memory. Keep the message and key together for the next save. | [TestKeyedSaveFallbackRetainsIdentityUntilFlush][keys] |
| Commit or in-memory acceptance | Capture the selected mode. Acknowledge the group with one ID before the user-message echo and running state. The accepted turn ends with one idle update. | [TestIssue54PromptResponsePrecedesUserMessage](../../e2e/prompt_response_order_test.go), [TestModeSwitchDuringPermissionAppliesToQueuedPrompt](../../e2e/mode_test.go) |
| Cancellation after commit, before the save returns | Both attempts still receive the same ID. `$/cancel_request` leaves the turn running. `session/cancel` ends it with `idle(cancelled)` before any model request. | [TestKeyedRetryCancellationAtCommit][keys] |

See the [lock and reply rules](../concurrency.md#replies-and-the-insertion-boundary),
[retry policy](../adr/0033-prompt-idempotency-keys.md) and
[cold activation policy](../adr/0035-resume-write-and-replay-admission.md).

[resume]: ../../internal/agent/resume_setup_test.go
[keys]: ../../internal/agent/prompt_retries_test.go
[queue]: ../../internal/agent/queue_test.go
[config]: ../../internal/agent/config_updates_test.go
[session]: ../../internal/agent/session.go
[lifecycle]: ../../e2e/lifecycle_test.go
[images]: ../../internal/agent/prompt_images_test.go
[persist]: ../../internal/agent/persist_test.go
