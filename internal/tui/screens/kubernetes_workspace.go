package screens

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/vishnuprasad2004/argus/agents"
	k8s "github.com/vishnuprasad2004/argus/internal/collectors/kubernetes"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
	"github.com/vishnuprasad2004/argus/internal/types"
)

type KubernetesLogSource interface {
	StreamLogs(context.Context, k8s.Target, k8s.LogOptions) (<-chan types.LogEntry, <-chan error)
}

type kubernetesLogMsg struct {
	stream context.Context
	entry  types.LogEntry
	ended  bool
	err    error
}

type kubernetesWorkspaceMsg struct {
	workspace context.Context
	result    tea.Msg
}

type KubernetesWorkspaceModel struct {
	workspace.Core
	target          k8s.Target
	source          KubernetesLogSource
	tail            int64
	stream          context.Context
	stopStream      context.CancelFunc
	logs            <-chan types.LogEntry
	done            <-chan error
	status          string
	pendingLogError error
}

func NewKubernetesWorkspaceModel(target k8s.Target, source KubernetesLogSource, llm *agents.GeminiClient) KubernetesWorkspaceModel {
	ctx, cancel := context.WithCancel(context.Background())
	return KubernetesWorkspaceModel{
		Core:   workspace.NewCore(ctx, cancel, llm),
		target: target, source: source, tail: k8s.DefaultLogTail,
	}
}

func (m KubernetesWorkspaceModel) Init() tea.Cmd { return m.scopeWorkspaceCmd(m.Core.Init()) }

// A delayed event from a different screen must not start a second AI watcher.
func (m KubernetesWorkspaceModel) scopeWorkspaceCmd(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for i, child := range msg {
				msg[i] = m.scopeWorkspaceCmd(child)
			}
			return msg
		case components.AgentEventMsg, workspace.QueryResultMsg, workspace.ClearAnswersMsg:
			return kubernetesWorkspaceMsg{workspace: m.Ctx, result: msg}
		default:
			return msg
		}
	}
}

func (m *KubernetesWorkspaceModel) startLogs(previous bool) tea.Cmd {
	if m.stopStream != nil {
		m.stopStream()
	}
	// Each request owns one displayed log window. Reload never mixes an
	// overlapping tail into the retained data, and previous logs stay separate.
	if m.stream != nil {
		m.LogViewer.StopRefresh()
		m.LogViewer = nil
		m.Relayout()
	}
	m.stream, m.stopStream = context.WithCancel(m.Ctx)
	m.pendingLogError = nil
	m.status = "Current logs"
	if previous {
		m.status = "Previous logs"
	}
	m.logs, m.done = m.source.StreamLogs(m.stream, m.target, k8s.LogOptions{
		TailLines: m.tail, Previous: previous, Follow: !previous,
	})
	return m.waitForLog()
}

func (m KubernetesWorkspaceModel) waitForLog() tea.Cmd {
	return func() tea.Msg {
		select {
		case <-m.stream.Done():
			return nil
		case entry, ok := <-m.logs:
			if ok {
				return kubernetesLogMsg{stream: m.stream, entry: entry}
			}
			select {
			case err := <-m.done:
				return kubernetesLogMsg{stream: m.stream, ended: true, err: err}
			case <-m.stream.Done():
				return nil
			}
		}
	}
}

func (m *KubernetesWorkspaceModel) Close() {
	if m.LogViewer != nil {
		m.LogViewer.StopRefresh()
	}
	m.Cancel()
}

func (m KubernetesWorkspaceModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.Ctx.Err() != nil {
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.Width, m.Height = msg.Width, msg.Height
		m.Relayout()
		if !m.Initialized {
			m.Initialized = true
			cmd := m.startLogs(false)
			return m, cmd
		}
		return m, nil
	case kubernetesLogMsg:
		if m.stream == nil || msg.stream != m.stream || m.stream.Err() != nil {
			return m, nil
		}
		if msg.ended {
			m.stopStream()
			if msg.err == nil {
				m.status += " ended"
			} else {
				m.status += " disconnected"
				if m.AIRequests.ActiveID() == 0 {
					m.addAnswer("Kubernetes log error: " + msg.err.Error())
					m.FocusedPanel = 1
				} else {
					// Core owns the last answer slot while streaming.
					m.pendingLogError = msg.err
				}
			}
			return m, nil
		}
		m.LogViewer.AppendLog(msg.entry)
		return m, tea.Batch(m.waitForLog(), m.LogViewer.ScheduleRefresh(m.Ctx))
	case components.LogRefreshMsg:
		if m.LogViewer != nil {
			m.LogViewer.HandleRefresh(msg)
		}
		return m, nil
	case components.AgentEventMsg:
		return m, nil
	case workspace.AIRequestCompletionMsg:
		if m.HandleAIRequestCompletion(msg) && m.pendingLogError != nil {
			m.addAnswer("Kubernetes log error: " + m.pendingLogError.Error())
			m.pendingLogError = nil
		}
		return m, nil
	case kubernetesWorkspaceMsg:
		if msg.workspace == m.Ctx {
			switch result := msg.result.(type) {
			case components.AgentEventMsg:
				cmd := m.HandleAgentEvent(result)
				return m, m.scopeWorkspaceCmd(cmd)
			case workspace.QueryResultMsg:
				if result.Err != nil {
					m.addAnswer(result.Err.Error())
				} else {
					m.addAnswer(result.Result)
				}
			case workspace.ClearAnswersMsg:
				m.AnswerContent = nil
				m.RefreshAnswerVP()
			}
		}
		return m, nil
	case components.QuerySubmitMsg:
		if m.LogViewer == nil {
			return m, nil
		}
		input := strings.Fields(msg.Input)
		if msg.IsPreset && len(input) > 0 {
			switch input[0] {
			case "/quit":
				m.Close()
				return m, tea.Quit
			case "/previous", "/reload":
				m.FocusedPanel = 0
				cmd := m.startLogs(input[0] == "/previous")
				return m, cmd
			case "/tail":
				if len(input) == 2 {
					if tail, err := strconv.ParseInt(input[1], 10, 64); err == nil && tail >= 1 && tail <= k8s.MaxLogTail {
						m.tail = tail
						m.FocusedPanel = 0
						cmd := m.startLogs(false)
						return m, cmd
					}
				}
				m.addAnswer(fmt.Sprintf("Usage: /tail N (1–%d)", k8s.MaxLogTail))
				m.FocusedPanel = 1
				return m, nil
			}
		}
		cmd := m.HandleQuery(msg, m.LogViewer.Logs(), nil)
		return m, m.scopeWorkspaceCmd(cmd)
	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			m.Close()
			return m, func() tea.Msg { return BackToKubernetesTarget{} }
		case "ctrl+c":
			if m.CancelAIRequest() {
				return m, nil
			}
			m.Close()
			return m, tea.Quit
		case "tab":
			m.FocusedPanel = (m.FocusedPanel + 1) % 2
			return m, nil
		case "ctrl+f":
			if m.FocusedPanel == 0 && m.LogViewer != nil {
				m.LogViewer.ToggleFollow()
			}
			return m, nil
		case "end":
			if m.FocusedPanel == 0 && m.LogViewer != nil {
				m.LogViewer.EnableFollow()
				return m, nil
			}
		}
	}
	if isScrollKey(msg) {
		if m.FocusedPanel == 0 && m.LogViewer != nil {
			return m, m.LogViewer.Update(msg)
		}
		if m.FocusedPanel == 1 && m.AnswerReady {
			var cmd tea.Cmd
			m.AnswerVP, cmd = m.AnswerVP.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	cmd := tea.Batch(m.QueryBar.Update(msg), m.Thinking.Update(msg))
	return m, cmd
}

func (m *KubernetesWorkspaceModel) addAnswer(value string) {
	m.AnswerContent = append(m.AnswerContent, styles.Base.Render(styles.WrapText(ansi.Strip(value), max(1, m.AnswerVP.Width))))
	m.RefreshAnswerVP()
}

func (m KubernetesWorkspaceModel) View() string {
	target := m.target.Context.Name + " › " + m.target.Namespace.Name + "/" + m.target.Pod.Name + "/" + m.target.Container.Name
	info := m.status + " · /reload /previous /tail N"
	width := max(1, m.Width)
	// Keep both the selected target and stream controls in the one-row header.
	info = ansi.Truncate(info, max(1, width/2), "…")
	target = ansi.Truncate(ansi.Strip(target), max(1, width-ansi.StringWidth(info)-3), "…")
	header := styles.Title.Render(target) + "   " + styles.Muted.Render(info)
	return m.RenderView(ansi.Truncate(header, width, "…") + "\n")
}
