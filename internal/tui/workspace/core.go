package workspace

import (
	"context"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/collectors/docker"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
	"github.com/vishnuprasad2004/argus/internal/tui/layout"
)

// Core holds all state and logic shared across every workspace screen.
// Embed this into ChatModel, ProcessChatModel, FileChatModel.
// Decision: embedding over interface — screens keep their own types,
// app.go doesn't change, no type assertions needed anywhere.
type Core struct {
	Width       int
	Height      int
	Initialized bool

	// components
	LogViewer *components.LogViewer
	QueryBar  components.QueryBar
	Thinking  components.ThinkingIndicator

	// answer panel
	AnswerVP      viewport.Model
	AnswerContent []string
	AnswerReady   bool

	// layout
	FocusedPanel int // 0 = logs, 1 = insights
	Dims         layout.Dims

	// AI
	Orch *agents.Orchestrator

	// lifecycle
	Ctx    context.Context
	Cancel context.CancelFunc
	AIRequests AIRequestState

	// streaming state
	StreamingAnswer string

	// metrics panel related
	MetricsPanel    components.MetricsPanel
  ShowMetrics     bool  // only show for live containers
}


// MetricsTickMsg fires every 2 seconds to refresh metrics
type MetricsTickMsg struct{}

// MetricsUpdatedMsg carries fresh metrics back to Update()
type MetricsUpdatedMsg struct {
    Metrics docker.ContainerMetrics
}

// StartMetricsTicker returns a cmd that fires MetricsTickMsg every 2 seconds
func StartMetricsTicker() tea.Cmd {
    return tea.Every(2*time.Second, func(t time.Time) tea.Msg {
        return MetricsTickMsg{}
    })
}

// NewCore constructs the shared core — call from each screen's constructor.
// llm can be nil on first run (wizard not completed yet).
func NewCore(ctx context.Context, cancel context.CancelFunc, llm *agents.GeminiClient) Core {
	return Core{
		QueryBar: components.NewQueryBar(),
		Thinking: components.NewThinkingIndicator(),
		Orch:     agents.NewOrchestrator(llm),
		Ctx:      ctx,
		Cancel:   cancel,
		MetricsPanel: components.NewMetricsPanel(40),
	}
}

// Init starts the spinner and fires an immediate WindowSizeMsg.
// Call this from each screen's Init().
func (c *Core) Init() tea.Cmd {
	return tea.Batch(
		c.Thinking.Init(),
		tea.WindowSize(),
		WatchAIRequestEvents(c.Orch, 0, c.Ctx),
	)
}

// Relayout recalculates all panel dimensions from terminal size.
// Call this every time WindowSizeMsg arrives.
func (c *Core) Relayout() {
	c.Dims = layout.Compute(c.Width, c.Height)

	if c.Dims.IsWide() {
		logW := c.Dims.LogPaneWidth - 2
		logH := c.Dims.LogPaneHeight
		insW := max(1, c.Dims.InsightsPaneWidth-3) // border and one-cell padding
		insH := c.Dims.InsightsPaneHeight

		if c.LogViewer == nil {
			lv := components.NewLogViewer(logW, logH)
			c.LogViewer = &lv
		} else {
			c.LogViewer.Resize(logW, logH)
		}

		if !c.AnswerReady {
			c.AnswerVP = viewport.New(insW, insH)
			c.AnswerReady = true
		}
		c.AnswerVP.Width = insW
		c.AnswerVP.Height = insH
		c.resizeAnswerViewport()
	} else {
		paneW := c.Dims.PaneWidth - 2
		paneH := c.Dims.PaneHeight

		if c.LogViewer == nil {
			lv := components.NewLogViewer(paneW, paneH)
			c.LogViewer = &lv
		} else {
			c.LogViewer.Resize(paneW, paneH)
		}

		if !c.AnswerReady {
			c.AnswerVP = viewport.New(max(1, paneW-1), paneH)
			c.AnswerReady = true
		} else {
			c.AnswerVP.Width = max(1, paneW-1)
			c.AnswerVP.Height = paneH
		}
		c.resizeAnswerViewport()
	}
}

// UpdateMetrics keeps the metrics block and answer viewport inside the same
// fixed-height insights pane.
func (c *Core) UpdateMetrics(metrics docker.ContainerMetrics) {
	follow := c.AnswerVP.AtBottom()
	offset := c.AnswerVP.YOffset
	c.MetricsPanel.Update(metrics)
	c.ShowMetrics = true
	c.resizeAnswerViewport()
	if c.AnswerReady {
		if follow {
			c.AnswerVP.GotoBottom()
		} else {
			c.AnswerVP.SetYOffset(offset)
		}
	}
}

func (c *Core) resizeAnswerViewport() {
	if !c.AnswerReady {
		return
	}
	paneHeight := c.Dims.PaneHeight
	if c.Dims.IsWide() {
		paneHeight = c.Dims.InsightsPaneHeight
	}
	if c.ShowMetrics {
		// RenderView adds a newline after MetricsPanel.View(). Reserve its rows
		// before sizing the scrolling answer area.
		metricsRows := strings.Count(c.MetricsPanel.View(), "\n") + 1
		paneHeight -= metricsRows
	}
	follow := c.AnswerVP.AtBottom()
	c.AnswerVP.Height = max(1, paneHeight-c.thinkingRows())
	if follow {
		c.AnswerVP.GotoBottom()
	} else {
		c.AnswerVP.SetYOffset(c.AnswerVP.YOffset)
	}
}

func (c *Core) thinkingRows() int {
	content := c.Thinking.View()
	if content == "" {
		return 0
	}
	height := c.Dims.PaneHeight
	if c.Dims.IsWide() {
		height = c.Dims.InsightsPaneHeight
	}
	if c.ShowMetrics {
		height -= strings.Count(c.MetricsPanel.View(), "\n") + 1
	}
	return min(max(0, height), strings.Count(content, "\n")+1)
}
