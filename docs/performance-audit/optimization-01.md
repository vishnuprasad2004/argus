# Optimization 01: Linearize log rendering

## Change

`LogViewer.renderLogs()` now writes each already-styled field and separator into a local `strings.Builder` and returns `Builder.String()`. Timestamp formatting, severity styling, sources, messages, newline placement, the empty-history message, and viewport ownership are unchanged. The builder is local and is not mutated after its string is returned.

Before the implementation change, `TestRenderLogsOutputEquivalent` was added and passed against the old renderer. It compares bytes with a test-only reference of the prior rendering loop for empty history and entries covering ERROR, WARN, INFO, DEBUG, an unknown level, multiline text, and a message already ending in a newline. The same test passes after the change. Existing component scroll behavior tests also pass.

No retention, collector, scheduling, AI, batching, or viewport behavior was changed.

## Complexity

For one render with N entries averaging L rendered bytes each, repeatedly concatenating immutable Go strings recopies the growing prefix: **O(N²L)** time and **O(N²L)** cumulative copied bytes. The builder appends the output once: **O(NL)** time and **O(NL)** output storage. Since the UI rebuilds after each append, across a session growing from 1 to N entries this changes the repeated formatting work from a cubic-like **O(N³L)** total to **O(N²L)** total. Retained log history and the viewport's full text remain unbounded; this change reduces copying but does not bound memory.

## Fixed-history benchmark comparison

Windows amd64, Go 1.27.3, Intel Core i5-13420H, 12 logical CPUs. Before and after runs use the existing `BenchmarkAuditHistory`, same deterministic fixture (seed 42, 160-byte target, every tenth event multiline), `-benchtime=200ms -count=3 -benchmem`, and the same GOCACHE/GOPROXY settings. Table values are medians across three runs. Time and allocation columns are per operation. View baseline values come from the existing pre-change raw run at `docs/performance-audit/raw/history-bench.txt`; its configuration matches. Raw Optimization 01 runs are in `docs/performance-audit/optimization-01/raw/`.

| History | Render before | Render after | Render speedup | Render B/op before → after | Append before | Append after | Append speedup | Append B/op before → after |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 100 | 0.806 ms | 0.435 ms | 1.9× | 1,185,877 → 162,451 | 1.011 ms | 0.459 ms | 2.2× | 1,216,581 → 172,229 |
| 500 | 13.001 ms | 2.059 ms | 6.3× | 27,370,185 → 898,615 | 13.106 ms | 2.241 ms | 5.8× | 27,492,927 → 916,097 |
| 1,000 | 35.683 ms | 3.529 ms | 10.1× | 105,487,849 → 1,674,402 | 36.348 ms | 4.053 ms | 9.0× | 105,713,114 → 1,700,517 |
| 2,000 | 117.785 ms | 7.543 ms | 15.6× | 412,344,948 → 3,512,610 | 104.382 ms | 8.338 ms | 12.5× | 412,793,960 → 3,561,266 |

At 2,000 entries, render allocation fell about **117×** (over 99%); AppendLog allocation fell about **116×**. AppendLog still includes slice growth, viewport work, and styling allocations. Timing gains grow with history size as expected for removing repeated prefix copies. The 100-entry improvement is smaller because fixed per-entry formatting and styling remain.

`View` is a control: this optimization does not change `View()` itself. After medians were 0.089 ms, 0.092 ms, 0.098 ms, and 0.093 ms at 100/500/1,000/2,000 entries, each at about 45 KB/op and 155 allocations/op. Pre-change timings were noisier (0.106/0.302/0.153/0.095 ms), while allocation counts were similarly about 45 KB/op. These numbers do not indicate a rendering change to viewport display cost.

## Bounded workload comparison

The existing headless component workload uses the same generator seed, 160-byte event target, multiline interval, 500-slot queue, and 2,000-entry history safety limit. The before values are from the Phase 2 component run; after values are preserved as `workload-after-{10,50,100}.txt`. These are component measurements, not Docker collection or PTY responsiveness.

| Requested rate | Result before | Result after | Allocated bytes before → after | GC cycles before → after | Queue before → after |
|---:|---|---|---:|---:|---|
| 10/s | 600 processed / 60.01 s (10.0/s) | 600 / 60.00 s (10.0/s) | 8.04 GB → 352.1 MB (22.8× lower) | 2,179 → 142 | max 1 → max 1; empty at end |
| 50/s | 1,466 processed / 60.17 s (24.4/s); 499 pending | 2,000 processed / 40.00 s (50.0/s); stopped at 2,000-history guard | 111.0 GB → 3.714 GB; per processed event 75.7 → 1.86 MB | 23,697 → 1,172 | max 500/full → max 2/empty |
| 100/s | 961 processed / 23.07 s (41.6/s); slow guard; 500 pending | 2,000 processed / 20.00 s (100.0/s); stopped at 2,000-history guard | 31.98 GB → 3.709 GB; per processed event 33.3 → 1.85 MB | 7,177 → 1,159 | max 500/full → max 2/empty |

The 50/s and 100/s after runs did not complete 60 seconds: the existing harness deliberately stops at its 2,000 retained-entry guard. The old 50/s run ended at the time limit with a saturated queue; the new run processed 2,000 events in 40 seconds and drained the queue. At 100/s the old run hit the slow-history guard before reaching 2,000 processed events; the new run reached the history guard with no backlog. No events were reported as dropped in the after runs. Throughput here means component `Processed / elapsed`; it is not a Docker collector rate. Cumulative allocation per event normalizes the unequal event counts and shows the improvement without claiming equal run lengths.

## Allocation profile

Before and after profiles used the same existing `BenchmarkAuditHistory/Render/2000` benchmark for two iterations, `-memprofile`, and official `go tool pprof -top -alloc_space` analysis.

- Before: 1,162.64 MB total sampled allocation; `LogViewer.renderLogs` accounted for 1,142.57 MB flat (98.27%) and 1,148.07 MB cumulative (98.75%).
- After: 23,586 kB total sampled allocation; the profile's largest named site was `strings.(*Builder).WriteString` at 9,179 kB (38.92%). The old repeated-concatenation method no longer appears as the dominant site.
- The benchmark's direct `B/op` result is the more reliable per-operation comparison; profile totals include test/runtime startup and sampling. Profiles and full reports: `render-before.pprof`, `render-after.pprof`, `profile-before-analysis.txt`, and `profile-after-analysis.txt`.

The remaining allocations come from style rendering, level formatting, viewport/ANSI processing, and Go/runtime setup. The optimization does not remove those costs.

## Validation

- `TestRenderLogsOutputEquivalent`: passed before and after implementation.
- `go test ./...`: passed, including existing component and screen tests.
- `go vet ./...`: passed with no diagnostics.
- `go build -o docs/performance-audit/optimization-01/raw/argus-optimization-01.exe .`: passed.
- Fixed-history Render/Append benchmarks at 100, 500, 1,000, and 2,000 entries: three repeats before and after, passed.
- Fixed-history View benchmark at all four sizes: three repeats after; pre-change comparison uses the preserved initial audit benchmark.
- Existing 10/50/100 events/s workload tests: passed with outcomes and history-guard stops described above.

Exact command output is in `optimization-01/raw/`. Useful reproduction commands from the repository root:

```powershell
$env:GOCACHE = (Resolve-Path docs/performance-audit/optimization-01/raw/go-cache).Path
$env:GOPROXY = 'off'; $env:GOTOOLCHAIN = 'local'
go test ./internal/tui/components -run '^TestRenderLogsOutputEquivalent$' -count=1 -v
go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditHistory/(Render|Append|View)/(100|500|1000|2000)$' -benchtime=200ms -count=3 -benchmem
$env:AUDIT_RUN = '1'; $env:AUDIT_SECONDS = '60'; $env:AUDIT_RATE = '50'; $env:AUDIT_BURST = '1'
go test ./internal/tui/components -run '^TestAuditWorkload$' -count=1 -v -timeout=75s
go tool pprof -top -alloc_space docs/performance-audit/optimization-01/raw/render-after.pprof
go test ./...
go vet ./...
go build -o docs/performance-audit/optimization-01/raw/argus-optimization-01.exe .
```

## Remaining bottlenecks and limitations

The full log history is still retained and reconstructed for each arriving event. That repeated work is now linear per rebuild, but a long session still incurs increasing work and memory, and the viewport continues to receive a complete history string. Styling and viewport wrapping remain per-entry costs. The benchmark is headless: it does not include Docker ingestion, Bubble Tea event scheduling under Docker load, or a real terminal's paint/flush latency. The Docker collector and previously reported actual TUI freeze were not tested here, so this optimization must not be described as resolving that freeze. Retention policy and further rendering/pipeline changes remain separate decisions.

## Implementation in brief

Go strings are immutable, so `out += nextLine` creates a new string and copies all existing bytes on every loop iteration. `strings.Builder` owns a growable byte buffer: each field is appended to that buffer, then `String()` exposes the completed result once. The formatted pieces and their order stay the same, while old prefixes are no longer recopied for every log row.
