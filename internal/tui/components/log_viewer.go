package components

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/types"
)

type LogViewer struct {
	viewport             viewport.Model // bubbles viewport = scrollable panel
	logs                 []retainedLog
	head                 int
	count                int
	maxPayloadBytes      int
	retainedPayloadBytes int
	nextSequenceID       uint64
	received             uint64
	evicted              uint64
	rejected             uint64
	ready                bool // false until we know terminal size

	following         bool // true = auto-scroll on new logs
	newLogCount       int  // logs arrived while not following
	historyEvicted    bool
	dirty             bool
	refreshInterval   time.Duration
	refreshPending    bool
	refreshGeneration uint64
	refreshCancel     context.CancelFunc
	displayedRanges   []displayedLogRange
}

const (
	DefaultLogCapacity        = 2000
	DefaultLogPayloadBudget   = 16 << 20
	DefaultLogRefreshInterval = 50 * time.Millisecond
)

type LogRetentionConfig struct {
	MaxEntries      int
	MaxPayloadBytes int
	RefreshInterval time.Duration
}

type LogRecord struct {
	SequenceID uint64
	Entry      types.LogEntry
}

type LogRetentionStats struct {
	Received             uint64
	Retained             int
	Evicted              uint64
	Rejected             uint64
	RetainedPayloadBytes int
	MaxEntries           int
	MaxPayloadBytes      int
}

type retainedLog struct {
	record       LogRecord
	payloadBytes int
}

type displayedLogRange struct {
	sequenceID uint64
	lineStart  int
	lineCount  int
}

type scrollAnchor struct {
	sequenceID uint64
	lineOffset int
}

func NewLogViewer(width, height int) LogViewer {
	viewer, _ := NewLogViewerWithRetention(width, height, LogRetentionConfig{
		MaxEntries:      DefaultLogCapacity,
		MaxPayloadBytes: DefaultLogPayloadBudget,
		RefreshInterval: DefaultLogRefreshInterval,
	})
	return viewer
}

func NewLogViewerWithRetention(width, height int, config LogRetentionConfig) (LogViewer, error) {
	if config.MaxEntries <= 0 {
		return LogViewer{}, errors.New("log retention capacity must be positive")
	}
	if config.MaxPayloadBytes <= 0 {
		return LogViewer{}, errors.New("log retention payload budget must be positive")
	}
	if config.RefreshInterval < 0 {
		return LogViewer{}, errors.New("log refresh interval cannot be negative")
	}
	if config.RefreshInterval == 0 {
		config.RefreshInterval = DefaultLogRefreshInterval
	}
	vp := viewport.New(width, height)
	vp.SetContent("Loading logs...")
	return LogViewer{
		viewport:        vp,
		logs:            make([]retainedLog, config.MaxEntries),
		maxPayloadBytes: config.MaxPayloadBytes,
		refreshInterval: config.RefreshInterval,
		ready:           true,
		following:       true, // start in follow mode
	}, nil
}

// AppendLog retains a new log entry and marks the displayed content dirty.
func (l *LogViewer) AppendLog(entry types.LogEntry) {
	l.received++
	l.nextSequenceID++

	payloadBytes := logPayloadBytes(entry)
	if payloadBytes > l.maxPayloadBytes {
		l.rejected++
		return
	}
	entry = cloneLogEntry(entry)

	for l.count == len(l.logs) || payloadBytes > l.maxPayloadBytes-l.retainedPayloadBytes {
		l.evictOldest()
	}

	slot := (l.head + l.count) % len(l.logs)
	l.logs[slot] = retainedLog{
		record:       LogRecord{SequenceID: l.nextSequenceID, Entry: entry},
		payloadBytes: payloadBytes,
	}
	l.count++
	l.retainedPayloadBytes += payloadBytes
	l.dirty = true

	if l.following {
		l.newLogCount = 0 // reset counter when following
	} else {
		l.newLogCount++ // count what the user is missing
	}
}

// LogRefreshMsg is emitted by a scheduled refresh command. Its owner and
// generation are private so screens must validate it through the viewer.
type LogRefreshMsg struct {
	owner      *LogViewer
	generation uint64
}

// ScheduleRefresh returns one cancellable refresh command if dirty content has
// no refresh pending. The timer itself never touches viewport or viewer state.
func (l *LogViewer) ScheduleRefresh(ctx context.Context) tea.Cmd {
	if !l.dirty || l.refreshPending || ctx == nil || ctx.Err() != nil {
		return nil
	}

	l.refreshGeneration++
	generation := l.refreshGeneration
	owner := l
	interval := l.refreshInterval
	timerCtx, cancel := context.WithCancel(ctx)
	l.refreshPending = true
	l.refreshCancel = cancel
	return func() tea.Msg {
		defer cancel()
		timer := time.NewTimer(interval)
		defer timer.Stop()
		select {
		case <-timerCtx.Done():
			return nil
		case <-timer.C:
			return LogRefreshMsg{owner: owner, generation: generation}
		}
	}
}

// HandleRefresh accepts only the current viewer's outstanding timer message.
func (l *LogViewer) HandleRefresh(msg LogRefreshMsg) bool {
	if msg.owner != l || !l.refreshPending || msg.generation != l.refreshGeneration {
		return false
	}
	l.refreshPending = false
	l.refreshCancel = nil
	return l.Refresh()
}

// StopRefresh cancels and invalidates an outstanding refresh timer on screen exit.
func (l *LogViewer) StopRefresh() {
	l.refreshGeneration++
	l.refreshPending = false
	if l.refreshCancel != nil {
		l.refreshCancel()
		l.refreshCancel = nil
	}
}

// Refresh rebuilds viewport content only when accepted log data has changed.
func (l *LogViewer) Refresh() bool {
	if !l.dirty {
		return false
	}
	if l.refreshPending {
		l.StopRefresh()
	}
	anchor := scrollAnchor{}
	if !l.following {
		anchor = l.anchorAtDisplayed(l.viewport.YOffset)
	}

	l.viewport.SetContent(l.renderLogs())
	l.dirty = false
	if l.following {
		l.viewport.GotoBottom()
		l.newLogCount = 0
	} else if anchor.sequenceID == 0 {
		l.viewport.SetYOffset(0)
	} else if offset, ok := l.offsetForAnchor(anchor); ok {
		l.viewport.SetYOffset(offset)
	} else {
		l.viewport.SetYOffset(0)
		l.historyEvicted = true
	}
	return true
}

func (l *LogViewer) evictOldest() {
	if l.count == 0 {
		return
	}
	oldest := &l.logs[l.head]
	l.retainedPayloadBytes -= oldest.payloadBytes
	*oldest = retainedLog{}
	l.head = (l.head + 1) % len(l.logs)
	l.count--
	l.evicted++
}

func cloneLogEntry(entry types.LogEntry) types.LogEntry {
	if entry.Metadata != nil {
		metadata := make(map[string]string, len(entry.Metadata))
		for key, value := range entry.Metadata {
			metadata[key] = value
		}
		entry.Metadata = metadata
	}
	return entry
}

func logPayloadBytes(entry types.LogEntry) int {
	total := 0
	add := func(n int) {
		maxInt := int(^uint(0) >> 1)
		if n > maxInt-total {
			total = maxInt
			return
		}
		total += n
	}
	add(len(entry.Level))
	add(len(entry.Source))
	add(len(entry.Message))
	for key, value := range entry.Metadata {
		add(len(key))
		add(len(value))
	}
	return total
}

func (l *LogViewer) slotAt(index int) int {
	return (l.head + index) % len(l.logs)
}

func (l *LogViewer) LogAt(index int) (LogRecord, bool) {
	if index < 0 || index >= l.count {
		return LogRecord{}, false
	}
	record := l.logs[l.slotAt(index)].record
	record.Entry = cloneLogEntry(record.Entry)
	return record, true
}

func (l *LogViewer) Snapshot() []LogRecord { // used for performance testing and debugging
	snapshot := make([]LogRecord, l.count)
	for i := range snapshot {
		snapshot[i], _ = l.LogAt(i)
	}
	return snapshot
}

func (l *LogViewer) RetentionStats() LogRetentionStats {
	return LogRetentionStats{
		Received:             l.received,
		Retained:             l.count,
		Evicted:              l.evicted,
		Rejected:             l.rejected,
		RetainedPayloadBytes: l.retainedPayloadBytes,
		MaxEntries:           len(l.logs),
		MaxPayloadBytes:      l.maxPayloadBytes,
	}
}

func (l *LogViewer) HistoryEvicted() bool {
	return l.historyEvicted
}

func (l *LogViewer) anchorAtDisplayed(line int) scrollAnchor {
	if len(l.displayedRanges) == 0 {
		return scrollAnchor{}
	}
	if line < 0 {
		line = 0
	}
	var last scrollAnchor
	for _, displayed := range l.displayedRanges {
		last = scrollAnchor{sequenceID: displayed.sequenceID, lineOffset: max(0, displayed.lineCount-1)}
		if line < displayed.lineStart+displayed.lineCount {
			return scrollAnchor{sequenceID: displayed.sequenceID, lineOffset: max(0, line-displayed.lineStart)}
		}
	}
	return last
}

func (l *LogViewer) offsetForAnchor(anchor scrollAnchor) (int, bool) {
	for _, displayed := range l.displayedRanges {
		if displayed.sequenceID == anchor.sequenceID {
			lineOffset := min(anchor.lineOffset, max(0, displayed.lineCount-1))
			return displayed.lineStart + lineOffset, true
		}
	}
	return 0, false
}

// renderLogs turns []LogEntry into a styled string for the viewport
func (l *LogViewer) renderLogs() string {
	if l.count == 0 {
		return styles.Muted.Render("No logs yet...")
	}

	var out strings.Builder
	ranges := l.displayedRanges[:0]
	lineStart := 0
	for i := 0; i < l.count; i++ {
		retained := &l.logs[l.slotAt(i)]
		entry := retained.record.Entry
		// timestamp — always muted grey
		ts := styles.Muted.Render(entry.Timestamp.Format("15:04:05"))

		// level badge — colored by level
		level := styles.LogStyle(entry.Level).Render(fmt.Sprintf("%-5s", entry.Level))

		// source — muted
		if len(entry.Source) > 12 {
			entry.Source = entry.Source[:6] + "..." + entry.Source[len(entry.Source)-3:]
		}
		source := styles.Muted.Render(entry.Source)

		// message — colored by level
		msg := styles.LogStyle(entry.Level).Render(entry.Message)

		lineCount := strings.Count(ts, "\n") + strings.Count(level, "\n") +
			strings.Count(source, "\n") + strings.Count(msg, "\n") + 1
		ranges = append(ranges, displayedLogRange{
			sequenceID: retained.record.SequenceID,
			lineStart:  lineStart,
			lineCount:  lineCount,
		})
		lineStart += lineCount

		out.WriteString(ts)
		out.WriteString("  ")
		out.WriteString(level)
		out.WriteString("  ")
		out.WriteString(source)
		out.WriteString("  ")
		out.WriteString(msg)
		out.WriteByte('\n')
	}
	l.displayedRanges = ranges
	return out.String()
}

func (l *LogViewer) Update(msg tea.Msg) tea.Cmd {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		switch keyMsg.String() {
		case "up", "k", "pgup", "ctrl+b":
			l.following = false // user scrolled up — stop following
		case "end", "G":
			l.EnableFollow()
		}
	}

	var cmd tea.Cmd
	l.viewport, cmd = l.viewport.Update(msg)
	return cmd
}

func (l *LogViewer) View() string {
	pane := l.viewport.View()

	if !l.following && l.historyEvicted {
		indicator := styles.Brand.Render("  older history evicted")
		if l.newLogCount > 0 {
			indicator = styles.Brand.Render(fmt.Sprintf("  ↓ %d new log", l.newLogCount))
			if l.newLogCount > 1 {
				indicator += styles.Brand.Render("s")
			}
			indicator += styles.Muted.Render(" · older history evicted · f to follow")
		}
		return pane + "\n" + indicator
	}

	// show "↓ N new logs · press f to follow" when not following
	if !l.following && l.newLogCount > 0 {
		indicator := styles.Brand.Render(
			fmt.Sprintf("  ↓ %d new log", l.newLogCount))
		if l.newLogCount > 1 {
			indicator += styles.Brand.Render("s")
		}
		indicator += styles.Muted.Render(" · f to follow")
		return pane + "\n" + indicator
	}

	// show "FOLLOW" marker when following so user knows the mode
	if l.following {
		followBadge := styles.Muted.Render("  ↓ following")
		return pane + "\n" + followBadge
	}

	return pane
}

// Resize updates dimensions when terminal is resized
func (l *LogViewer) Resize(width, height int) {
	l.viewport.Width = width
	l.viewport.Height = height
}

// Logs returns current log snapshot — for passing to orchestrator
func (l *LogViewer) Logs() []types.LogEntry {
	snapshot := make([]types.LogEntry, l.count)
	for i := range snapshot {
		snapshot[i] = cloneLogEntry(l.logs[l.slotAt(i)].record.Entry)
	}
	return snapshot
}

// ToggleFollow switches follow mode on or off
// called when user presses f
func (l *LogViewer) ToggleFollow() {
	l.following = !l.following
	if l.following {
		// jumping back to bottom — reset counter
		l.newLogCount = 0
		l.historyEvicted = false
		l.viewport.GotoBottom()
	}
}

// EnableFollow turns follow on and jumps to bottom
// called when user presses End
func (l *LogViewer) EnableFollow() {
	l.following = true
	l.newLogCount = 0
	l.historyEvicted = false
	l.viewport.GotoBottom()
}

// IsFollowing returns current follow state
func (l *LogViewer) IsFollowing() bool { return l.following }

// NewLogCount returns how many logs arrived while not following
func (l *LogViewer) NewLogCount() int { return l.newLogCount }
