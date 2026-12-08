package screens

import (
	"context"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/perfaudit"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
	"github.com/vishnuprasad2004/argus/internal/types"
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

func TestViewHeightStaysWithinTerminalWithLargeOutput(t *testing.T) {
	for _, width := range []int{100, 180} {
		for _, height := range []int{30, 45, 60} {
			ctx, cancel := context.WithCancel(context.Background())
			m := ChatModel{Core: workspace.NewCore(ctx, cancel, nil)}
			model, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			m = model.(ChatModel)
			model, _ = m.Update(workspace.MetricsUpdatedMsg{})
			m = model.(ChatModel)
			baselineRows := strings.Count(m.View(), "\n") + 1
			for i := 0; i < 100; i++ {
				m.LogViewer.AppendLog(types.LogEntry{Level: "INFO", Source: "large-output", Message: strings.Repeat("long log payload ", 20)})
			}
			m.LogViewer.Refresh()
			m.AnswerContent = []string{strings.Repeat("large AI response content ", 300)}
			m.RefreshAnswerVP()
			rows := strings.Count(m.View(), "\n") + 1
			if rows > height || rows != baselineRows {
				t.Fatalf("terminal=%dx%d rendered %d rows (baseline %d), dimensions=%+v", width, height, rows, baselineRows, m.Dims)
			}
			cancel()
		}
	}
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

func TestScreenExitCancelsActiveAIRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	chat := ChatModel{Core: workspace.NewCore(ctx, cancel, nil)}
	if _, _, ok := chat.AIRequests.Begin(chat.Ctx); !ok {
		t.Fatal("chat AI request did not start")
	}
	model, _ := chat.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := model.(ChatModel); !ok || chat.Ctx.Err() == nil {
		t.Fatal("chat screen exit did not cancel the active request context")
	}

	file := NewFileChatModel(nil, false, 0, nil)
	if _, _, ok := file.aiRequests.Begin(file.ctx); !ok {
		t.Fatal("file AI request did not start")
	}
	model, _ = file.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := model.(FileChatModel); !ok || file.ctx.Err() == nil {
		t.Fatal("file screen exit did not cancel the active request context")
	}

	proc := NewProcessChatModel("unused", nil)
	if _, _, ok := proc.aiRequests.Begin(proc.ctx); !ok {
		t.Fatal("process AI request did not start")
	}
	model, _ = proc.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := model.(ProcessChatModel); !ok || proc.ctx.Err() == nil {
		t.Fatal("process screen exit did not cancel the active request context")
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
func TestAuditProcessIgnoresUnscopedLegacyAgentEvents(t *testing.T) {
	m := NewProcessChatModel("unused", nil)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = model.(ProcessChatModel)
	for _, msg := range []tea.Msg{components.AgentEventMsg{Type: agents.EventChunk, Message: "audit response"}, components.AgentEventMsg{Type: agents.EventAnswer, Message: "audit response"}, queryResultMsg{result: "audit response"}} {
		model, _ = m.Update(msg)
		m = model.(ProcessChatModel)
	}
	if len(m.answerContent) != 1 {
		t.Fatalf("expected only the query result to render, got %d answers", len(m.answerContent))
	}
	if !strings.Contains(m.answerContent[0], "audit") {
		t.Fatalf("query result was not rendered: %q", m.answerContent[0])
	}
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
