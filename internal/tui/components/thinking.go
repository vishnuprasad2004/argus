package components

import (
	"fmt"
	"math/rand"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
	"strings"
)

// fun verbs shown while agent is working
var thinkingVerbs = []string{
    "Noodling",
    "Pondering",
    "Ruminating",
    "Cogitating",
    "Deliberating",
    "Shenaniganing",
    "Discombobulating",
    "Combobulating",
    "Contemplating",
    "Percolating",
    "Marinating",
    "Stewing",
    "Brewing",
}

type ThinkingIndicator struct {
	spinner spinner.Model
	events  []string // history of agent events shown
	toolLines map[string]int
	visible bool     // only show while agent is running
	currentVerb string // picked once per query, stays stable during thinking
}
// ⣾ ⣽ ⣻ ⢿ ⡿ ⣟ ⣯ ⣷
func NewThinkingIndicator() ThinkingIndicator {
    sp := spinner.New()
    sp.Spinner = spinner.MiniDot
    sp.Style   = styles.Muted

    return ThinkingIndicator{
        spinner:     sp,
        currentVerb: randomVerb(),
		toolLines:   make(map[string]int),
    }
}

func randomVerb() string {
    return thinkingVerbs[rand.Intn(len(thinkingVerbs))]
}

// AgentEventMsg wraps AgentEvent so bubbletea can route it
// sent from goroutine watching orch.Events channel
type AgentEventMsg agents.AgentEvent

func (t *ThinkingIndicator) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case AgentEventMsg:
		switch agents.EventType(msg.Type) { // cast to EventType here
		case agents.EventThinking:
			t.visible = true
			t.currentVerb = randomVerb()
			t.events = nil
			t.toolLines = make(map[string]int)
		case agents.EventToolCall:
			t.visible = true
			if t.toolLines == nil { t.toolLines = make(map[string]int) }
			line := t.toolStatusLine(msg)
			if i, ok := t.toolLines[msg.ToolCallID]; ok {
				t.events[i] = line
			} else {
				t.toolLines[msg.ToolCallID] = len(t.events)
				t.events = append(t.events, line)
			}
		case agents.EventAnswer:
			t.visible = false
			if len(t.toolLines) == 0 {
				t.events = nil
			} else {
				kept := make([]string, 0, len(t.toolLines))
				next := make(map[string]int, len(t.toolLines))
				for index, line := range t.events {
					for id, oldIndex := range t.toolLines {
						if oldIndex == index {
							next[id] = len(kept)
							kept = append(kept, line)
							break
						}
					}
				}
				t.events, t.toolLines = kept, next
			}
		case agents.EventWarning:
			t.events = append(t.events, styles.LogWarn.Render("⚠  "+msg.Message))
		case agents.EventError:
			t.events = append(t.events, styles.LogError.Render("✗  "+msg.Message))
			t.visible = false
		}
		return nil
	}
	var cmd tea.Cmd
	t.spinner, cmd = t.spinner.Update(msg)
	return cmd
}

func (t *ThinkingIndicator) toolStatusLine(msg AgentEventMsg) string {
	name := styles.AgentTool.Render(msg.Tool)
	switch msg.ToolStatus {
	case agents.ToolStarted:
		return fmt.Sprintf("%s  %s", styles.Muted.Render("◌ running"), name)
	case agents.ToolCompleted:
		return fmt.Sprintf("%s  %s", styles.LogInfo.Render("✓ completed"), name)
	case agents.ToolCanceled:
		return fmt.Sprintf("%s  %s", styles.LogWarn.Render("! canceled"), name)
	case agents.ToolFailed:
		return fmt.Sprintf("%s  %s", styles.LogError.Render("✗ failed"), name)
	default:
		return fmt.Sprintf("%s  %s", styles.Muted.Render(t.currentVerb), name)
	}
}

func (t *ThinkingIndicator) View() string {
	if !t.visible && len(t.events) == 0 {
		return ""
	}

	var lines []string
	for _, e := range t.events {
		lines = append(lines, "  "+e)
	}
	if t.visible {
		// "⠋ Calling log_analysis..." — compact, inline
		lines = append(lines,
			"  "+t.spinner.View()+" "+styles.Muted.Render("thinking..."))
	}

	return strings.Join(lines, "\n")
}

func (t *ThinkingIndicator) Init() tea.Cmd {
	return t.spinner.Tick
}
