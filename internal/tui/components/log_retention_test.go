package components

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/internal/types"
)

func retentionTestEntry(id int, message string) types.LogEntry {
	return types.LogEntry{
		Timestamp: time.Unix(int64(id), 0).UTC(),
		Level:     "INFO",
		Source:    fmt.Sprintf("source-%d", id),
		Message:   message,
		Metadata:  map[string]string{"id": fmt.Sprint(id)},
	}
}

func retentionViewer(t *testing.T, capacity, budget int) LogViewer {
	t.Helper()
	viewer, err := NewLogViewerWithRetention(100, 3, LogRetentionConfig{
		MaxEntries:      capacity,
		MaxPayloadBytes: budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	return viewer
}

func TestDefaultLogRetentionLimits(t *testing.T) {
	viewer := NewLogViewer(100, 24)
	stats := viewer.RetentionStats()
	if stats.MaxEntries != 2000 || stats.MaxPayloadBytes != 16<<20 {
		t.Fatalf("unexpected default retention limits: %+v", stats)
	}
	if viewer.refreshInterval != DefaultLogRefreshInterval {
		t.Fatalf("default refresh interval = %s, want %s", viewer.refreshInterval, DefaultLogRefreshInterval)
	}
}

func TestLogRetentionEmptyPartialFullAndWrapped(t *testing.T) {
	viewer := retentionViewer(t, 3, 1<<20)
	if snapshot := viewer.Snapshot(); len(snapshot) != 0 {
		t.Fatalf("empty snapshot has %d entries", len(snapshot))
	}
	for i := 1; i <= 2; i++ {
		viewer.AppendLog(retentionTestEntry(i, "message"))
	}
	for i := 3; i <= 4; i++ {
		viewer.AppendLog(retentionTestEntry(i, "message"))
	}

	wantIDs := []uint64{2, 3, 4}
	got := viewer.Snapshot()
	if len(got) != len(wantIDs) {
		t.Fatalf("snapshot length = %d, want %d", len(got), len(wantIDs))
	}
	for i, want := range wantIDs {
		if got[i].SequenceID != want {
			t.Errorf("snapshot[%d] sequence = %d, want %d", i, got[i].SequenceID, want)
		}
		at, ok := viewer.LogAt(i)
		if !ok || at.SequenceID != want || at.Entry.Message != "message" {
			t.Errorf("LogAt(%d) = %+v, %v; want sequence %d", i, at, ok, want)
		}
	}
	if _, ok := viewer.LogAt(-1); ok {
		t.Fatal("negative logical index unexpectedly succeeded")
	}
	if _, ok := viewer.LogAt(3); ok {
		t.Fatal("out-of-range logical index unexpectedly succeeded")
	}

	stats := viewer.RetentionStats()
	if stats.Received != 4 || stats.Retained != 3 || stats.Evicted != 1 || stats.Rejected != 0 {
		t.Fatalf("unexpected retention stats: %+v", stats)
	}
}

func TestLogRetentionSnapshotIsolation(t *testing.T) {
	viewer := retentionViewer(t, 2, 1<<20)
	viewer.AppendLog(retentionTestEntry(1, "original"))

	snapshot := viewer.Snapshot()
	snapshot[0].Entry.Message = "changed"
	snapshot[0].Entry.Metadata["id"] = "changed"
	logs := viewer.Logs()
	logs[0].Message = "changed again"
	logs[0].Metadata["id"] = "changed again"

	current, ok := viewer.LogAt(0)
	if !ok || current.Entry.Message != "original" || current.Entry.Metadata["id"] != "1" {
		t.Fatalf("consumer mutation changed retained entry: %+v", current)
	}
}

func TestLogRetentionSnapshotSurvivesLaterEviction(t *testing.T) {
	viewer := retentionViewer(t, 2, 1<<20)
	viewer.AppendLog(retentionTestEntry(1, "snapshot"))
	snapshot := viewer.Snapshot()

	viewer.AppendLog(retentionTestEntry(2, "second"))
	viewer.AppendLog(retentionTestEntry(3, "third"))
	if len(snapshot) != 1 || snapshot[0].SequenceID != 1 || snapshot[0].Entry.Message != "snapshot" {
		t.Fatalf("later ring eviction changed consumer snapshot: %+v", snapshot)
	}
}

func TestLogRetentionCopiesInputMetadataAndClearsEvictedSlots(t *testing.T) {
	viewer := retentionViewer(t, 3, 100)
	entry := types.LogEntry{Message: "abc", Metadata: map[string]string{"key": "before"}}
	viewer.AppendLog(entry)
	entry.Metadata["key"] = "after"
	if got := viewer.Logs()[0].Metadata["key"]; got != "before" {
		t.Fatalf("input metadata mutation changed stored entry: %q", got)
	}

	bounded := retentionViewer(t, 3, 3)
	bounded.AppendLog(types.LogEntry{Message: "abc"})
	bounded.AppendLog(types.LogEntry{Message: "xyz"})
	if bounded.logs[0].record.Entry.Message != "" || bounded.logs[0].record.Entry.Metadata != nil {
		t.Fatalf("evicted ring slot still holds references: %+v", bounded.logs[0])
	}
}

func TestLogRetentionInvalidCapacities(t *testing.T) {
	for _, cfg := range []LogRetentionConfig{
		{MaxEntries: 0, MaxPayloadBytes: 1},
		{MaxEntries: -1, MaxPayloadBytes: 1},
		{MaxEntries: 1, MaxPayloadBytes: 0},
		{MaxEntries: 1, MaxPayloadBytes: -1},
		{MaxEntries: 1, MaxPayloadBytes: 1, RefreshInterval: -time.Millisecond},
	} {
		if _, err := NewLogViewerWithRetention(80, 20, cfg); err == nil {
			t.Errorf("config %+v unexpectedly accepted", cfg)
		}
	}
}

func TestLogRetentionByteLimitEvictsFIFO(t *testing.T) {
	viewer := retentionViewer(t, 10, 10)
	viewer.AppendLog(types.LogEntry{Level: "I", Message: "12345"}) // 6 payload bytes
	viewer.AppendLog(types.LogEntry{Level: "I", Message: "abcde"}) // evicts first

	snapshot := viewer.Snapshot()
	if len(snapshot) != 1 || snapshot[0].SequenceID != 2 || snapshot[0].Entry.Message != "abcde" {
		t.Fatalf("byte budget did not evict oldest entry: %+v", snapshot)
	}
	stats := viewer.RetentionStats()
	if stats.RetainedPayloadBytes != 6 || stats.Evicted != 1 || stats.Rejected != 0 {
		t.Fatalf("unexpected byte-accounting stats: %+v", stats)
	}
}

func TestLogRetentionRejectsOversizedEntryWithoutEvicting(t *testing.T) {
	viewer := retentionViewer(t, 3, 5)
	viewer.AppendLog(types.LogEntry{Level: "I", Message: "1234"})  // exact budget
	viewer.AppendLog(types.LogEntry{Level: "I", Message: "12345"}) // oversized

	snapshot := viewer.Snapshot()
	if len(snapshot) != 1 || snapshot[0].SequenceID != 1 {
		t.Fatalf("oversized entry changed existing history: %+v", snapshot)
	}
	viewer.AppendLog(types.LogEntry{Level: "I", Message: "x"})
	snapshot = viewer.Snapshot()
	if len(snapshot) != 1 || snapshot[0].SequenceID != 3 {
		t.Fatalf("sequence IDs did not account for rejected event: %+v", snapshot)
	}
	stats := viewer.RetentionStats()
	if stats.Received != 3 || stats.Retained != 1 || stats.Evicted != 1 || stats.Rejected != 1 {
		t.Fatalf("unexpected oversized-entry stats: %+v", stats)
	}
}

func TestLogRetentionInstancesAreIndependent(t *testing.T) {
	first := retentionViewer(t, 1, 100)
	second := retentionViewer(t, 2, 100)
	first.AppendLog(retentionTestEntry(1, "first"))
	first.AppendLog(retentionTestEntry(2, "replacement"))
	second.AppendLog(retentionTestEntry(1, "second"))

	if got := first.Snapshot(); len(got) != 1 || got[0].Entry.Message != "replacement" || got[0].SequenceID != 2 {
		t.Fatalf("first viewer state incorrect: %+v", got)
	}
	if got := second.Snapshot(); len(got) != 1 || got[0].Entry.Message != "second" || got[0].SequenceID != 1 {
		t.Fatalf("second viewer state affected by first: %+v", got)
	}
	if first.RetentionStats().Evicted != 1 || second.RetentionStats().Evicted != 0 {
		t.Fatal("viewer counters are not independent")
	}
}

func TestPausedScrollAnchorSurvivesEvictionWhenRetained(t *testing.T) {
	viewer := retentionViewer(t, 4, 1<<20)
	for i := 1; i <= 4; i++ {
		viewer.AppendLog(retentionTestEntry(i, "line\ntrace"))
	}
	viewer.Refresh()
	// Entry 3 begins at physical line 4. Two arrivals evict entries 1 and 2,
	// while the displayed anchor remains retained.
	viewer.viewport.SetYOffset(5)
	viewer.Update(tea.KeyMsg{Type: tea.KeyUp})
	before := viewer.anchorAtDisplayed(viewer.viewport.YOffset)
	if before.sequenceID != 3 || before.lineOffset != 0 {
		t.Fatalf("unexpected pre-eviction anchor: %+v at offset %d", before, viewer.viewport.YOffset)
	}

	viewer.AppendLog(retentionTestEntry(5, "line\ntrace"))
	// Two entries can be evicted before the display is refreshed. The anchor
	// must still come from the displayed snapshot, then resolve against new data.
	viewer.AppendLog(retentionTestEntry(6, "line\ntrace"))
	viewer.Refresh()
	after := viewer.anchorAtDisplayed(viewer.viewport.YOffset)
	if after.sequenceID != 3 || after.lineOffset != 0 {
		t.Fatalf("paused anchor moved: before=%+v after=%+v offset=%d", before, after, viewer.viewport.YOffset)
	}
	if viewer.HistoryEvicted() {
		t.Fatal("history eviction was indicated while inspected event remained retained")
	}
}

func TestPausedScrollMovesToOldestAndIndicatesEvictedAnchor(t *testing.T) {
	viewer := retentionViewer(t, 3, 1<<20)
	for i := 1; i <= 3; i++ {
		viewer.AppendLog(retentionTestEntry(i, "line"))
	}
	viewer.Refresh()
	viewer.following = false
	viewer.viewport.SetYOffset(0)
	if anchor := viewer.anchorAtDisplayed(0); anchor.sequenceID != 1 {
		t.Fatalf("test setup did not anchor oldest event: %+v", anchor)
	}

	viewer.AppendLog(retentionTestEntry(4, "line"))
	viewer.AppendLog(retentionTestEntry(5, "line"))
	viewer.Refresh()
	anchor := viewer.anchorAtDisplayed(viewer.viewport.YOffset)
	if viewer.viewport.YOffset != 0 || anchor.sequenceID != 3 {
		t.Fatalf("evicted anchor did not move to oldest retained event: offset=%d anchor=%+v", viewer.viewport.YOffset, anchor)
	}
	if !viewer.HistoryEvicted() || !strings.Contains(viewer.View(), "older history evicted") {
		t.Fatal("evicted-history indicator not visible")
	}
}

func TestFollowModeRemainsAtLatestAfterWrap(t *testing.T) {
	viewer := retentionViewer(t, 2, 1<<20)
	for i := 1; i <= 4; i++ {
		viewer.AppendLog(retentionTestEntry(i, "line"))
	}
	viewer.Refresh()
	if !viewer.IsFollowing() || !viewer.viewport.AtBottom() {
		t.Fatal("viewer unexpectedly left follow mode")
	}
	snapshot := viewer.Snapshot()
	if len(snapshot) != 2 || snapshot[1].SequenceID != 4 {
		t.Fatalf("latest event not retained in follow mode: %+v", snapshot)
	}
}

func TestLogAppendDefersAndCoalescesContentRefresh(t *testing.T) {
	viewer := retentionViewer(t, 8, 1<<20)
	viewer.AppendLog(retentionTestEntry(1, "first"))
	viewer.AppendLog(retentionTestEntry(2, "second"))
	if !viewer.dirty {
		t.Fatal("append did not mark content dirty")
	}
	if !viewer.Refresh() || viewer.dirty {
		t.Fatalf("refresh did not rebuild latest content: dirty=%v", viewer.dirty)
	}
	if viewer.Refresh() {
		t.Fatal("clean content was reconstructed again")
	}
}

func TestScheduledRefreshIsSingleAndFlushesLatestContent(t *testing.T) {
	viewer, err := NewLogViewerWithRetention(100, 10, LogRetentionConfig{
		MaxEntries: 8, MaxPayloadBytes: 1 << 20, RefreshInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	viewer.AppendLog(retentionTestEntry(1, "first"))
	cmd := viewer.ScheduleRefresh(ctx)
	if cmd == nil || viewer.ScheduleRefresh(ctx) != nil {
		t.Fatal("dirty content did not maintain exactly one pending timer")
	}
	viewer.AppendLog(retentionTestEntry(2, "second"))
	msg := cmd()
	refresh, ok := msg.(LogRefreshMsg)
	if !ok || !viewer.HandleRefresh(refresh) {
		t.Fatalf("scheduled refresh was not accepted: %#v", msg)
	}
	if viewer.dirty {
		t.Fatal("timer did not flush coalesced content")
	}
	if viewer.HandleRefresh(refresh) {
		t.Fatal("duplicate refresh message was accepted")
	}
}

func TestScheduledRefreshStopsOnCancellation(t *testing.T) {
	viewer := retentionViewer(t, 8, 1<<20)
	viewer.AppendLog(retentionTestEntry(1, "pending"))
	ctx, cancel := context.WithCancel(context.Background())
	cmd := viewer.ScheduleRefresh(ctx)
	viewer.StopRefresh()
	cancel()
	if msg := cmd(); msg != nil {
		t.Fatalf("canceled timer emitted a message: %#v", msg)
	}
	if !viewer.dirty {
		t.Fatal("stopping screen refresh unexpectedly changed content state")
	}
}
