package screens

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/vishnuprasad2004/argus/agents"
	filecollector "github.com/vishnuprasad2004/argus/internal/collectors/file"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
	"github.com/vishnuprasad2004/argus/internal/types"
)

type fileLogsLoadedMsg struct {
	logs []types.LogEntry
	err  error
}

type FileChatModel struct {
	workspace.Core
	collector *filecollector.FileCollector
	opts      filecollector.FetchOptions
}

func NewFileChatModel(collector *filecollector.FileCollector, fullFile bool, tailLines int, llm *agents.GeminiClient) FileChatModel {
	ctx, cancel := context.WithCancel(context.Background())
	return FileChatModel{
		Core:      workspace.NewCore(ctx, cancel, llm),
		collector: collector,
		opts:      filecollector.FetchOptions{FullFile: fullFile, TailLines: tailLines},
	}
}

func (m FileChatModel) Init() tea.Cmd { return localWorkspaceCmd(m.Ctx, m.Core.Init()) }

func (m FileChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
			return m, localWorkspaceCmd(m.Ctx, m.loadFile())
		}
		return m, nil
	case fileLogsLoadedMsg:
		if msg.err != nil {
			m.FocusedPanel = 1
			showLocalResult(&m.Core, "", fmt.Errorf("failed to load file: %w", msg.err))
			return m, nil
		}
		for _, entry := range msg.logs {
			m.LogViewer.AppendLog(entry)
		}
		showLocalResult(&m.Core, fmt.Sprintf("Loaded **%d lines** from `%s`", len(msg.logs), m.collector.Name()), nil)
		return m, m.LogViewer.ScheduleRefresh(m.Ctx)
	}
	cmd := updateLocalWorkspace(&m.Core, msg, "log files")
	return m, localWorkspaceCmd(m.Ctx, cmd)
}

func (m FileChatModel) loadFile() tea.Cmd {
	return func() tea.Msg {
		if m.Ctx.Err() != nil {
			return nil
		}
		logs, err := m.collector.FetchLogs(m.Ctx, m.opts)
		return fileLogsLoadedMsg{logs: logs, err: err}
	}
}

func (m FileChatModel) View() string {
	if m.Width == 0 || m.LogViewer == nil || m.collector == nil {
		return m.RenderView("")
	}
	header := styles.Brand.Render("argus") + "  " + styles.Title.Render(ansi.Strip(m.collector.Name())) +
		"  " + styles.Muted.Render(ansi.Strip(m.collector.Path()))
	return m.RenderView(ansi.Truncate(header, m.Width, "…") + "\n")
}
