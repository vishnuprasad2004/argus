package screens

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/collectors/process"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
	"github.com/vishnuprasad2004/argus/internal/types"
)

// ── message types ─────────────────────────────────────────────────────────

type procLogMsg types.LogEntry
type procExitedMsg process.ProcessResult
type procLogsDoneMsg struct{}
type procStartedMsg struct {
	logCh    <-chan types.LogEntry
	resultCh <-chan process.ProcessResult
	proc     *process.ProcessCollector
}

// ── model ─────────────────────────────────────────────────────────────────

type ProcessChatModel struct {
	width       int
	height      int
	initialized bool

	logViewer *components.LogViewer
	queryBar  components.QueryBar
	thinking  components.ThinkingIndicator

	command string
	orch    *agents.Orchestrator

	answerVP      viewport.Model
	answerContent []string // raw strings, re-rendered into viewport
	answerReady   bool

	// to manage which panel is focused for keyboard input when scrolling
	focusedPanel int // 0 = logs, 1 = answers

	proc     *process.ProcessCollector
	logCh    <-chan types.LogEntry
	resultCh <-chan process.ProcessResult
	exited   bool // true once process has stopped
	logsDone bool
	pendingExit *process.ProcessResult

	ctx    context.Context
	cancel context.CancelFunc
	streamingAnswer string
	aiRequests workspace.AIRequestState
}

func NewProcessChatModel(command string, llm *agents.GeminiClient) ProcessChatModel {
	ctx, cancel := context.WithCancel(context.Background())
	return ProcessChatModel{
		command:  command,
		queryBar: components.NewQueryBar(),
		thinking: components.NewThinkingIndicator(),
		orch:     agents.NewOrchestrator(llm),
		ctx:      ctx,
		cancel:   cancel,
	}
}

func (m ProcessChatModel) Init() tea.Cmd {
	return tea.Batch(
		m.thinking.Init(),
		tea.WindowSize(), // forces immediate size — same fix as chat.go
	)
}

// ── update ────────────────────────────────────────────────────────────────

func (m ProcessChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case components.LogRefreshMsg:
		if m.logViewer != nil {
			m.logViewer.HandleRefresh(msg)
		}
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.relayout()

		if !m.initialized {
			m.initialized = true
			return m, m.startProcess()
		}
		return m, nil

	// process started — store channels, begin reading
	case procStartedMsg:
		m.proc = msg.proc
		m.logCh = msg.logCh
		m.resultCh = msg.resultCh
		return m, tea.Batch(
			m.waitForNextProcLog(),
			m.waitForProcExit(),
		)

	// one log line from the running process
	case procLogMsg:
		m.logViewer.AppendLog(types.LogEntry(msg))
		refreshCmd := m.logViewer.ScheduleRefresh(m.ctx)
		if !m.exited {
			return m, tea.Batch(m.waitForNextProcLog(), refreshCmd)
		}
		return m, refreshCmd
	case procLogsDoneMsg:
		m.logsDone = true
		if m.pendingExit != nil {
			result := *m.pendingExit
			return m, func() tea.Msg { return procExitedMsg(result) }
		}
		return m, nil

	// process exited — show stats automatically
	case procExitedMsg:
		result := process.ProcessResult(msg)
		if !m.logsDone {
			m.pendingExit = &result
			return m, nil
		}
		m.exited = true

		var statusLine string
		if result.Err != nil {
			statusLine = styles.LogError.Render(fmt.Sprintf("✗ %s", result.Message))
		} else {
			statusLine = styles.LogWarn.Render(fmt.Sprintf("⚠ %s", result.Message))
		}
		warning := types.LogEntry{Level: "WARN", Source: "argus", Message: result.Message}
		m.logViewer.AppendLog(warning)
		refreshCmd := m.logViewer.ScheduleRefresh(m.ctx)
		m.answerContent = append(m.answerContent, statusLine)
		m.refreshAnswerVP()

		// auto-run stats, no LLM cost
		return m, tea.Batch(refreshCmd, m.runAutoStats())

	case queryResultMsg:
		m.queryBar.Enable()
		if msg.err != nil {
			m.answerContent = append(m.answerContent, styles.LogError.Render("✗ Error: "+msg.err.Error()))
		} else {
			rendered := styles.RenderMarkdown(msg.result, m.width-4)
			m.answerContent = append(m.answerContent, styles.AgentAnswer.Render("◆ Argus")+"\n"+rendered)
		}
		m.refreshAnswerVP()
		m.thinking.Update(components.AgentEventMsg{Type: agents.EventAnswer})
		return m, nil

	case workspace.AIRequestCompletionMsg:
		workspace.HandleAIRequestCompletion(&m.aiRequests, msg, &m.streamingAnswer, &m.answerContent, m.width-4, &m.queryBar, &m.thinking, m.refreshAnswerVP)
		return m, nil

	case components.AgentEventMsg:
		return m, m.handleAIEvent(msg)

	case components.QuerySubmitMsg:
		return m, m.handleQuery(msg)

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			if m.aiRequests.Cancel() { return m, nil }
		case "tab":
			m.focusedPanel = (m.focusedPanel + 1) % 2 // toggle between 0 and 1
			return m, nil
		case "esc":
			if m.logViewer != nil {
				m.logViewer.StopRefresh()
			}
			m.cancel()
			return m, func() tea.Msg { return SwitchToSourceSelect{} }
		}
	}

	// forward remaining messages to sub-components
	// route scroll events to the focused panel
	if m.focusedPanel == 0 {
			if m.logViewer != nil {
					logCmd := m.logViewer.Update(msg)
					cmds = append(cmds, logCmd)
			}
	} else {
			if m.answerReady {
					var cmd tea.Cmd
					m.answerVP, cmd = m.answerVP.Update(msg)
					cmds = append(cmds, cmd)
			}
	}

	queryCmd := m.queryBar.Update(msg)
	thinkingCmd := m.thinking.Update(msg)
	cmds = append(cmds, queryCmd, thinkingCmd)

	return m, tea.Batch(cmds...)
}

// ── commands ──────────────────────────────────────────────────────────────

func (m ProcessChatModel) startProcess() tea.Cmd {
	return func() tea.Msg {
		proc, err := process.NewProcessCollector()
		if err != nil {
			return queryResultMsg{err: fmt.Errorf("process: %w", err)}
		}
		logCh, resultCh, err := proc.Start(m.ctx, m.command)
		if err != nil {
			return queryResultMsg{err: fmt.Errorf("start: %w", err)}
		}
		return procStartedMsg{logCh: logCh, resultCh: resultCh, proc: proc}
	}
}

func (m ProcessChatModel) waitForNextProcLog() tea.Cmd {
	if m.logCh == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case entry, ok := <-m.logCh:
			if !ok { return procLogsDoneMsg{} }
			return procLogMsg(entry)
		case <-m.ctx.Done(): return nil
		}
	}
}

func (m ProcessChatModel) waitForProcExit() tea.Cmd {
	if m.resultCh == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case result, ok := <-m.resultCh:
			if !ok { return nil }
			return procExitedMsg(result)
		case <-m.ctx.Done(): return nil
		}
	}
}

func (m ProcessChatModel) runAutoStats() tea.Cmd {
	// Capture on the Bubble Tea update goroutine before the async command starts.
	logs := m.logViewer.Logs()
	return func() tea.Msg {
		out, err := m.orch.RunStats(context.Background(), logs)
		if err != nil {
			return queryResultMsg{err: err}
		}
		return queryResultMsg{result: out.Result}
	}
}

func (m *ProcessChatModel) handleQuery(msg components.QuerySubmitMsg) tea.Cmd {
	if m.aiRequests.ActiveID() != 0 { return nil }
	userLine := styles.Brand.Render("❯ you") + "\n" + styles.WrapText(msg.Input, m.width-4)
	m.answerContent = append(m.answerContent, userLine)
	m.refreshAnswerVP()

	if msg.IsPreset {
		switch msg.Input {
		case "/stats":
			return m.runAutoStats()
		case "/clear":
			m.answerContent = nil
			m.refreshAnswerVP()
			return nil
		case "/quit":
			if m.logViewer != nil {
				m.logViewer.StopRefresh()
			}
			if m.proc != nil {
				m.proc.Kill()
			}
			m.cancel()
			return tea.Quit
		default:
			return func() tea.Msg {
				return queryResultMsg{result: "unknown command. available: /stats /clear /quit"}
			}
		}
	}

	logs := m.logViewer.Logs()
	_, _, cmd, ok := m.aiRequests.Start(m.ctx, m.orch, msg.Input, logs)
	if !ok { return nil }
	m.queryBar.Disable()
	m.streamingAnswer = ""
	m.thinking.Update(components.AgentEventMsg{Type:agents.EventThinking, RequestID:m.aiRequests.ActiveID()})
	return cmd
}

func (m *ProcessChatModel) handleAIEvent(msg components.AgentEventMsg) tea.Cmd {
	if !m.aiRequests.Accepts(msg.RequestID) {
		if id := m.aiRequests.ActiveID(); id != 0 { return workspace.WatchAIRequestEvents(m.orch, id, m.aiRequests.Context()) }
		return nil
	}
	var cmd tea.Cmd
	if agents.EventType(msg.Type) == agents.EventChunk { m.appendChunk(msg.Message) }
	cmd = m.thinking.Update(msg)
	return tea.Batch(cmd, workspace.WatchAIRequestEvents(m.orch, msg.RequestID, m.aiRequests.Context()))
}

// ── layout ────────────────────────────────────────────────────────────────

func (m *ProcessChatModel) relayout() {
	// split height into two panels
	logHeight := int(float64(m.height) * 0.45)
	answerHeight := int(float64(m.height) * 0.35)

	// log viewer
	if m.logViewer == nil {
		lv := components.NewLogViewer(m.width-4, logHeight)
		m.logViewer = &lv
	} else {
		m.logViewer.Resize(m.width-4, logHeight)
	}

	// answer viewport
	if !m.answerReady {
		m.answerVP = viewport.New(m.width-4, answerHeight)
		m.answerReady = true
	} else {
		m.answerVP.Width = m.width - 4
		m.answerVP.Height = answerHeight
	}
}

// call this every time answerContent changes
func (m *ProcessChatModel) refreshAnswerVP() {
	follow := m.answerVP.AtBottom()
	offset := m.answerVP.YOffset
	content := strings.Join(m.answerContent, "\n\n")
	m.answerVP.SetContent(content)
	if follow {
		m.answerVP.GotoBottom()
	} else {
		m.answerVP.SetYOffset(offset)
	}
}

// ── view ──────────────────────────────────────────────────────────────────

func (m ProcessChatModel) View() string {
	if m.width == 0 || m.logViewer == nil {
		return "\n  " + styles.Muted.Render("initializing...")
	}

	var b strings.Builder

	// ── header ────────────────────────────────────────────────────────
	status := "running"
	if m.exited {
		status = "stopped"
	}
	header := fmt.Sprintf("  %s  %s %s  %s  %s\n",
		styles.Brand.Render("argus"),
		styles.StatusDot(!m.exited),
		styles.Title.Render(m.command),
		styles.Muted.Render(status),
		styles.Muted.Render("tab: switch panel  ctrl+c: cancel AI  esc: back  /stats /clear /quit"),
	)
	b.WriteString(header)

	// ── log panel — orange rule when focused ──────────────────────────
	if m.focusedPanel == 0 {
		b.WriteString(styles.Brand.Render(strings.Repeat("─", m.width)));b.WriteString("\n")
	} else {
		b.WriteString(styles.HRuleStr(m.width));b.WriteString("\n")
	}
	b.WriteString(m.logViewer.View())
	b.WriteString("\n")

	// ── answer panel — orange rule when focused ───────────────────────
	if m.focusedPanel == 1 {
		b.WriteString(styles.Brand.Render(strings.Repeat("─", m.width)));b.WriteString("\n")
	} else {
		b.WriteString(styles.HRuleStr(m.width));b.WriteString("\n")
	}

	if m.answerReady {
		if len(m.answerContent) == 0 {
			b.WriteString("  ");b.WriteString(styles.Muted.Render("ask a question below..."));b.WriteString("\n")
		} else {
			b.WriteString(m.answerVP.View())
			b.WriteString("\n")
		}
	}

	b.WriteString(styles.HRuleStr(m.width));b.WriteString("\n")

	// ── thinking indicator ────────────────────────────────────────────
	if t := m.thinking.View(); t != "" {
		b.WriteString(t);b.WriteString("\n")
	}

	// ── query bar ─────────────────────────────────────────────────────
	b.WriteString("\n");b.WriteString(m.queryBar.View());b.WriteString("\n")

	// ── scroll hint ───────────────────────────────────────────────────
	focused := map[int]string{0: "logs", 1: "answers"}[m.focusedPanel]
	shortcuts := []struct{ key, desc string }{
		{"ctrl+c", "cancel AI"},
			{"↑↓",     "scroll"},
			{"tab",    "switch panel"},
			{"esc",    "back"},
			{"/stats", "error counts"},
			{"/clear", "clear chat"},
			{"/quit",  "quit"},
	}

	var keys, descs strings.Builder
	for i, s := range shortcuts {
			keys.WriteString(styles.Brand.Render(s.key))
			descs.WriteString(styles.Muted.Render(s.desc))
			if i < len(shortcuts)-1 {
					keys.WriteString(styles.Muted.Render("  ·  "))
					descs.WriteString(styles.Muted.Render("  ·  "))
			}
	}

	b.WriteString(styles.HRuleStr(m.width));b.WriteString("\n")
	b.WriteString("  ");b.WriteString(keys.String());b.WriteString("\n")
	b.WriteString("  ");b.WriteString(descs.String());b.WriteString("\n")
	b.WriteString("  ");b.WriteString(styles.Muted.Render("panel: " + focused));b.WriteString("\n")


	return b.String()
}


// appendChunk adds a token to the currently-streaming answer
func (m *ProcessChatModel) appendChunk(chunk string) {
    if m.streamingAnswer == "" {
        // first chunk — add the "◆ Argus" header
        m.answerContent = append(m.answerContent,
            styles.AgentAnswer.Render("◆ Argus")+"\n")
    }
    m.streamingAnswer += chunk

    // update the last answer entry with accumulated chunks
    last := len(m.answerContent) - 1
    m.answerContent[last] = styles.AgentAnswer.Render("◆ Argus") + "\n" +
        m.streamingAnswer // raw for now, render markdown on finalize

    m.refreshAnswerVP()
}

// finalizeStreamingAnswer renders markdown on the completed response
func (m *ProcessChatModel) finalizeStreamingAnswer() {
    if m.streamingAnswer == "" {
        return
    }
    last := len(m.answerContent) - 1
    rendered := styles.RenderMarkdown(m.streamingAnswer, m.width-4)
    m.answerContent[last] = styles.AgentAnswer.Render("◆ Argus") + "\n" + rendered
    m.streamingAnswer = "" // reset for next answer
    m.refreshAnswerVP()
}
