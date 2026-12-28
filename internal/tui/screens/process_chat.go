package screens

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/collectors/process"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
	"github.com/vishnuprasad2004/argus/internal/types"
)

type procLogMsg types.LogEntry
type procExitedMsg process.ProcessResult
type procStartedMsg struct {
	logs    <-chan types.LogEntry
	results <-chan process.ProcessResult
	err     error
}

type ProcessChatModel struct {
	workspace.Core
	command string
	logs    <-chan types.LogEntry
	results <-chan process.ProcessResult
	exited  bool
}

func NewProcessChatModel(command string, llm *agents.GeminiClient) ProcessChatModel {
	ctx, cancel := context.WithCancel(context.Background())
	return ProcessChatModel{Core: workspace.NewCore(ctx, cancel, llm), command: command}
}

func (m ProcessChatModel) Init() tea.Cmd { return localWorkspaceCmd(m.Ctx, m.Core.Init()) }

func (m ProcessChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	msg, ok := unwrapLocalWorkspaceMsg(m.Ctx, msg)
	if !ok {
		return m, nil
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.Width, m.Height = msg.Width, msg.Height
		m.Relayout()
		if !m.Initialized {
			m.Initialized = true
			return m, localWorkspaceCmd(m.Ctx, m.startProcess())
		}
		return m, nil
	case procStartedMsg:
		if msg.err != nil {
			m.exited = true
			m.FocusedPanel = 1
			showLocalResult(&m.Core, "", msg.err)
			return m, nil
		}
		m.logs, m.results = msg.logs, msg.results
		return m, localWorkspaceCmd(m.Ctx, m.waitForProcess())
	case procLogMsg:
		m.LogViewer.AppendLog(types.LogEntry(msg))
		return m, tea.Batch(localWorkspaceCmd(m.Ctx, m.waitForProcess()), m.LogViewer.ScheduleRefresh(m.Ctx))
	case procExitedMsg:
		m.exited = true
		m.logs, m.results = nil, nil
		status := styles.LogWarn.Render(msg.Message)
		if msg.Err != nil {
			status = styles.LogError.Render(msg.Message)
		}
		m.LogViewer.AppendLog(types.LogEntry{Level: "WARN", Source: "argus", Message: msg.Message})
		appendLocalAnswer(&m.Core, status)
		return m, tea.Batch(m.LogViewer.ScheduleRefresh(m.Ctx), localWorkspaceCmd(m.Ctx, m.runAutoStats()))
	}
	cmd := updateLocalWorkspace(&m.Core, msg)
	return m, localWorkspaceCmd(m.Ctx, cmd)
}

func (m ProcessChatModel) startProcess() tea.Cmd {
	return func() tea.Msg {
		if m.Ctx.Err() != nil {
			return nil
		}
		proc, err := process.NewProcessCollector()
		if err != nil {
			return procStartedMsg{err: fmt.Errorf("could not create process collector: %w", err)}
		}
		logs, results, err := proc.Start(m.Ctx, m.command)
		if err != nil {
			return procStartedMsg{err: fmt.Errorf("could not start process: %w", err)}
		}
		return procStartedMsg{logs: logs, results: results}
	}
}

// The collector closes logs before sending its result. Drain the buffered
// lines first so exit statistics include the complete retained history.
func (m ProcessChatModel) waitForProcess() tea.Cmd {
	return func() tea.Msg {
		select {
		case entry, ok := <-m.logs:
			if ok {
				return procLogMsg(entry)
			}
			select {
			case result, ok := <-m.results:
				if ok {
					return procExitedMsg(result)
				}
			case <-m.Ctx.Done():
			}
		case <-m.Ctx.Done():
		}
		return nil
	}
}

func (m ProcessChatModel) runAutoStats() tea.Cmd {
	logs := m.LogViewer.Logs()
	return func() tea.Msg {
		out, err := m.Orch.RunStats(m.Ctx, logs)
		if err != nil {
			return workspace.QueryResultMsg{Err: err}
		}
		return workspace.QueryResultMsg{Result: out.Result}
	}
}

func (m ProcessChatModel) View() string {
	status := "running"
	if m.exited {
		status = "stopped"
	}
	header := styles.Brand.Render("argus") + "  " + styles.StatusDot(!m.exited) + " " +
		styles.Title.Render(ansi.Strip(m.command)) + "  " + styles.Muted.Render(status)
	return m.RenderView(ansi.Truncate(header, max(1, m.Width), "…") + "\n")
}
