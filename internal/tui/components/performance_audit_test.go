package components

import (
	"context"
	"encoding/json"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/internal/perfaudit"
	"github.com/vishnuprasad2004/argus/internal/types"
	"os"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"
)

var auditSink string

func fixture(n int) []types.LogEntry {
	g := perfaudit.New(perfaudit.Config{Seed: 42, Size: 160, MultilineEvery: 10})
	a := make([]types.LogEntry, n)
	for i := range a {
		a[i] = g.Event(i)
	}
	return a
}

func benchmarkLogViewer(b *testing.B, entries []types.LogEntry, count int) LogViewer {
	b.Helper()
	viewer, err := NewLogViewerWithRetention(100, 24, LogRetentionConfig{
		MaxEntries:      count + 1,
		MaxPayloadBytes: DefaultLogPayloadBudget,
	})
	if err != nil {
		b.Fatal(err)
	}
	for _, entry := range entries[:count] {
		viewer.AppendLog(entry)
	}
	viewer.Refresh()
	return viewer
}

func trimBenchmarkLogViewer(viewer *LogViewer, count int) {
	for viewer.count > count {
		tail := (viewer.head + viewer.count - 1) % len(viewer.logs)
		entry := &viewer.logs[tail]
		viewer.retainedPayloadBytes -= entry.payloadBytes
		*entry = retainedLog{}
		viewer.count--
	}
}

// Direct seeding isolates one existing operation at a fixed history size.
func BenchmarkAuditHistory(b *testing.B) {
	for _, n := range []int{100, 500, 1000, 2000} {
		entries := fixture(n + 1)
		b.Run(fmt.Sprintf("Render/%d", n), func(b *testing.B) {
			l := benchmarkLogViewer(b, entries, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				auditSink = l.renderLogs()
			}
		})
		b.Run(fmt.Sprintf("Append/%d", n), func(b *testing.B) {
			l := benchmarkLogViewer(b, entries, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				trimBenchmarkLogViewer(&l, n)
				l.AppendLog(entries[n])
			}
		})
		b.Run(fmt.Sprintf("AppendAndRefresh/%d", n), func(b *testing.B) {
			l := benchmarkLogViewer(b, entries, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				trimBenchmarkLogViewer(&l, n)
				l.AppendLog(entries[n])
				l.Refresh()
			}
		})
		b.Run(fmt.Sprintf("AppendWrapped/%d", n), func(b *testing.B) {
			l, err := NewLogViewerWithRetention(100, 24, LogRetentionConfig{
				MaxEntries:      n,
				MaxPayloadBytes: DefaultLogPayloadBudget,
			})
			if err != nil {
				b.Fatal(err)
			}
			for _, entry := range entries[:n] {
				l.AppendLog(entry)
			}
			l.Refresh()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				l.AppendLog(entries[n])
				l.Refresh()
			}
		})
		b.Run(fmt.Sprintf("View/%d", n), func(b *testing.B) {
			l := benchmarkLogViewer(b, entries, n)
			l.viewport.SetContent(l.renderLogs())
			l.viewport.GotoBottom()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				auditSink = l.View()
			}
		})
	}
}

// Experimental structures only: no production integration.
func BenchmarkAuditRetention(b *testing.B) {
	e := fixture(1)[0]
	b.Run("BoundedSlice1024", func(b *testing.B) {
		a := make([]types.LogEntry, 0, 1024)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if len(a) == cap(a) {
				copy(a, a[1:])
				a = a[:len(a)-1]
			}
			a = append(a, e)
		}
		runtime.KeepAlive(a)
	})
	b.Run("Ring1024", func(b *testing.B) {
		a := make([]types.LogEntry, 1024)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			a[i%len(a)] = e
		}
		runtime.KeepAlive(a)
	})
}
func TestAuditScrolling(t *testing.T) {
	a := fixture(110)
	l := NewLogViewer(100, 10)
	for _, e := range a[:100] {
		l.AppendLog(e)
	}
	l.Refresh()
	l.Update(tea.KeyMsg{Type: tea.KeyUp})
	offset := l.viewport.YOffset
	l.AppendLog(a[100])
	l.Refresh()
	if l.following || l.viewport.YOffset != offset {
		t.Fatal("up anchor changed")
	}
	t.Logf("up pauses follow offset=%d retained=%d", offset, l.RetentionStats().Retained)
	l.EnableFollow()
	l.Update(tea.KeyMsg{Type: tea.KeyHome})
	offset = l.viewport.YOffset
	l.AppendLog(a[101])
	l.Refresh()
	t.Logf("home offset before=%d after=%d following=%v", offset, l.viewport.YOffset, l.following)
	if l.viewport.YOffset <= offset || !l.following {
		t.Fatal("expected home unmapped and follow still active")
	}
	l.EnableFollow()
	l.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	offset = l.viewport.YOffset
	l.AppendLog(a[102])
	l.Refresh()
	t.Logf("ctrl+u offset before=%d after=%d following=%v", offset, l.viewport.YOffset, l.following)
	if l.viewport.YOffset <= offset || !l.following {
		t.Fatal("expected ctrl+u snap-back")
	}
}
func envInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, e := strconv.Atoi(v)
	if e != nil || n < 0 {
		panic(key + " must be nonnegative")
	}
	return n
}

func meanNS(total int64, count int) float64 {
	if count == 0 {
		return 0
	}
	return float64(total) / float64(count)
}

type auditEnvelope struct {
	e   types.LogEntry
	due time.Time
}
type auditCounts struct {
	Attempted, Generated, Sent, Received, Processed, Retained, ViewCalls, VisibleOccurrences, Dropped, Unsent, Queued, MaxQueue int
	Refreshes                                                                                                                   int
	SendWaitNS, RefreshLatencyNS, KeyInputLatencyNS                                                                             int64
}

// Opt-in, bounded direct component workload. No terminal or Bubble Tea scheduler.
func TestAuditWorkload(t *testing.T) {
	if os.Getenv("AUDIT_RUN") != "1" {
		t.Skip("opt-in bounded audit")
	}
	runAuditWorkload(t, os.Getenv("AUDIT_BOUNDED") == "1")
}

func TestAuditBoundedRetentionWorkload(t *testing.T) {
	if os.Getenv("AUDIT_BOUNDED_RUN") != "1" {
		t.Skip("opt-in sustained bounded-retention audit")
	}
	runAuditWorkload(t, true)
}

func runAuditWorkload(t *testing.T, bounded bool) {
	rate, seconds := envInt("AUDIT_RATE", 10), envInt("AUDIT_SECONDS", 60)
	count := envInt("AUDIT_COUNT", rate*seconds)
	burst := max(1, envInt("AUDIT_BURST", 1))
	maxMode := os.Getenv("AUDIT_MAX") == "1"
	limit := envInt("AUDIT_HISTORY_LIMIT", 2000)
	capacity := envInt("AUDIT_RETENTION_CAPACITY", DefaultLogCapacity)
	if bounded {
		capacity = envInt("AUDIT_RETENTION_CAPACITY", 256)
	}
	refreshInterval := time.Duration(envInt("AUDIT_REFRESH_MS", 50)) * time.Millisecond
	viewer, err := NewLogViewerWithRetention(100, 24, LogRetentionConfig{
		MaxEntries: capacity, MaxPayloadBytes: envInt("AUDIT_RETENTION_BYTES", DefaultLogPayloadBudget),
		RefreshInterval: refreshInterval,
	})
	if err != nil {
		t.Fatal(err)
	}
	slow := time.Duration(envInt("AUDIT_SLOW_MS", 250)) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	ch := make(chan auditEnvelope, 500)
	done := make(chan auditCounts, 1)
	start := time.Now()
	before := runtime.NumGoroutine()
	var mem0 runtime.MemStats
	runtime.ReadMemStats(&mem0)
	go func() {
		c := auditCounts{}
		g := perfaudit.New(perfaudit.Config{Seed: int64(envInt("AUDIT_SEED", 42)), Size: envInt("AUDIT_SIZE", 160), MultilineEvery: envInt("AUDIT_MULTILINE", 10)})
		defer func() { close(ch); done <- c }()
		for i := 0; i < count; i++ {
			due := start
			if !maxMode && rate > 0 {
				due = start.Add(time.Duration((i/burst)*burst) * time.Second / time.Duration(rate))
				if d := time.Until(due); d > 0 {
					timer := time.NewTimer(d)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			default:
			}
			c.Attempted++
			e := g.Event(i)
			c.Generated++
			a := time.Now()
			select {
			case ch <- auditEnvelope{e, due}:
				c.Sent++
				c.SendWaitNS += time.Since(a).Nanoseconds()
				c.MaxQueue = max(c.MaxQueue, len(ch))
			case <-ctx.Done():
				c.Unsent++
				return
			}
		}
		if !maxMode {
			<-ctx.Done()
		}
	}()
	received, processed, views, visible := 0, 0, 0, 0
	var maxAppend, maxView, maxLatency time.Duration
	reason := "duration/count"
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	peakHeap := uint64(0)
	maxG := before
	refreshEveryAppend := os.Getenv("AUDIT_REFRESH_EVERY_APPEND") == "1"
	refreshCount := 0
	refreshLatencyNS := int64(0)
	appendLatencyNS := int64(0)
	keyInputLatencyNS := int64(0)
	renderedEntries := 0
	var maxRefreshLatency, maxKeyInputLatency time.Duration
	var refreshTicker *time.Ticker
	var refreshTicks <-chan time.Time
	if refreshInterval > 0 && !refreshEveryAppend {
		refreshTicker = time.NewTicker(refreshInterval)
		refreshTicks = refreshTicker.C
		defer refreshTicker.Stop()
	}
	refresh := func() {
		a := time.Now()
		if viewer.Refresh() {
			refreshCount++
			d := time.Since(a)
			refreshLatencyNS += d.Nanoseconds()
			maxRefreshLatency = max(maxRefreshLatency, d)
			renderedEntries += viewer.RetentionStats().Retained
		}
	}
	sample := func() {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		peakHeap = max(peakHeap, m.HeapAlloc)
		maxG = max(maxG, runtime.NumGoroutine())
		t.Logf("sample seconds=%.1f processed=%d queue=%d heap=%d allocated=%d gc=%d goroutines=%d", time.Since(start).Seconds(), processed, len(ch), m.HeapAlloc, m.TotalAlloc-mem0.TotalAlloc, m.NumGC-mem0.NumGC, runtime.NumGoroutine())
	}
loop:
	for {
		select {
		case item, ok := <-ch:
			if !ok {
				break loop
			}
			received++
			a := time.Now()
			viewer.AppendLog(item.e)
			appendDuration := time.Since(a)
			appendLatencyNS += appendDuration.Nanoseconds()
			maxAppend = max(maxAppend, appendDuration)
			processed++
			if refreshEveryAppend {
				refresh()
			}
			a = time.Now()
			view := viewer.View()
			maxView = max(maxView, time.Since(a))
			views++
			visible += strings.Count(view, "event=")
			maxLatency = max(maxLatency, time.Since(item.due))
			if processed%100 == 0 {
				a = time.Now()
				viewer.Update(tea.KeyMsg{Type: tea.KeyDown})
				d := time.Since(a)
				keyInputLatencyNS += d.Nanoseconds()
				maxKeyInputLatency = max(maxKeyInputLatency, d)
			}
			if (!bounded && viewer.RetentionStats().Retained >= limit) || appendDuration > slow {
				reason = "history/slow guard"
				cancel()
				break loop
			}
			if processed%100 == 0 {
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				peakHeap = max(peakHeap, m.HeapAlloc)
				if m.HeapAlloc > 256<<20 {
					reason = "heap guard"
					cancel()
					break loop
				}
			}
		case <-ticker.C:
			sample()
		case <-refreshTicks:
			refresh()
		case <-ctx.Done():
			break loop
		}
	}
	cancel()
	refresh() // flush a final partial interval after the producer stops.
	c := <-done
	c.Refreshes = refreshCount
	c.RefreshLatencyNS = refreshLatencyNS
	c.KeyInputLatencyNS = keyInputLatencyNS
	c.Received = received
	c.Processed = processed
	retentionStats := viewer.RetentionStats()
	c.Retained = retentionStats.Retained
	c.ViewCalls = views
	c.VisibleOccurrences = visible
	c.Queued = c.Sent - received
	sample()
	var preGC runtime.MemStats
	runtime.ReadMemStats(&preGC)
	runtime.GC()
	var postGC runtime.MemStats
	runtime.ReadMemStats(&postGC)
	if dir := os.Getenv("AUDIT_PROFILE_DIR"); dir != "" {
		f, e := os.Create(dir + "/workload-heap.pprof")
		if e != nil {
			t.Fatal(e)
		}
		pprof.WriteHeapProfile(f)
		f.Close()
		f, e = os.Create(dir + "/workload-goroutine.pprof")
		if e != nil {
			t.Fatal(e)
		}
		pprof.Lookup("goroutine").WriteTo(f, 0)
		f.Close()
		f, e = os.Create(dir + "/workload-allocs.pprof")
		if e != nil {
			t.Fatal(e)
		}
		pprof.Lookup("allocs").WriteTo(f, 0)
		f.Close()
	}
	runtime.KeepAlive(viewer)
	runtime.KeepAlive(ch)
	snapshot := viewer.Snapshot()
	firstSequence, lastSequence := uint64(0), uint64(0)
	if len(snapshot) > 0 {
		firstSequence = snapshot[0].SequenceID
		lastSequence = snapshot[len(snapshot)-1].SequenceID
	}
	data, _ := json.Marshal(map[string]any{"rate": rate, "seconds": seconds, "elapsed_s": time.Since(start).Seconds(), "processed_per_sec": float64(processed) / time.Since(start).Seconds(), "refresh_interval_ms": refreshInterval.Milliseconds(), "refresh_every_append": refreshEveryAppend, "content_rebuilds": refreshCount, "rendered_entry_occurrences": renderedEntries, "max_refresh_ms": float64(maxRefreshLatency) / 1e6, "mean_refresh_ms": meanNS(refreshLatencyNS, refreshCount) / 1e6, "max_simulated_key_update_ms": float64(maxKeyInputLatency) / 1e6, "mean_simulated_key_update_ms": meanNS(keyInputLatencyNS, processed/100) / 1e6, "reason": reason, "counts": c, "retention_stats": retentionStats, "retained_first_sequence": firstSequence, "retained_last_sequence": lastSequence, "max_append_ms": float64(maxAppend) / 1e6, "mean_append_ms": meanNS(appendLatencyNS, processed) / 1e6, "max_view_ms": float64(maxView) / 1e6, "max_due_to_view_ms": float64(maxLatency) / 1e6, "peak_sampled_heap": peakHeap, "live_heap_after_gc": postGC.HeapAlloc, "allocated_bytes": preGC.TotalAlloc - mem0.TotalAlloc, "gc_cycles": preGC.NumGC - mem0.NumGC, "goroutines_before": before, "max_goroutines": maxG, "goroutines_after": runtime.NumGoroutine()})
	t.Log("AUDIT_RESULT " + string(data))
	if c.Generated != c.Sent+c.Unsent || c.Sent != received+c.Queued || processed != received {
		t.Fatal("accounting mismatch")
	}
	if bounded && retentionStats.Received > uint64(retentionStats.MaxEntries) && retentionStats.Evicted == 0 {
		t.Fatalf("bounded workload did not wrap retention capacity: %+v", retentionStats)
	}
}
