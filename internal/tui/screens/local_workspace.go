package screens

import (
	"context"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/tui/workspace"
)

type localWorkspaceMsg struct {
	ctx context.Context
	msg tea.Msg
}

// Scope async results to the file or process screen that started the command.
func localWorkspaceCmd(ctx context.Context, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			result := make(tea.BatchMsg, len(msg))
			for i, child := range msg {
				result[i] = localWorkspaceCmd(ctx, child)
			}
			return result
		case fileLogsLoadedMsg, procStartedMsg, procLogMsg, procExitedMsg,
			components.AgentEventMsg, workspace.QueryResultMsg, workspace.ClearAnswersMsg:
			return localWorkspaceMsg{ctx: ctx, msg: msg}
		default:
			return msg
		}
	}
}

func unwrapLocalWorkspaceMsg(ctx context.Context, msg tea.Msg) (tea.Msg, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	switch msg := msg.(type) {
	case localWorkspaceMsg:
		return msg.msg, msg.ctx == ctx
	case components.AgentEventMsg, workspace.QueryResultMsg, workspace.ClearAnswersMsg:
		return nil, false
	default:
		return msg, true
	}
}

func closeLocalWorkspace(c *workspace.Core) {
	if c.LogViewer != nil {
		c.LogViewer.StopRefresh()
	}
	c.Cancel()
}

func showLocalResult(c *workspace.Core, result string, err error) {
	if err != nil {
		appendLocalAnswer(c, styles.LogError.Render("✗ "+err.Error()))
		return
	}
	width := max(1, c.AnswerVP.Width)
	appendLocalAnswer(c, styles.AgentAnswer.Render("◆ Argus")+"\n"+styles.RenderMarkdown(result, width))
}

func appendLocalAnswer(c *workspace.Core, answer string) {
	at := len(c.AnswerContent)
	if at > 0 && c.StreamingAnswer != "" {
		at-- // Core updates the final entry as AI text arrives.
	}
	c.AnswerContent = slices.Insert(c.AnswerContent, at, answer)
	c.RefreshAnswerVP()
}

func updateLocalWorkspace(c *workspace.Core, msg tea.Msg, sources ...string) tea.Cmd {
	switch msg := msg.(type) {
	case components.LogRefreshMsg:
		if c.LogViewer != nil {
			c.LogViewer.HandleRefresh(msg)
		}
		return nil
	case components.AgentEventMsg:
		return c.HandleAgentEvent(msg)
	case workspace.AIRequestCompletionMsg:
		c.HandleAIRequestCompletion(msg)
		return nil
	case workspace.QueryResultMsg:
		showLocalResult(c, msg.Result, msg.Err)
		return nil
	case queryResultMsg:
		showLocalResult(c, msg.result, msg.err)
		return nil
	case workspace.ClearAnswersMsg:
		c.AnswerContent = nil
		c.RefreshAnswerVP()
		return nil
	case components.QuerySubmitMsg:
		if msg.IsPreset && msg.Input == "/quit" {
			closeLocalWorkspace(c)
			return tea.Quit
		}
		if c.LogViewer != nil {
			return c.HandleQuery(msg, c.LogViewer.Logs(), nil, sources...)
		}
		return nil
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			if c.CancelAIRequest() {
				return nil
			}
			closeLocalWorkspace(c)
			return tea.Quit
		case "esc":
			closeLocalWorkspace(c)
			return func() tea.Msg { return SwitchToSourceSelect{} }
		case "tab":
			c.FocusedPanel = (c.FocusedPanel + 1) % 2
			return nil
		case "ctrl+f", "end":
			if c.FocusedPanel == 0 && c.LogViewer != nil {
				if msg.String() == "end" {
					c.LogViewer.EnableFollow()
				} else {
					c.LogViewer.ToggleFollow()
				}
				return nil
			}
		}
	}
	if isScrollKey(msg) {
		if c.FocusedPanel == 0 && c.LogViewer != nil {
			return c.LogViewer.Update(msg)
		}
		if c.FocusedPanel == 1 && c.AnswerReady {
			var cmd tea.Cmd
			c.AnswerVP, cmd = c.AnswerVP.Update(msg)
			return cmd
		}
		return nil
	}
	return tea.Batch(c.QueryBar.Update(msg), c.Thinking.Update(msg))
}
