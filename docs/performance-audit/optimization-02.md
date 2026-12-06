# Optimization 02: Bounded log retention

## Implementation

`LogViewer` now stores retained records in a fixed-capacity circular array. The default constructor keeps its existing signature and uses **2,000 entries** with a **16 MiB payload budget**. `NewLogViewerWithRetention` accepts a custom entry capacity and payload budget and returns an error for nonpositive values.

The test-only `internal/tui/components/performance_audit_test.go` was adapted to seed rings before benchmark timers and adds `AppendWrapped` plus a distinct opt-in bounded-retention workload. No new benchmark framework or dependency was added.

Each received append gets a monotonically increasing sequence ID, including entries later rejected for exceeding the whole payload budget. Accepted records are inserted at the ring tail. If either the entry capacity or payload budget would be exceeded, the oldest records are evicted FIFO until the new record fits. A single oversized record is rejected without evicting valid retained history. Eviction zeros the old ring slot to release its entry and metadata references.

The payload budget counts UTF-8 bytes in level, source, message, and metadata keys and values. It does not count timestamps, Go struct/map/slice overhead, allocator rounding, ANSI styling, or the viewport's rendered text. It is a logical payload bound, not an RSS limit.

`Snapshot()` returns chronological `LogRecord` values with sequence IDs. `LogAt(i)` indexes chronologically from the oldest retained record. Existing `Logs()` continues to return `[]types.LogEntry` for existing consumers, but now returns an independent chronological copy and clones metadata maps. The process screen's `/stats` path captures that snapshot in the Bubble Tea update goroutine before starting its async command; this avoids reading the changing ring from a second goroutine. The UI remains the single owner of ring mutation; no mutex was added.

Counters are exposed through `RetentionStats()`: `Received` is cumulative append calls (including rejected entries), `Retained` is the current entry count, `Evicted` is cumulative previously accepted entries removed, and `Rejected` is cumulative oversized entries. Rejected inputs consume sequence IDs, so IDs can have gaps. For a viewer with no external resets, `Received = Retained + Evicted + Rejected`.

Rendering still uses Optimization 01's local `strings.Builder` and preserves the previous timestamp/severity/source/message formatting and trailing newline. Each ring record also stores its rendered physical-line span. When paused, appends retain the inspected event and line within its multiline message if it is still present. If eviction removes that event, the viewport moves to the oldest retained record and displays an “older history evicted” indicator. Following mode continues to move to the bottom.

## Correctness coverage

`internal/tui/components/log_retention_test.go` covers default limits; empty, partially filled, full, and wrapped rings; FIFO chronology; logical indexing; invalid capacities; byte-limit eviction; oversized rejection; skipped sequence IDs; instance isolation; input metadata copying; eviction slot clearing; snapshot isolation and survival across later eviction; follow behavior; and paused anchors both retained and evicted. The existing renderer output-equivalence and scrolling tests also pass.

`Snapshot()` and `Logs()` do not expose ring slots or the retained metadata maps. Their copies remain stable as subsequent appends evict records. This protects asynchronous query consumers from ring reuse. It does not make the mutable `LogViewer` safe for arbitrary concurrent calls; production state changes remain on the Bubble Tea update path.

## Fixed-history benchmark comparison

Windows amd64, Go 1.27.3, Intel Core i5-13420H, 12 logical CPUs. Optimization 01 and 02 use the existing deterministic fixture and `-benchtime=200ms -count=3 -benchmem`. Values below are medians per operation. The original Render/Append/View subbenchmarks remain; benchmark setup now seeds the ring before `ResetTimer`. Optimization 02 results are in `raw/history-after.txt`; Optimization 01 comparison values are in `../optimization-01/raw/history-after.txt`.

| Entries | Render ns/op Opt 01 → 02 | Render B/op Opt 01 → 02 | Append ns/op Opt 01 → 02 | Append B/op Opt 01 → 02 | View ns/op Opt 01 → 02 |
|---:|---:|---:|---:|---:|---:|
| 100 | 435,349 → 441,711 | 162,451 → 162,436 | 459,735 → 473,602 | 172,229 → 172,235 | 88,535 → 92,787 |
| 500 | 2,059,007 → 1,809,307 | 898,615 → 898,547 | 2,240,512 → 2,142,724 | 916,097 → 916,052 | 92,146 → 90,525 |
| 1,000 | 3,528,552 → 3,472,668 | 1,674,402 → 1,674,271 | 4,052,540 → 4,338,219 | 1,700,517 → 1,700,466 | 97,843 → 92,353 |
| 2,000 | 7,542,863 → 7,406,530 | 3,512,610 → 3,512,213 | 8,338,861 → 8,804,168 | 3,561,266 → 3,561,200 | 92,642 → 94,430 |

The fixed-history render and append results are broadly similar to Optimization 01, as expected: the ring bounds storage but does not reduce the cost of rebuilding the currently retained viewport. Differences are small relative to the improvement from Optimization 01 and vary in both directions.

An additional existing-benchmark subcase, `AppendWrapped`, fills a ring of exactly N records and then repeatedly appends while evicting one record per operation. Median results were:

| Capacity / retained entries | Append with wrap ns/op | B/op | allocs/op |
|---:|---:|---:|---:|
| 100 | 659,634 | 313,773 | 2,986 |
| 500 | 2,277,129 | 970,690 | 12,692 |
| 1,000 | 4,238,251 | 1,722,372 | 24,824 |
| 2,000 | 8,313,870 | 3,573,266 | 49,326 |

Ring index advancement, record insertion, and FIFO eviction are O(1); payload-driven eviction is O(E) for E evicted records. The complete AppendLog still rebuilds formatted content and resets viewport content, so its dominant work remains O(NL) per append for N retained records with average rendered row size L. The ring changes retention growth and memory bounds, not rendering architecture.

## Sustained bounded-retention workloads

Both runs used the existing opt-in `TestAuditBoundedRetentionWorkload`, deterministic 160-byte events with multiline records, 100 generated events/s for 60 seconds, a 16 MiB payload budget, a 500-slot producer channel, and the existing heap/slow-append watchdogs. Bounded mode does not stop at the 2,000-history guard. No watchdog fired.

| Ring capacity | Generated / processed | Retained | Evicted | Rejected | Sequence window | Max queue / pending | Allocated during run | GC cycles | Peak sampled Go heap | Live Go heap after GC | Max AppendLog |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 256 | 6,000 / 6,000 in 60.02 s (~100/s) | 256 | 5,744 | 0 | 5,745–6,000 | 2 / 0 | 2.865 GB | 1,199 | 5.06 MB | 2.48 MB | 13.95 ms |
| 2,000 (default) | 6,000 / 6,000 in 60.01 s (~100/s) | 2,000 | 4,000 | 0 | 4,001–6,000 | 9 / 0 | 18.369 GB | 5,114 | 7.79 MB | 3.39 MB | 34.76 ms |

Both runs reported 6,000 attempted, generated, sent, received, and processed; zero unsent and dropped events; and two goroutines after completion. For the default-capacity run, retained payload summed to 345,372 bytes of the 16 MiB allowance. The 256-entry run retained 44,186 payload bytes. Maximum message-to-processing lag was 24.46 ms at capacity 256 and 94.84 ms at capacity 2,000; this is the harness's generator-to-processor delay, not keyboard latency. Maximum `View()` time was 6.65 ms and 5.06 ms, respectively.

The 2,000-entry default therefore wrapped 4,000 times while retaining exactly the most recent 2,000 sequence IDs. Its live heap remained in the low-megabyte range, while cumulative allocation and GC activity were still high because every append reformats the entire retained history. `go tool pprof -top -inuse_space` on the post-GC default-capacity heap profile reported 6,303 kB sampled in-use; runtime/test allocations were prominent. Treat `runtime.MemStats` sampled heap and pprof in-use figures as process-level Go heap estimates, not RSS. Raw test output and profiles are under `raw/bounded-workload-100*.txt` and `raw/workload-profile-{001,002}/`.

## Profiling and remaining costs

The bounded default-capacity run produced heap and goroutine profiles. Official pprof analysis is preserved in `raw/heap-profile-cap2000.txt` and `raw/goroutine-profile-cap2000.txt`. At profile capture there were two goroutines; no workload goroutine remained. The heap profile's sampled total was approximately 6.3 MiB and included Go test/runtime allocations, so it is not a precise retained-log-only measurement.

The test's `allocated_bytes` remained 18.37 GB over 6,000 events at default capacity, with 5,114 GC cycles. A bounded live set does not imply low allocation churn. Reformatting all 2,000 retained entries on each arrival remains the main follow-on performance concern. Snapshot creation also copies retained metadata maps when queries request history, trading bounded independent snapshots for temporary memory proportional to the requested snapshot.

The budget bounds logical text payload only. Total memory also includes ring slots, map allocations, string backing storage, styled viewport text, and Bubble Tea/viewport state. String subslices could retain backing storage larger than their logical length. We did not measure RSS, terminal paint latency, Docker ingestion, or concurrency under a real TUI session in this optimization. No collector, Docker, AI response, or persistence behavior was changed, and no claim is made that the Docker TUI freeze is resolved.

## Reproduction commands

Run from the repository root in PowerShell:

```powershell
$env:GOCACHE = (Resolve-Path docs/performance-audit/optimization-01/raw/go-cache).Path
$env:GOPROXY = 'off'; $env:GOTOOLCHAIN = 'local'
go test ./internal/tui/components -run '^TestLogRetention|^TestRenderLogsOutputEquivalent$' -count=1 -v
go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditHistory$' -benchtime=200ms -count=3 -benchmem
go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditHistory/AppendWrapped/(100|500|1000|2000)$' -benchtime=200ms -count=3 -benchmem
$env:AUDIT_BOUNDED_RUN = '1'; $env:AUDIT_RATE = '100'; $env:AUDIT_SECONDS = '60'; $env:AUDIT_BURST = '1'
$env:AUDIT_RETENTION_CAPACITY = '2000'; $env:AUDIT_RETENTION_BYTES = '16777216'
New-Item -ItemType Directory docs/performance-audit/optimization-02/raw/workload-profile-repro | Out-Null
$env:AUDIT_PROFILE_DIR = (Resolve-Path docs/performance-audit/optimization-02/raw/workload-profile-repro).Path
go test ./internal/tui/components -run '^TestAuditBoundedRetentionWorkload$' -count=1 -v -timeout=75s
go tool pprof -top -inuse_space "$env:AUDIT_PROFILE_DIR/workload-heap.pprof"
go test ./...
go vet ./...
go build -o docs/performance-audit/optimization-02/raw/argus-optimization-02-repro.exe .
```

For a smaller ring soak, set `AUDIT_RETENTION_CAPACITY='256'` and choose a different new, empty profile output directory. Raw outputs from this investigation are under `docs/performance-audit/optimization-02/raw/`; previous Optimization 01 reports and results were preserved.
