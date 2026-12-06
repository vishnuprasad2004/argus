# End-to-end benchmarks and component comparisons

## Environment and gate

Windows amd64; Go 1.27.3; Intel Core i5-13420H, 12 logical CPUs; 16 GiB RAM (prior inventory). Current commit: `0af599aa45daa905a1d3bf0d6ffdcba470029fd9`. Root build passed. Docker CLI 29.9.2 could not connect to the daemon named pipe, so there are **no Docker end-to-end measurements**. Tester HTTP was reachable, but its automatic load mode was active; controls were not changed.

The single read-only tester snapshot at `raw/tester-readonly-snapshot-001.json` recorded 33,411 cumulative `log_lines_total` across 52 label series. A single counter sample has no time delta, and therefore yields no logs/sec. The tester status reported `mode=auto`, `target_vus=44`, `last_applied_vus=44`, and `active_overrides=[]`. VUs are not logs/sec.

## Deterministic component matrix

These are headless `LogViewer` component tests, not Docker collection, Bubble Tea scheduling, PTY input, or terminal paint. Target rates are generator requests. Actual processed throughput is calculated from processed count / elapsed and is descriptive, since rendering backpressure alters producer progress. The synthetic harness has a 500-event queue and stops on its history/slow guard.

| Requested generator rate | Duration / outcome | Generated | Processed | Queue at end / max | Max observed append | Max single view | Allocated | Notes |
|---:|---|---:|---:|---:|---:|---:|---:|---|
| 0/s | 30.0 s | 0 | 0 | 0 / 0 | 0 ms | 0 ms | 17 KB | Idle baseline |
| 10/s | 60.0 s | 600 | 600 | 0 / 1 | 104.1 ms | 9.7 ms | 8.04 GB | ~10.0 processed/s; 2,179 GC cycles |
| 50/s | 60.2 s | 1,966 | 1,466 | 499 / 500 | 149.8 ms | 15.8 ms | 111.0 GB | ~24.4 processed/s; one unsent, no declared drop; send blocked 27.85 s cumulative |
| 100/s | 23.1 s, safety stop | 1,462 | 961 | 500 / 500 | 339.7 ms | 12.3 ms | 31.98 GB | ~41.6 processed/s; 13.47 s maximum accumulated view delay; stopped by `history/slow guard` |
| 500/s | Not run | — | — | — | — | — | — | Escalation stopped after prior safety guard |
| 1,000/s | Not run | — | — | — | — | — | — | Escalation stopped after prior safety guard |
| 5,000/s | Not run | — | — | — | — | — | — | Escalation stopped after prior safety guard |

“Allocated” is cumulative Go allocation reported by the test process, not resident memory. Peak sampled Go heap ranged 6.3–8.0 MB in the 10–100/s runs; after-GC live heap was 2.6–3.1 MB. These samples omit Go test process/runtime overhead and are not RSS. At 50/s, counters explicitly show the 500-event queue remained full at the end; the test completed its time window with queued work. A passing test exit code does not mean the requested rate was sustained or the queue drained.

### Other bounded component runs

- Burst test: 100 events in a five-second window, all 100 generated, sent, received and processed; max queue 99; no unsent or queued remainder. Peak sampled heap 9.2 MB; maximum single view 1.71 ms. This small burst does not model Docker or terminal I/O.
- Corrected scrolling characterization: Up pauses follow and preserves offset across an arrival; Home advanced offset by one and re-enabled following; Ctrl+U also advanced and re-enabled following. Exact output is `raw/scroll-characterization.json`. This confirms the tested keymap/route mismatch in the component setup, not a real terminal input delay measurement.
- Retention microbenchmark (three repeats): bounded slice 1,194–1,242 ns/op; ring 1.348–1.610 ns/op; both 0 B/op and 0 allocations/op. This is a narrow preallocated write microbenchmark; it excludes rendering, snapshots, ownership semantics, and correctness under navigation. It does not justify integrating a ring buffer by itself.

## Comparison to initial audit

The initial audit measured AppendLog history work at 100 / 500 / 1,000 / 2,000 entries as respectively 1.0–1.4 ms / 31.9–43.6 ms / 48.9–55.1 ms / 141.8–164.6 ms per benchmark operation, with allocation rising from ~1.2 MB to ~412.8 MB per operation. The new matrix is a separate sustained component workload and should not be numerically compared as though it were a Docker test. Its queue saturation and extreme aggregate allocation are consistent with the same growing-history mechanism.

Official pprof re-analysis of the original profile reports 146.86 MiB total allocation; `LogViewer.renderLogs` accounts for 91.38 MiB flat (62.22%) and 103.38 MiB cumulative (70.39%). This agrees with the initial parser analysis. Raw output: `raw/official-pprof.json` and `raw/official-pprof-bytes.json`.

## Reproduction commands

Run from repository root in PowerShell; the dedicated audit cache avoids the restricted default cache and `GOPROXY=off` prevents network dependency resolution:

```powershell
$env:GOCACHE = (Resolve-Path docs/performance-audit/docker-validation/raw/go-cache).Path
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
go test ./internal/tui/components -run '^TestAuditWorkload$' -count=1 -v -timeout=75s
# Set the finite workload before each invocation:
$env:AUDIT_RUN = '1'; $env:AUDIT_RATE = '10'; $env:AUDIT_SECONDS = '60'
go test ./internal/tui/components -run '^TestAuditWorkload$' -count=1 -v -timeout=75s
# Corrected scroll characterization:
go test ./internal/tui/screens -run '^TestAuditScrollCharacterization$' -count=1 -v
# Experimental retention microbenchmark:
go test ./internal/tui/components -run '^$' -bench '^BenchmarkAuditRetention$' -benchtime=500ms -count=3 -benchmem
# Official profile analysis:
go tool pprof -top -alloc_space docs/performance-audit/profiles/screen-alloc.pprof
```

Exact executed invocations, environment overrides, stdout, stderr, and exit codes are preserved as JSON in `raw/`. The matrix outputs are `raw/matrix-{idle,normal,moderate,elevated}.json`; status and skipped higher workloads are in `raw/matrix-status.json`.
