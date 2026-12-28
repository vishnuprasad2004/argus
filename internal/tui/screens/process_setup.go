package screens

import (
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
)

// SwitchToProcessChat opens the workspace for the submitted command.
type SwitchToProcessChat struct {
	Command string
}

type ProcessSetupModel struct {
	input         textinput.Model
	err           string
	dir           string
	width, height int
}

func NewProcessSetupModel() ProcessSetupModel {
	input := textinput.New()
	input.Placeholder = "e.g. go run ."
	input.Prompt = styles.SelectorCursor
	input.PromptStyle = styles.Brand
	input.TextStyle = styles.Base
	input.PlaceholderStyle = styles.Muted
	input.CharLimit = 200
	input.Width = 76
	input.Focus()

	dir, _ := os.Getwd()
	return ProcessSetupModel{input: input, dir: dir, width: 80, height: 24}
}

func (m ProcessSetupModel) Init() tea.Cmd { return textinput.Blink }

func (m ProcessSetupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
		m.input.Width = max(1, m.width-4)
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			return m, func() tea.Msg { return SwitchToSourceSelect{} }
		case "enter":
			command := strings.TrimSpace(m.input.Value())
			if command == "" {
				m.err = "Enter a command to continue."
				return m, nil
			}
			return m, func() tea.Msg { return SwitchToProcessChat{Command: command} }
		}
	}

	value := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != value {
		m.err = ""
	}
	return m, cmd
}

func (m ProcessSetupModel) View() string {
	var lines []string
	if m.height >= 5 {
		lines = append(lines, styles.Title.Render("Run a process"))
		if m.dir != "" && m.height >= 7 {
			dir := strings.Join(strings.Fields(ansi.Strip(m.dir)), " ")
			lines = append(lines, styles.Muted.Render("Working directory  "+dir), "")
		}
		lines = append(lines, styles.AgentTool.Render("Command"))
	}
	field := m.input.View()
	if m.width >= 5 {
		field = styles.InputBar.Render(field)
	}
	lines = append(lines, field)

	if m.err != "" {
		lines = append(lines, styles.LogError.Render(m.err))
	}

	lines = append(lines, styles.Muted.Render("Enter Run   Esc Back"))
	lines = lines[:min(m.height, len(lines))]
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "…")
	}
	return strings.Join(lines, "\n")
}
