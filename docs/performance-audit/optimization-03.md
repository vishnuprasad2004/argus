# Optimization 03: Decouple Log Ingestion from Rendering

## Summary

Log appends now update only the bounded retention ring and dirty state. A one-shot Bubble Tea command schedules viewport reconstruction after a configurable interval, defaulting to 50 ms. Bursts of entries therefore share one reconstruction. The timer goroutine only waits and returns a message; the owning screen handles that message and mutates the viewport on the Bubble Tea update path.

The 60-second, 100 logs/sec headless workload processed all 6,000 events, retained the latest 2,000, and evicted 4,000. It reconstructed content 1,200 times instead of once per event. Against Optimization 02's matching 60-second workload, cumulative Go allocations fell from 18.37 GB to 3.93 GB (4.68x lower) and GC cycles from 5,114 to 1,068 (4.79x lower). This is component and headless screen evidence. No real terminal or Docker end-to-end performance was measured, so this does not establish that an interactive freeze is resolved.

The 50 ms interval remained workable through 1,000 generated logs/sec in the bounded harness: 10,000 generated and processed, no drops, peak queue 121 of 500, and about 995 processed/sec. A full-history refresh took as long as 75.9 ms at that rate, so neither 50 ms nor the input delay is a hard real-time guarantee. The 25 ms setting nearly saturated the synthetic queue at 500/sec; 100 ms reduced allocations further but doubles the nominal content staleness. Keep 50 ms as the initial default and validate the actual TUI with Docker before making claims about user-perceived responsiveness.

## Implementation

- [`log_viewer.go`](../../internal/tui/components/log_viewer.go:16): `AppendLog` retains/rejects/evicts as before, increments counters and sequence IDs, and marks accepted changes dirty. It no longer formats all retained entries or calls `viewport.SetContent` for every event.
- `LogRetentionConfig.RefreshInterval` accepts a positive interval; zero selects `DefaultLogRefreshInterval` (50 ms). Negative intervals are rejected.
- `ScheduleRefresh` allows at most one pending timer. The command captures the timer context and immutable generation/owner identifiers; it does not read or mutate viewer or viewport state from its goroutine.
- `HandleRefresh` rejects stale or foreign messages and runs `Refresh` on the screen update goroutine. `Refresh` does nothing while clean, reconstructs the newest retained snapshot when dirty, and updates follow/paused state.
- `displayedRanges` describes the last rendered content separately from the live ring. A paused scroll anchor is captured against those displayed ranges before new content replaces them. The sequence is then resolved against the newly rendered ranges. This preserves an inspected record through multiple ring evictions between refreshes, or moves to the oldest retained event and sets the existing eviction indicator when that record is gone.
- Chat, process, and file screens handle `LogRefreshMsg`, schedule after appends (once after bulk historical loads), and stop/invalidate a pending timer on Escape and `/quit`: [`chat.go`](../../internal/tui/screens/chat.go:81), [`process_chat.go`](../../internal/tui/screens/process_chat.go:83), and [`file_chat.go`](../../internal/tui/screens/file_chat.go:86).
- No ring-buffer, retention, collector, AI provider, or production batching changes were added. `Logs()`/`Snapshot()` isolation and the existing AI and collector interfaces remain unchanged.

The current renderer still constructs the full retained history on each refresh. Its work is O(R × F), where R is retained entries and F is formatting cost per entry. Rendering frequency falls from approximately one rebuild per accepted event to at most one outstanding scheduled refresh, but a single refresh is still proportional to the retained history.

### Scheduling and batching decision

Bubble Tea serializes `Update` calls. Its commands run asynchronously and return messages; only the `Update` handler touches `LogViewer` and the viewport. The timer is one-shot: more log messages mark the viewer dirty while the timer is pending, and the timer refreshes the latest snapshot. This coalesces events without creating an unbounded secondary log queue or moving mutable UI state to a worker.

The existing log message chain was retained; bounded message batching was not added. The 50 ms headless workloads processed the target rates without drops or end-of-run backlog. At 1,000/sec the largest observed test-channel queue was 121/500, while at 500/sec the 50 ms interval peaked at 37/500. This does not emulate Bubble Tea's exact terminal event loop and does not prove that keyboard messages cannot starve in a real interactive session. The 25 ms / 500/sec run peaked at 397/500 (79.4%) and had a 792 ms maximum generator-to-processor delay; this interval should not be used at that tested load without further investigation. Revisit batching only if a real TUI test shows persistent log-message backlog or input starvation.

## Benchmark environment and method

Windows amd64, Go 1.27.3, Intel Core i5-13420H, 12 logical CPUs. Dependencies were reused offline (`GOPROXY=off`, `GOTOOLCHAIN=local`). The existing deterministic `internal/perfaudit` generator supplied seed 42, 160-byte target entries, multiline every 10 entries, and unique event IDs. The existing bounded workload harness was extended to support refresh intervals and an every-append comparison mode; it did not introduce a separate framework. Each matrix run was bounded to 10 seconds, a 250 ms single-append watchdog, a 256 MiB Go-heap guard, and a 500-slot channel. The soak used the same safeguards for 60 seconds. Default retention was 2,000 entries and a 16 MiB logical payload budget.

The queue figures refer to the harness's producer channel, not Bubble Tea's internal message queue. `ViewCalls` counts headless `View()` invocations. `content_rebuilds` counts successful full-content refreshes; `rendered_entry_occurrences` sums retained records included in those reconstructions. `Dropped` and `Unsent` were zero in passing workloads. Sequence IDs and ring counters showed the expected FIFO evictions. Display count is not used as a loss measurement.

## Rate matrix (50 ms interval)

| Requested logs/sec | Generated / processed | Actual processed/sec | Content rebuilds | Retained / evicted | Max producer queue / 500 | Allocated bytes | GC cycles | Max refresh ms | Peak Go heap | Live Go heap after GC |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 10 | 100 / 100 | 9.97 | 100 | 100 / 0 | 1 | 14.1 MB | 8 | 3.01 | 3.89 MB | 2.54 MB |
| 50 | 500 / 500 | 49.81 | 200 | 500 / 0 | 1 | 113.6 MB | 46 | 8.24 | 5.25 MB | 2.75 MB |
| 100 | 1,000 / 1,000 | 99.67 | 200 | 1,000 / 0 | 4 | 227.7 MB | 83 | 48.50 | 5.88 MB | 2.95 MB |
| 500 | 5,000 / 5,000 | 497.31 | 199 | 2,000 / 3,000 | 47 | 816.6 MB | 241 | 54.99 | 7.36 MB | 3.39 MB |
| 1,000 | 10,000 / 10,000 | 996.20 | 200 | 2,000 / 8,000 | 103 | 1.125 GB | 329 | 74.02 | 7.34 MB | 3.39 MB |

All five runs reached their requested event counts, reported zero rejected, dropped, or unsent events, and ended with an empty producer queue. At 10/sec, a 50 ms timer naturally did not coalesce events because they arrived about every 100 ms. At higher rates, actual rebuilds fell substantially below event count. At high retention, each full reconstruction can exceed the requested timer period; timer ticks coalesce and are handled when the single-owner update loop is available.

## Refresh interval comparison at 500 logs/sec

Same seed, event size, retention, and 10-second workload; only interval changed.

| Interval | Processed/sec | Rebuilds | Allocated bytes | GC cycles | Max refresh ms | Max producer queue / 500 | Max generator-to-processor delay |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 25 ms | 497.63 | 396 | 1.382 GB | 396 | 80.36 | 58 (11.6%) | 114.67 ms |
| 50 ms | 497.82 | 200 | 819.5 MB | 243 | 40.67 | 22 (4.4%) | 43.12 ms |
| 100 ms | 497.41 | 100 | 530.2 MB | 157 | 36.48 | 25 (5.0%) | 49.91 ms |

The 25 ms run did nearly twice as many reconstructions as 50 ms and substantially more allocations/GC, while the 100 ms run did half as many reconstructions as 50 ms and the least allocation/GC. A prior 25 ms repetition, preserved in `raw/interval-25.txt`, had a transient producer backlog of 397/500 and a 792 ms maximum generator-to-processor delay; the final-code rerun was 58/500 and 115 ms. The variance means 25 ms can create much higher load during scheduling stalls, but this small matrix does not establish that it will saturate consistently. The 100 ms interval reduces work with a longer intended stale-content window. The 50 ms default remains a middle setting; a user-facing freshness choice still needs actual terminal validation.

## Optimization 02 comparison: matched 100/sec, 60-second soak

Both rows use the existing deterministic 160-byte/multiline workload, default 2,000-entry ring, 16 MiB payload budget, 100 generated logs/sec, and a 60-second run. Optimization 02 reconstructed on every append. Optimization 03 used a 50 ms scheduled refresh. The same workload harness measured `View()` once per processed event in both runs.

| Metric | Optimization 02 | Optimization 03 | Change |
|---|---:|---:|---:|
| Generated / received / processed | 6,000 / 6,000 / 6,000 | 6,000 / 6,000 / 6,000 | equal |
| Actual processed/sec | ~100 | 99.90 | equivalent |
| Full content reconstructions | 6,000 | 1,198 | 5.01x fewer |
| Cumulative Go allocations | 18.369 GB | 3.921 GB | 4.68x lower |
| GC cycles | 5,114 | 1,071 | 4.78x fewer |
| Max append/update work | 34.76 ms `AppendLog` including render | 0.329 ms `AppendLog` only | not same operation boundary |
| Max refresh | included in `AppendLog`; not separately timed | 76.84 ms | separately exposed in O3 |
| Max `View()` | 5.06 ms | 20.29 ms | headless; worse in this run |
| Max generator-to-processor delay | 94.84 ms | 88.34 ms | similar; no improvement established |
| Max producer queue / pending at end | 9 / 0 | 9 / 0 | equal |
| Retained / evicted / rejected | 2,000 / 4,000 / 0 | 2,000 / 4,000 / 0 | equal |
| Retained logical payload | 345,372 bytes | 345,372 bytes | equal |
| Peak sampled Go heap / live heap after GC | 7.79 / 3.39 MB | 7.86 / 3.41 MB | effectively similar |

The append-time comparison is intentionally labeled: Optimization 02's append included the full formatting and viewport update, while Optimization 03 times the now-small ring insertion separately. The paired workload shows lower total allocation and GC work at unchanged throughput, but does not show lower maximum message delay. These are Go heap figures, not process RSS.

### Fixed-history benchmark comparison

The existing benchmark now separates append-only from `AppendAndRefresh`, which matches the former Optimization 02 operation boundary. Values are medians of three runs at `-benchtime=200ms -benchmem`; entries and fixture are unchanged from the previous benchmark. The O2 values below are from `optimization-02.md` and its raw output. Benchmarks on this Windows host showed substantial run-to-run variance; use the workload soak above for the larger repeated-workload comparison.

| Entries | O2 AppendLog (ns/op) | O3 Append only (ns/op; B/op) | O3 Append + refresh (ns/op; B/op) |
|---:|---:|---:|---:|
| 100 | 473,602 | 43 (0) | 948,006 (172,237) |
| 500 | 2,142,724 | 45 (0) | 4,104,875 (916,095) |
| 1,000 | 4,338,219 | 42 (0) | 7,474,593 (1,700,511) |
| 2,000 | 8,804,168 | 44 (0) | 15,913,992 (3,561,227) |

The append-only operation is now O(1) aside from copying entry metadata and possible FIFO eviction. A full refresh remains O(R × F). The measured O3 full-refresh operation is slower than the recorded O2 append median in these fixed-history runs. The separate range bookkeeping is a possible contributor, but the CPU profile attributes the bulk of refresh CPU to existing Lip Gloss styling and ANSI width work; the benchmark alone does not prove the range map caused the difference. The main measured benefit is doing that expensive work less often. Final raw medians are in `raw/history-post-counter.txt`; an earlier result set is retained as `raw/history-post-counter.txt`.

The single-call append timer is below useful resolution in several rate runs; isolated append benchmarks measured roughly 42–45 ns/op with zero B/op for the fixture used. Treat those microbenchmarks as a component lower bound, not an end-to-end input latency. The 60-second soak's occasional scheduling outlier raised its maximum append measurement to 1.01 ms.

## Profile analysis

The existing official Go profiling tools were used with the new 2,000-entry `AppendAndRefresh` benchmark and the 60-second workload profiles. The final benchmark profiles are under `raw/bench-profiles-post-counter/` and the workload profiles are under `raw/soak-100-post-counter-profile/`.

- The benchmark allocation profile sampled 835.46 MB total over the profile run. `strings.(*Builder).WriteString` accounted for 71.1% flat allocation, `strings.genSplit` 7.7%, and `renderLogs` 96.2% cumulative. `Refresh` was 98.0% cumulative. `viewport.SetContent` was 1.5% cumulative allocation.
- The benchmark CPU profile attributed 65.7% cumulative CPU to `renderLogs`; Lip Gloss `Style.Render` was 56.8% cumulative, ANSI width and parser work about 16.8%, and viewport `SetContent` 8.5%. These nested percentages overlap and must not be summed.
- The 60-second allocation profile sampled 3.767 GB total. `renderLogs` was 88.7% cumulative; Lip Gloss `Style.Render` was 45.0% cumulative. The `View`/viewport path accounted for another 9.6% cumulative in this headless run. This supports full formatting as the remaining allocation hotspot; it does not isolate ANSI terminal paint.
- The post-GC heap profile sampled 6.58 MiB in-use process heap, while `runtime.MemStats` recorded 3.41 MiB live heap. The difference reflects sampling and test/runtime state; neither is RSS or a precise log-only measurement.
- The goroutine profile had two goroutines at capture (test main and the profile writer); `runtime.NumGoroutine` also returned to two after the producer completed. No workload producer or timer goroutine remained.

## Correctness and regression tests

Added or updated tests cover: default and invalid refresh intervals; append-only dirty state; multiple appends coalescing into one reconstruction; clean refresh being a no-op; a single pending timer; latest-content flush after the timer; rejection of duplicate/stale refresh messages; cancellation on screen exit; screen-level refresh message handling; follow mode; paused scrolling; and anchors when multiple records are evicted before refresh. Existing retention, payload budget, sequence, snapshot-isolation, renderer-equivalence, and AI snapshot tests remain in the suite.

Validation results:

- `go test ./...` — passed.
- `go vet -mod=readonly ./...` — passed.
- `go build -mod=readonly -o docs/performance-audit/optimization-03/raw/argus-optimization-03-post-counter.exe .` — exit code 0; the executable was produced. Go emitted a nonfatal `Access is denied` warning while attempting to write its user module stat cache under `C:\Users\vishn\go\pkg\mod`; readonly module mode did not prevent build completion.
- Focused timer/screen tests — passed.
- Bounded 10/50/100/500/1,000 logs/sec matrix, 25/50/100 ms sweep, and 60-second 100/sec soak — passed their accounting and resource guards.

The first 10/sec matrix invocation was recorded as `raw/workload-10.txt` and failed only because the preexisting bounded-workload assertion incorrectly required a ring wrap even when fewer than 2,000 events were generated. The assertion was corrected to require eviction only when received events exceed capacity; all rates were rerun to distinct `*-fixed.txt` outputs and passed. Earlier raw outputs were retained.

The harness directly exercises component and screen models without a PTY. The `Update` latency probe injects `tea.KeyDown` into the component; sub-microsecond readings were below useful timer resolution on some runs. It is not a keyboard-to-terminal-response measurement. Actual Docker collection, Bubble Tea terminal painting, and interactive historical navigation under a live stream were not tested in this optimization.

## Remaining bottlenecks and limitations

- A refresh still reconstructs all retained entries and performs Lip Gloss styling, ANSI parsing/width calculations, and viewport content parsing. At 2,000 records, the measured full refresh can take tens of milliseconds and occasionally longer than the configured interval.
- At 1,000 logs/sec, the 50 ms workload retained no loss but reached a 121-entry producer backlog and a 120 ms maximum generator-to-processor delay. A real terminal may add rendering and terminal I/O costs.
- The periodic workload's `select` loop is a headless approximation, not Bubble Tea's actual dispatcher. Its backlog is not the Bubble Tea message queue.
- Go allocations, Go heap, and pprof output do not measure RSS, CPU utilization percentage, physical terminal paint, Docker collector receipt rate, or keypress-to-screen latency.
- Every event still invokes screen `Update` and `View`; this change limits full log-content reconstruction, not the frequency of Bubble Tea messages or terminal redraws.
- `View()` allocation and formatting remain measurable costs. Further throttling, batching, or virtualization needs evidence from interactive Docker testing and a separate design review.

## Reproduction

From PowerShell at the repository root. Existing `raw/` results are retained; use new profile output folders for reruns.

```powershell
$env:GOCACHE = (Resolve-Path docs/performance-audit/optimization-01/raw/go-cache).Path
$env:GOPROXY = 'off'; $env:GOTOOLCHAIN = 'local'
go test ./... -count=1
go vet -mod=readonly ./...
go build -mod=readonly -o docs/performance-audit/optimization-03/raw/argus-optimization-03-repro.exe .

$env:AUDIT_BOUNDED_RUN = '1'; $env:AUDIT_BOUNDED = '1'
$env:AUDIT_RATE = '100'; $env:AUDIT_SECONDS = '60'; $env:AUDIT_BURST = '1'
$env:AUDIT_RETENTION_CAPACITY = '2000'; $env:AUDIT_RETENTION_BYTES = '16777216'
$env:AUDIT_REFRESH_MS = '50'
New-Item -ItemType Directory docs/performance-audit/optimization-03/raw/repro-profile | Out-Null
$env:AUDIT_PROFILE_DIR = (Resolve-Path docs/performance-audit/optimization-03/raw/repro-profile).Path
go test ./internal/tui/components -run '^TestAuditBoundedRetentionWorkload$' -count=1 -v -timeout=75s
go tool pprof -top -alloc_space "$env:AUDIT_PROFILE_DIR/workload-allocs.pprof"
go tool pprof -top -inuse_space "$env:AUDIT_PROFILE_DIR/workload-heap.pprof"

go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditHistory$' -benchtime=200ms -count=3 -benchmem
go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditHistory/AppendAndRefresh/2000$' -benchtime=2s -benchmem `
  -memprofile docs/performance-audit/optimization-03/raw/repro-allocs.pprof `
  -cpuprofile docs/performance-audit/optimization-03/raw/repro-cpu.pprof
```

For the rate matrix, repeat the bounded workload with `AUDIT_SECONDS=10` and `AUDIT_RATE` set to `10`, `50`, `100`, `500`, and `1000`; use a distinct empty `AUDIT_PROFILE_DIR` for each run. For the interval comparison, hold rate at 500 and repeat with `AUDIT_REFRESH_MS` set to 25, 50, and 100. Workload outputs and profiles from this investigation are under `docs/performance-audit/optimization-03/raw/`.
