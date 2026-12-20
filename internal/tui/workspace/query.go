package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"github.com/vishnuprasad2004/argus/internal/types"
)

// ── shared message types ──────────────────────────────────────────────────
// Decision: shared messages live here, not in screens package.
// Source-specific messages (procExitedMsg etc) stay in their screen files.

type QueryResultMsg struct {
	Result string
	Err    error
}

type AppendAnswerMsg struct {
	Content string
}

type ClearAnswersMsg struct{}

type AIRequestOutcome string

const (
	AIRequestCompleted AIRequestOutcome = "completed"
	AIRequestFailed    AIRequestOutcome = "failed"
	AIRequestCanceled  AIRequestOutcome = "canceled"
)

type AIRequestCompletionMsg struct {
	RequestID uint64
	Outcome   AIRequestOutcome
	Result    string
	Err       error
}

// AIRequestState is mutated only by its owning Bubble Tea Update goroutine.
type AIRequestState struct {
	activeID uint64
	ctx      context.Context
	cancel   context.CancelFunc
}

var aiRequestSequence atomic.Uint64

func (s *AIRequestState) Begin(parent context.Context) (uint64, context.Context, bool) {
	if s.activeID != 0 {
		return s.activeID, nil, false
	}
	id := aiRequestSequence.Add(1)
	ctx, cancel := context.WithCancel(parent)
	s.activeID, s.ctx, s.cancel = id, ctx, cancel
	return id, ctx, true
}

func (s *AIRequestState) ActiveID() uint64         { return s.activeID }
func (s *AIRequestState) Context() context.Context { return s.ctx }
func (s *AIRequestState) Accepts(id uint64) bool   { return id != 0 && id == s.activeID }
func (s *AIRequestState) Cancel() bool {
	if s.activeID == 0 || s.cancel == nil {
		return false
	}
	s.cancel()
	return true
}
func (s *AIRequestState) Finish(id uint64) bool {
	if !s.Accepts(id) {
		return false
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.activeID, s.ctx, s.cancel = 0, nil, nil
	return true
}

func (s *AIRequestState) Start(parent context.Context, orch *agents.Orchestrator, query string, logs []types.LogEntry, sourceNames ...string) (uint64, context.Context, tea.Cmd, bool) {
	id, requestCtx, ok := s.Begin(parent)
	if !ok {
		return id, nil, nil, false
	}
	events := WatchAIRequestEvents(orch, id, requestCtx)
	run := func() tea.Msg {
		var result string
		var err error
		if orch == nil {
			err = fmt.Errorf("AI not configured — add GEMINI_API_KEY to ~/.argus/config.yaml")
		} else {
			result, err = orch.RunRequest(requestCtx, id, query, logs, sourceNames...)
		}
		outcome := AIRequestCompleted
		if err != nil {
			outcome = AIRequestFailed
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			outcome = AIRequestCanceled
		}
		return AIRequestCompletionMsg{RequestID: id, Outcome: outcome, Result: result, Err: err}
	}
	if events == nil {
		return id, requestCtx, run, true
	}
	return id, requestCtx, tea.Batch(events, run), true
}

func WatchAIRequestEvents(orch *agents.Orchestrator, requestID uint64, requestCtx context.Context) tea.Cmd {
	if orch == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case event, ok := <-orch.Events:
			if !ok {
				return nil
			}
			return components.AgentEventMsg(event)
		case <-requestCtx.Done():
			return nil
		}
	}
}

func HandleAIRequestCompletion(state *AIRequestState, msg AIRequestCompletionMsg, streaming *string, answers *[]string, width int, queryBar *components.QueryBar, thinking *components.ThinkingIndicator, refresh func()) bool {
	if !state.Finish(msg.RequestID) {
		return false
	}
	queryBar.Enable()
	thinking.Update(components.AgentEventMsg{Type: agents.EventAnswer, RequestID: msg.RequestID})
	if msg.Result != "" {
		if width <= 0 {
			width = 60
		}
		answer := styles.AgentAnswer.Render("◆ Argus") + "\n" + styles.RenderMarkdown(msg.Result, width)
		if *streaming != "" && len(*answers) > 0 {
			(*answers)[len(*answers)-1] = answer
		} else {
			*answers = append(*answers, answer)
		}
	}
	*streaming = ""
	if msg.Outcome == AIRequestCanceled {
		line := "AI request canceled"
		if msg.Result != "" {
			line += "; partial response preserved"
		}
		*answers = append(*answers, styles.LogWarn.Render(line))
	} else if msg.Outcome == AIRequestFailed {
		line := "AI request failed"
		if msg.Err != nil {
			line += ": " + msg.Err.Error()
		}
		if msg.Result != "" {
			line = "Partial response preserved; " + line
		}
		*answers = append(*answers, styles.LogError.Render("✗ "+line))
	}
	refresh()
	return true
}

// ── query handling ────────────────────────────────────────────────────────

// HandleQuery routes /commands to presets, natural language to orchestrator.
// Each screen calls this — source-specific preset overrides handled via OnPreset.
// Decision: OnPreset callback lets screens inject source-specific commands
// (like /quit killing a process) without subclassing.
func (c *Core) HandleQuery(
	msg components.QuerySubmitMsg,
	logs []types.LogEntry,
	onPreset func(string) (tea.Cmd, bool), // returns cmd + handled bool
) tea.Cmd {
	if c.AIRequests.ActiveID() != 0 {
		return nil
	}
	wrapWidth := c.Width - 4
	if c.Dims.IsWide() {
		wrapWidth = c.Dims.InsightsPaneWidth - 4
	}

	if wrapWidth <= 0 {
		wrapWidth = 60 // safe fallback if dims not computed yet
	}

	userLine := styles.Brand.Render("❯ you") + "\n" +
		styles.WrapText(msg.Input, wrapWidth)

	c.AnswerContent = append(c.AnswerContent, userLine)
	c.RefreshAnswerVP()

	if msg.IsPreset {
		// let the screen handle source-specific commands first
		if onPreset != nil {
			if cmd, handled := onPreset(msg.Input); handled {
				return cmd
			}
		}

		// shared presets
		switch msg.Input {
		case "/stats":
			return func() tea.Msg {
				if c.Orch == nil {
					return QueryResultMsg{Err: fmt.Errorf("statistics unavailable")}
				}
				out, err := c.Orch.RunStats(c.Ctx, logs)
				if err != nil {
					return QueryResultMsg{Err: err}
				}
				return QueryResultMsg{Result: out.Result}
			}
		case "/clear":
			return func() tea.Msg { return ClearAnswersMsg{} }
		default:
			return func() tea.Msg {
				return QueryResultMsg{
					Result: "unknown command. available: /stats /clear /quit",
				}
			}
		}
	}

	return c.StartAIRequest(msg.Input, logs)
}

func (c *Core) StartAIRequest(query string, logs []types.LogEntry, sourceNames ...string) tea.Cmd {
	_, _, cmd, ok := c.AIRequests.Start(c.Ctx, c.Orch, query, logs, sourceNames...)
	if !ok {
		return nil
	}
	c.QueryBar.Disable()
	c.StreamingAnswer = ""
	c.Thinking.Update(components.AgentEventMsg{Type: agents.EventThinking, RequestID: c.AIRequests.ActiveID()})
	return cmd
}

func (c *Core) CancelAIRequest() bool { return c.AIRequests.Cancel() }

func (c *Core) WatchOrchestratorEvents(requestID uint64, requestCtx context.Context) tea.Cmd {
	return WatchAIRequestEvents(c.Orch, requestID, requestCtx)
}

// ── answer management ─────────────────────────────────────────────────────

func (c *Core) RefreshAnswerVP() {
	wrapWidth := c.answerRenderWidth()

	var wrapped []string
	for _, answer := range c.AnswerContent {
		wrapped = append(wrapped, lipgloss.NewStyle().
			Width(wrapWidth).
			MaxWidth(wrapWidth). // ← add MaxWidth too
			Render(answer))
	}

	follow := c.AnswerVP.AtBottom()
	offset := c.AnswerVP.YOffset
	content := strings.Join(wrapped, "\n\n")
	c.AnswerVP.SetContent(content)
	if follow {
		c.AnswerVP.GotoBottom()
	} else {
		c.AnswerVP.SetYOffset(offset)
	}
}

func (c *Core) AppendChunk(chunk string) {
	if c.StreamingAnswer == "" {
		c.AnswerContent = append(c.AnswerContent,
			styles.AgentAnswer.Render("◆ Argus")+"\n")
	}
	c.StreamingAnswer += chunk
	last := len(c.AnswerContent) - 1
	c.AnswerContent[last] = styles.AgentAnswer.Render("◆ Argus") + "\n" +
		c.StreamingAnswer
	c.RefreshAnswerVP()
}

func (c *Core) FinalizeStreamingAnswer() {
	if c.StreamingAnswer == "" {
		return
	}
	last := len(c.AnswerContent) - 1
	rendered := styles.RenderMarkdown(c.StreamingAnswer, c.answerRenderWidth())
	c.AnswerContent[last] = styles.AgentAnswer.Render("◆ Argus") + "\n" + rendered
	c.StreamingAnswer = ""
	c.RefreshAnswerVP()
}

func (c *Core) answerRenderWidth() int {
	width := c.Width - 4
	if c.Dims.IsWide() {
		width = c.Dims.InsightsPaneWidth - 6 // account for pane padding and borders
	}
	if width <= 0 {
		return 60
	}
	return width
}

// HandleAgentEvent processes streaming events from the orchestrator.
// Returns a cmd to watch for the next event.
// Decision: this lives in Core so all screens get streaming for free.
func (c *Core) HandleAgentEvent(msg components.AgentEventMsg) tea.Cmd {
	if !c.AIRequests.Accepts(msg.RequestID) {
		if id := c.AIRequests.ActiveID(); id != 0 {
			return c.WatchOrchestratorEvents(id, c.AIRequests.Context())
		}
		return nil
	}
	var thinkCmd tea.Cmd
	switch agents.EventType(msg.Type) {
	case agents.EventChunk:
		c.AppendChunk(msg.Message)
		thinkCmd = c.Thinking.Update(msg)
	case agents.EventAnswer:
		// Completion is carried only by AIRequestCompletionMsg.
		return c.WatchOrchestratorEvents(msg.RequestID, c.AIRequests.Context())
	default:
		thinkCmd = c.Thinking.Update(msg)
	}
	return tea.Batch(thinkCmd, c.WatchOrchestratorEvents(msg.RequestID, c.AIRequests.Context()))
}

// HandleAIRequestCompletion is the sole terminal transition for an AI request.
func (c *Core) HandleAIRequestCompletion(msg AIRequestCompletionMsg) bool {
	if !c.AIRequests.Finish(msg.RequestID) {
		return false
	}
	c.QueryBar.Enable()
	c.Thinking.Update(components.AgentEventMsg{Type: agents.EventAnswer})
	if msg.Result != "" {
		rendered := styles.RenderMarkdown(msg.Result, c.answerRenderWidth())
		answer := styles.AgentAnswer.Render("◆ Argus") + "\n" + rendered
		if c.StreamingAnswer != "" && len(c.AnswerContent) > 0 {
			c.AnswerContent[len(c.AnswerContent)-1] = answer
		} else {
			c.AnswerContent = append(c.AnswerContent, answer)
		}
	}
	c.StreamingAnswer = ""
	if msg.Outcome == AIRequestFailed || msg.Outcome == AIRequestCanceled {
		var line string
		if msg.Outcome == AIRequestCanceled {
			line = "AI request canceled"
			if msg.Result != "" {
				line = "AI request canceled; partial response preserved"
			}
			c.AnswerContent = append(c.AnswerContent, styles.LogWarn.Render(line))
		} else {
			line = "AI request failed"
			if msg.Err != nil {
				line += ": " + msg.Err.Error()
			}
			if msg.Result != "" {
				line = "Partial response preserved; " + line
			}
			c.AnswerContent = append(c.AnswerContent, styles.LogError.Render("✗ "+line))
		}
	}
	c.RefreshAnswerVP()
	return true
}
