# Investigation checkpoint

Status: investigation finished within the available permissions; ten final reports saved. No production optimizations implemented. See 00-EXECUTIVE-SUMMARY.md and 09-INVESTIGATION-LOG.md.

Baseline remains 0af599aa45daa905a1d3bf0d6ffdcba470029fd9; tracked production files unchanged. Root build succeeded. Screen/parser/channel tests and profiling executed; components execution and full matrix blocked by Application Control, Docker inaccessible, race unavailable. No freeze reproduced in permitted real PTY process-source fallback. Highest completed actual workload: 1000 short events over about 17 seconds (~59 observed/s). Completed fresh low-rate five-minute soak: 300 contiguous events. Initial pause-interrupted 153-event soak remains separately recorded.

Confirmed bottleneck: per-arrival full-history render with repeated immutable-string copying plus unbounded retention. First proposed optimization: builder-based linear reconstruction, then reviewed count/byte retention and refresh policy. AI duplicate/key conflicts locally reproduced; provider behavior not validated. One accidental PTY query submission showed unavailable fallback; request/billing status unknown, documented in reports.

All investigation-owned TUI, producers and samplers stopped. No containers created. Root temporary session log archived under raw/. Raw outputs/profiles ignored; generated cache removed; binaries and large trace compressed and verified. Nothing committed or pushed. Follow-up implementation requires user review of 08-DECISION-REVIEW.md. Remaining integration experiments require an ordinarily permitted Docker/tool environment; do not bypass existing restrictions.
