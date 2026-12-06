package screens

import (
	"context"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/perfaudit"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
	"strings"
	"testing"
	"time"
)

func TestAuditChatHeadless(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := ChatModel{Core: workspace.NewCore(ctx, cancel, nil)}
	model, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = model.(ChatModel)
	g := perfaudit.New(perfaudit.Config{Seed: 42, Size: 160})
	var maxUpdate, maxView time.Duration
	for i := 0; i < 100; i++ {
		a := time.Now()
		model, _ = m.Update(newLogEntryMsg(g.Event(i)))
		m = model.(ChatModel)
		maxUpdate = max(maxUpdate, time.Since(a))
		a = time.Now()
		_ = m.View()
		maxView = max(maxView, time.Since(a))
	}
	if !m.LogViewer.Refresh() {
		t.Fatal("headless screen did not flush coalesced log content")
	}
	a := time.Now()
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = model.(ChatModel)
	t.Logf("100 received/processed/retained; max Update=%s max View=%s key Update=%s", maxUpdate, maxView, time.Since(a))
	if m.LogViewer.IsFollowing() || len(m.LogViewer.Logs()) != 100 {
		t.Fatal("state mismatch")
	}
	// Commands are deliberately not executed: no Docker or LLM calls.
}

func TestAuditScreenExitStopsPendingLogRefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := ChatModel{Core: workspace.NewCore(ctx, cancel, nil)}
	model, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = model.(ChatModel)
	m.LogViewer.AppendLog(perfaudit.New(perfaudit.Config{Seed: 42, Size: 64}).Event(0))
	cmd := m.LogViewer.ScheduleRefresh(m.Ctx)
	if cmd == nil {
		t.Fatal("test did not create pending refresh")
	}
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := model.(ChatModel); !ok {
		t.Fatalf("escape unexpectedly returned model %T", model)
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("screen exit left refresh timer active: %#v", msg)
	}
	if m.Ctx.Err() == nil {
		t.Fatal("screen exit did not cancel screen context")
	}
}

func TestAuditChatHandlesScheduledLogRefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := ChatModel{Core: workspace.NewCore(ctx, cancel, nil)}
	viewer, err := components.NewLogViewerWithRetention(100, 10, components.LogRetentionConfig{
		MaxEntries: 8, MaxPayloadBytes: 1 << 20, RefreshInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	m.LogViewer = &viewer
	m.LogViewer.AppendLog(perfaudit.New(perfaudit.Config{Seed: 7, Size: 64}).Event(0))
	msg := m.LogViewer.ScheduleRefresh(m.Ctx)()
	if _, ok := msg.(components.LogRefreshMsg); !ok {
		t.Fatalf("scheduled command returned %T", msg)
	}
	model, _ := m.Update(msg)
	m = model.(ChatModel)
	if m.LogViewer.Refresh() {
		t.Fatal("screen did not apply scheduled refresh on its update path")
	}
}
func TestAuditProcessDuplicateMessagePaths(t *testing.T) {
	m := NewProcessChatModel("unused", nil)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = model.(ProcessChatModel)
	for _, msg := range []tea.Msg{components.AgentEventMsg{Type: agents.EventChunk, Message: "audit response"}, components.AgentEventMsg{Type: agents.EventAnswer, Message: "audit response"}, queryResultMsg{result: "audit response"}} {
		model, _ = m.Update(msg)
		m = model.(ProcessChatModel)
	}
	if len(m.answerContent) != 2 {
		t.Fatalf("expected duplicate via two success paths, got %d", len(m.answerContent))
	}
	t.Log("same response retained twice after chunk, answer, and result messages")
}
func TestAuditProcessInputConflict(t *testing.T) {
	m := NewProcessChatModel("unused", nil)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = model.(ProcessChatModel)
	model, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	m = model.(ProcessChatModel)
	if m.logViewer.IsFollowing() || !strings.Contains(m.queryBar.View(), "k") {
		t.Fatal("expected typing k to also pause logs")
	}
}
