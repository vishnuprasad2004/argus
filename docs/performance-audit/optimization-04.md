# Optimization 04: Collector Reliability and Lifecycle Management

Date: 2026-12-06

## Summary

This change tightens cancellation and channel ownership in the Docker and process collectors, passes screen contexts into historical file and Docker reads, and waits for process log delivery to finish before displaying exit status or taking the automatic statistics snapshot. Backpressure remains bounded and lossless while the owning context is active: no log is intentionally dropped to keep a UI responsive.

Docker daemon integration was unavailable. `docker info --format '{{.ServerVersion}}'` and `docker ps --filter name=argus-tester --format '{{.Names}} {{.Status}}'` both failed with `permission denied while trying to connect to the Docker API at npipe:////./pipe/docker_engine`; Docker also reported access denied reading `C:\Users\vishn\.docker\config.json`. No privilege or security changes were attempted.

## Confirmed problems and root causes

| Finding | Classification | Root cause and effect |
|---|---|---|
| Docker producer could block forever on a full log channel after cancellation | Confirmed | `Stream` sent directly to a bounded channel without selecting on the caller context. The reader/copy goroutines then could remain alive after leaving the screen. |
| Docker stream errors were lost | Confirmed | The `stdcopy.StdCopy` goroutine discarded its returned error; the chat screen also discarded the stream error channel. A UI closure could not distinguish EOF from a source failure. |
| Docker stream copier was not joined | Confirmed | The pipe-copy goroutine had no completion synchronization, and the read end was not closed on cancellation. |
| Docker historical fetch ignored screen cancellation | Confirmed | `ChatModel.loadLogs` used `context.Background()` instead of its workspace context. |
| Process output could send after `logCh` had been closed | Confirmed | The coordinator called `cmd.Wait()`, slept 100 ms, then closed the log channel independently of the two reader goroutines. A slow consumer could block a reader past the sleep, causing a send/close race or panic. |
| Process exit could overtake log delivery in the screen | Confirmed | The exit result and logs were read by independent Bubble Tea commands. The result could trigger stats before buffered logs had been appended to the viewer. |
| Process scanner errors were ignored | Confirmed | `Scanner.Err()` was never checked, so oversized lines/read failures could silently truncate output. |
| Historical file reads ignored screen cancellation | Confirmed | File fetch accepted no context and scanned the complete file before returning; the screen could leave while this work continued. |
| Historical/live overlap can duplicate entries | Strongly supported | History requests the last 200 lines and the follow stream starts with the last 50 lines. Those windows overlap when the source has enough logs. The exact duplicate count varies with intervening writes. No message-text deduplication was added; a stable Docker cursor/time boundary is a separate design task. |
| Process descendants may outlive a canceled direct child | Suspected / not reproduced | `exec.CommandContext` cancels the launched process. This work does not add platform-specific process-group management, so descendants holding inherited pipes may delay reader EOF. |

## Production files changed

- `internal/collectors/docker/stream.go`: cancellation-aware channel send; one stream goroutine owns closing its output channels; multiplex reader and copier are stopped and joined; scanner and Docker copy errors are returned.
- `internal/collectors/docker/fetch.go`: historical fetch shares the cancellable stream reader and returns parse/read failures.
- `internal/collectors/docker/collector.go`: added `Close()` to release the Docker client's idle connections.
- `internal/tui/screens/chat.go`: uses the workspace context for history; removes the extra 500-entry bridge channel and bridge goroutine; consumes the collector channels directly and observes stream completion/errors; closes clients on exit.
- `internal/collectors/process/collector.go` and `types.go`: reader goroutines report completion/errors; the coordinator waits for both readers before calling `Wait`, closing the log channel/file, then publishing and closing the result channel. Removed the 100 ms sleep. Sends select on the process context; scanner errors are propagated.
- `internal/tui/screens/process_chat.go`: channel receive commands are cancellation-aware; process exit presentation/statistics wait for the log channel to be drained.
- `internal/collectors/file/file.go` and `internal/tui/screens/file_chat.go`: historical scan accepts the screen context and checks cancellation between lines.

Tests added: `internal/collectors/docker/stream_test.go`, `internal/collectors/process/collector_test.go`, and `internal/collectors/file/file_test.go`.

## Before and after behavior

### Docker

Before, the producer could block at `logCh <- entry`, the chat bridge could block at `logFeed <- entry`, and neither blocking send had a cancellation arm. The copier's result was discarded and its lifetime was not joined.

After, the producer's bounded send selects between channel capacity and context cancellation. `readDockerStream` owns the reader and pipe lifecycle, closes the source on cancellation, and waits for the `stdcopy` worker. The screen is now the sole consumer of the collector's bounded log channel and its completion channel; the intermediate 500-entry queue and goroutine are gone. When canceled, the Bubble Tea receive command returns without creating a spurious “container stopped” warning.

### Process

Before, the coordinator waited for the command, slept an arbitrary 100 ms, and closed `logCh` without joining stdout/stderr readers. Reader sends could remain blocked or race channel closure.

After, the coordinator owns channel closure. It waits for both pipe readers, then calls `cmd.Wait()`, closes the session file, closes `logCh`, publishes one result, and closes `resultCh`. Each reader sends with a context select and reports Scanner errors. The screen waits for both result arrival and `logCh` drain before showing the exit row and capturing logs for stats. Ordering within each individual stdout or stderr pipe is retained; relative ordering between the two pipes is not guaranteed by the source and is not claimed.

### File history

Before, the screen's file-fetch command could not stop scanning when its context was canceled. After, `FetchLogs(ctx, ...)` checks cancellation before opening and between scanned lines; its `defer` continues to close the file on all return paths. Cancellation cannot interrupt a single blocked filesystem `Read` at the OS layer, but ordinary local file reads are finite.

## Channel ownership and cancellation lifecycle

| Channel/resource | Owner | Closure/completion rule |
|---|---|---|
| Docker stream log and error channels | `DockerCollector.Stream` producer | Producer sends one terminal error (nil only for internal successful EOF, which is translated to “container stopped”), then closes both channels. The screen only receives. |
| Docker reader, pipe ends, `stdcopy` goroutine | `readDockerStream` invocation | Context cancellation closes the reader/read pipe; copy goroutine reports completion; helper joins it before returning. |
| Process log/result channels | Process coordinator | Pipe workers never close shared channels. Coordinator waits for both workers, closes logs, sends one result, and closes results. |
| Process command and session file | `ProcessCollector` | Child command is derived from the screen context. Coordinator closes the file after readers stop; startup failures close it immediately. |
| File descriptor | `FetchLogs` call | The fetch owns the opened file and defers close, including cancellation and parse/read error paths. |

The bounded Docker queue remains 100 entries and the bounded process queue remains 100. If consumers fall behind, producers block and apply backpressure until the reader drains or its context is canceled. The removed Chat bridge queue reduces hidden backlog; it does not change the collector's bounded queue or introduce dropping.

## Correctness and regression validation

Added deterministic checks cover:

- Docker send blocked by a full channel then released by cancellation.
- Docker stream blocked waiting for bytes then released by cancellation.
- Docker normal EOF, source-copy error propagation, and source-reader closure.
- Process pipe send blocked by a slow/full consumer then released by cancellation.
- Process pipe reader termination when command cancellation closes its pipe.
- Oversized process line causing a scanner error and cancellation of the owning command context.
- Three repeated process collector start/clean completion cycles, including output delivery, result delivery, coordinator termination, and file closure.
- File historical fetch with an already-canceled context.

Results on Windows/amd64:

- `go test ./...`: passed after the final changes.
- `go vet -mod=readonly ./...`: exit 0.
- `go build -mod=readonly ./...`: exit 0.
- Application entry-point build `go build -mod=readonly -o docs/performance-audit/optimization-04/raw/argus-optimization-04.exe .`: exit 0.
- `go test -race ./...`: unavailable; Go reports `-race requires cgo; enable cgo by setting CGO_ENABLED=1` and this environment has `CGO_ENABLED=0`. No security setting was changed.
- Docker integration: unavailable due the named pipe/config access-denied errors above.

Raw validation output and workload profiles are under `docs/performance-audit/optimization-04/raw/`. The application build succeeded; its 47 MB executable was removed after validation to keep generated artifacts small.

## Performance regression check

The existing fixed-history `BenchmarkAuditHistory/AppendAndRefresh` was rerun at the same `-benchtime=200ms -count=3 -benchmem` settings. Medians from this run:

| Retained entries | Optimization 03 recorded median | Optimization 04 repeat median | Repeat allocations |
|---:|---:|---:|---:|
| 100 | 948,006 ns/op | 460,400 ns/op | 172,229 B/op; 2,619 allocs/op |
| 500 | 4,104,875 ns/op | 2,129,978 ns/op | 916,073 B/op; 12,450 allocs/op |
| 1,000 | 7,474,593 ns/op | 4,038,933 ns/op | 1,700,546 B/op; 24,727 allocs/op |
| 2,000 | 15,913,992 ns/op | 8,257,174 ns/op | 3,561,405 B/op; 49,283 allocs/op |

These operations exercise the unchanged log-viewer implementation, not collector paths. The lower repeat times are run-to-run variation and are not attributed to this collector change; allocations are materially the same as Optimization 03. Raw results are in `raw/benchmark-repeat.txt`.

The existing bounded component workload was also run at 100 generated events/sec for 10 seconds with 256-entry retention (so it necessarily wrapped): 1,000 generated/sent/received/processed; 0 dropped, unsent, or queued; 99.76 processed/sec; 256 retained; 744 evicted; 200 content refreshes; 58 GC cycles; peak sampled Go heap 4.94 MB; live heap after GC 2.46 MB; max sampled goroutines 3. This is a deterministic component workload, **not** Docker ingestion, the process collector, a PTY, or actual terminal rendering. Raw JSON output and profiles are in `raw/workload100/`.

No collector throughput or RSS comparison can be made because Docker was inaccessible. No regression is visible in the unchanged viewer component benchmark, but that does not establish end-to-end performance.

## Remaining issues and limitations

- Docker collector integration, Docker log rates, and interactive TUI cancellation were not exercised because the daemon pipe was permission-denied.
- The race detector could not run because CGO is disabled.
- Historical/live Docker windows may overlap. Exact cursor semantics need investigation before deduplication; comparing message text would be unsafe.
- `CommandContext` does not manage process trees. A future platform-aware process-group policy may be needed for commands that spawn children.
- File cancellation is checked between scanner reads; it cannot force an arbitrary OS read to return.
- Process stderr and stdout are read concurrently, so cross-stream ordering remains undefined.
- The Go commands succeeded but emitted a non-fatal module-stat-cache warning because writing under `C:\Users\vishn\go\pkg\mod\cache\download\...` was denied. Cached dependencies allowed tests, vet, and builds to finish; module cache permissions were not changed.
- Build artifacts and raw outputs live in the audit raw directory; do not treat them as production source changes.

## Concurrency concepts illustrated

- **Channel ownership:** the goroutine that coordinates all producers closes a shared channel. A reader worker must not close a channel other workers may still send to.
- **Cancellation-aware blocking:** `select { case ch <- value: ...; case <-ctx.Done(): ... }` lets a blocked send stop when its owner is canceled. A context does not magically interrupt arbitrary I/O; the owning code must close the reader or terminate the child process too.
- **Backpressure:** bounded channels make a slow consumer slow the producer. This preserves events while active and bounds memory; cancellation is the explicit endpoint where pending work may stop.
- **Join before cleanup:** a `WaitGroup`/completion channel lets the coordinator know readers have stopped before it closes channels/files. A fixed sleep cannot prove another goroutine has finished.
- **EOF versus error:** channel closure indicates no more values; a separate result communicates why the stream ended. Both are needed for a useful frontend state.
- **Bubble Tea ownership:** collector workers send data through channels, while the screen's `Update` remains the owner of mutable UI state. The process screen now delays its exit snapshot until all prior log messages have been handled.
- **Source ordering:** a pipe has an order of its own, but two independent pipes do not provide a shared total order without an explicit timestamp/sequence protocol.

## Reproduction commands

Run from the repository root in PowerShell:

```powershell
$env:GOCACHE = (Resolve-Path docs/performance-audit/optimization-01/raw/go-cache).Path
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
go test ./...
go vet -mod=readonly ./...
go build -mod=readonly ./...
go build -mod=readonly -o docs/performance-audit/optimization-04/raw/argus.exe .
go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditHistory/AppendAndRefresh/(100|500|1000|2000)$' -benchtime=200ms -count=3 -benchmem
$env:AUDIT_BOUNDED_RUN = '1'
$env:AUDIT_RATE = '100'
$env:AUDIT_SECONDS = '10'
$env:AUDIT_RETENTION_CAPACITY = '256'
$env:AUDIT_PROFILE_DIR = (Resolve-Path docs/performance-audit/optimization-04/raw/workload100).Path
go test ./internal/tui/components -run '^TestAuditBoundedRetentionWorkload$' -count=1 -v -timeout=20s
docker info --format '{{.ServerVersion}}'
docker ps --filter name=argus-tester --format '{{.Names}} {{.Status}}'
```
