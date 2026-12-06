package components

import (
	"fmt"
	"testing"
	"time"

	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/types"
)

// legacyRenderLogs captures the pre-optimization output contract for
// byte-for-byte comparison, including style output and newline placement.
func legacyRenderLogs(entries []types.LogEntry) string {
	if len(entries) == 0 {
		return styles.Muted.Render("No logs yet...")
	}

	var out string
	for _, entry := range entries {
		ts := styles.Muted.Render(entry.Timestamp.Format("15:04:05"))
		level := styles.LogStyle(entry.Level).Render(fmt.Sprintf("%-5s", entry.Level))
		source := styles.Muted.Render(entry.Source)
		message := styles.LogStyle(entry.Level).Render(entry.Message)
		out += fmt.Sprintf("%s  %s  %s  %s\n", ts, level, source, message)
	}
	return out
}

func TestRenderLogsOutputEquivalent(t *testing.T) {
	entries := []types.LogEntry{
		{Timestamp: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), Level: "ERROR", Source: "api", Message: "request failed"},
		{Timestamp: time.Date(2025, 1, 2, 3, 4, 6, 0, time.UTC), Level: "WARN", Source: "worker", Message: "retrying\nstack frame 1\nstack frame 2"},
		{Timestamp: time.Date(2025, 1, 2, 3, 4, 7, 0, time.UTC), Level: "INFO", Source: "db", Message: "connected\n"},
		{Timestamp: time.Date(2025, 1, 2, 3, 4, 8, 0, time.UTC), Level: "DEBUG", Source: "cache", Message: "hit"},
		{Timestamp: time.Date(2025, 1, 2, 3, 4, 9, 0, time.UTC), Level: "TRACE", Source: "other", Message: "unknown severity uses default style"},
	}

	for _, tc := range []struct {
		name    string
		entries []types.LogEntry
	}{
		{name: "empty"},
		{name: "styled and multiline entries", entries: entries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viewer := NewLogViewer(100, 24)
			for _, entry := range tc.entries {
				viewer.AppendLog(entry)
			}
			got, want := viewer.renderLogs(), legacyRenderLogs(tc.entries)
			if got != want {
				t.Fatalf("renderLogs output changed\n got: %q\nwant: %q", got, want)
			}
		})
	}
}
