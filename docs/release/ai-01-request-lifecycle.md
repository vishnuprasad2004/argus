# AI Request Lifecycle Reliability

## Summary

This change gives every interactive AI request a workspace-scoped identity, child context, and one authoritative terminal message. Nonterminal stream and tool events carry the request ID. A request is accepted only once, the query input and thinking indicator are restored on completion, failure, or cancellation, and late events cannot replace a newer answer.

No external AI calls were made. The model seam is exercised with deterministic fakes.

## Confirmed root causes

- The orchestrator event channel carried no request identity. A screen could not tell whether an event belonged to its current query or an earlier screen/request.
- Provider callbacks and tool progress used direct blocking channel sends. If the UI stopped consuming events, cancellation could not release the producer.
- Completion was represented through more than one path: streamed chunks, `EventAnswer`, and a separate query result. This allowed duplicate answers and left success results from fallback and memory commands without a reliable rendering path.
- Gemini stream errors after partial output were reported as success, so the UI could not distinguish a completed response from an interrupted partial answer.
- Screen handlers had no single request owner to prevent overlapping requests or cancel only the active AI operation.
- Agent construction dereferenced missing configuration in some entry paths.

## Before and after architecture

Before:

```mermaid
flowchart LR
  Input[Query input] --> Screen[Screen handler]
  Screen --> Orch[Orchestrator]
  Orch --> Events[Shared untagged event channel]
  Events --> UI[Streaming UI]
  Orch --> Result[Separate query result]
  Result --> UI
```

After:

```mermaid
flowchart LR
  Input[Query input] --> State[Workspace AIRequestState]
  State -->|request ID + child context| Run[Orchestrator RunRequest]
  Run -->|tagged nonterminal events| Events[Shared event channel]
  Events -->|ID checked| UI[Screen Update]
  Run -->|one terminal message| Done[AIRequestCompletionMsg]
  Done --> UI
  Cancel[Ctrl+C or screen context exit] -->|cancel child context| State
  State --> Run
```

The Bubble Tea update goroutine owns the request state and screen mutations. The model command performs orchestration and emits messages; it does not mutate UI state.

## Implementation changes

- `agents/types.go`: added the narrow `ChatStreamer` test seam, request IDs on `AgentEvent`, and an explicit thinking event.
- `agents/gemini_agent.go`: return partial text together with stream errors, tolerate an optional chunk callback, and reject nil/empty API configuration before client creation.
- `agents/orchestrator_agent.go`: added `RunRequest`; all progress events use a context-aware send; terminal results are returned only through the request command; successful stats fallback and memory responses now return through that same result path. Provider errors after streaming preserve text but remain failures. Tool events carry the same request ID.
- `internal/tui/workspace/query.go` and `core.go`: added unique request IDs, one-active-request state, cancellation, stale-message checks, and one terminal transition. Terminal rendering replaces the live draft with the returned result, preventing duplicate or truncated final answers.
- `internal/tui/screens/chat.go`, `file_chat.go`, and `process_chat.go`: integrated tagged events and terminal messages, restored input on every outcome, guarded overlapping requests, and exposed `Ctrl+C` as request cancellation. Existing Escape behavior cancels the screen context, which cancels its active request. Neither action cancels log collection through the request-specific shortcut.
- `internal/tui/components/thinking.go`: starts the progress indicator on the explicit thinking event.
- `internal/tui/screens/performance_audit_test.go`: updated the old duplicate-path characterization to assert that unscoped legacy events are ignored and only the query result is rendered.
- Added deterministic tests in `agents/orchestrator_lifecycle_test.go` and `internal/tui/workspace/request_lifecycle_test.go`.

## Important engineering decisions

- A process-wide atomic counter supplies IDs. A counter held only by a screen could restart at 1 after screen replacement, allowing a delayed event to appear current.
- The existing per-orchestrator bounded event channel is retained. A new queue or event broker would add lifecycle and ordering complexity. Request IDs and cancellation-aware sends handle the observed failure modes.
- The command return is the sole terminal result. `EventAnswer` is no longer emitted as another completion path. Stream chunks remain provisional and the terminal message is authoritative.
- A canceled request stays active until its terminal message is handled. This prevents a second request from starting while the first command is still unwinding.
- `Ctrl+C` is intercepted only while an AI request is active. It cancels the child request context; the workspace context and collector remain running. The shortcut is shown in the screen footer.
- On provider failure after partial output, preserve the partial text and show a failed outcome. On user cancellation, preserve any available partial text and show a canceled outcome. Neither is presented as successful completion.

## Validation

Commands run from the repository root with `GOCACHE` set to `docs/performance-audit/optimization-01/raw/go-cache`, `GOPROXY=off`, and `GOTOOLCHAIN=local`:

| Command | Result |
|---|---|
| `go test ./...` | Passed |
| `go vet ./...` | Passed |
| `go build ./...` | Exit code 0; emitted a non-fatal denied write to the user Go module download stat cache |
| `git diff --check` | Passed; Git printed line-ending normalization warnings only |

The fake-model tests cover successful direct streaming, tool-assisted output, provider failure before and after partial streaming, stats fallback, missing configuration, memory-command return, cancellation during streaming, and cancellation while the event channel is full. Workspace tests cover one-at-a-time requests, non-reused IDs across screens, one-time terminal handling, partial-output preservation, focus restoration, stale completions/events, missing-config completion, and cancellation-aware event waiting. Screen tests also verify that Escape cancels the active request context on Docker, file, and process screens, and that an unscoped old-style event cannot create a duplicate answer.

## Remaining limitations

- The Google provider SDK was not contacted. Cancellation behavior at the remote service and real provider chunk timing were not integration-tested; only the SDK iterator's context use and the fake stream seam were inspected.
- The legacy `Run` method remains for non-TUI callers and uses request ID zero. The interactive screens use `RunRequest` through `AIRequestState`.
- The orchestrator retains conversation history as mutable state. The workspace now serializes requests per workspace; callers that invoke the same orchestrator concurrently outside this flow still need their own serialization.
- Tool selection remains prompt-text based. Native Gemini function calling was not added.
- A bounded channel can still impose backpressure while the UI is alive. Cancellation releases blocked sends; events are not silently dropped.
- `go build` completed successfully, but this environment denied a nonessential module stat-cache write outside the repository.

## Three functions to study

1. `AIRequestState.Start` in `internal/tui/workspace/query.go`: how a child context, request ID, event watcher, and one terminal Bubble Tea command are created.
2. `Orchestrator.RunRequest` in `agents/orchestrator_agent.go`: how the model result, partial failures, fallback, and request-scoped progress events flow through the orchestration layer.
3. `HandleAIRequestCompletion` in `internal/tui/workspace/query.go`: how a single accepted terminal message restores UI state and reconciles provisional streamed text with the final response.

