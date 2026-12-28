package screens

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/vishnuprasad2004/argus/internal/collectors/docker"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
)

// containerLoadedMsg is sent when Docker responds with container list
type containerLoadedMsg struct {
	targets []docker.ContainerTarget
	err     error
}

type ContainerSelectModel struct {
	source                string
	targets               []docker.ContainerTarget
	cursor                int
	offset, width, height int
	loading               bool // true while fetching from Docker
	err                   error
	spinner               spinner.Model // bubbles spinner for loading state
	collector             *docker.DockerCollector
}

func NewContainerSelectModel(source string) ContainerSelectModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = styles.Muted

	return ContainerSelectModel{
		source:  source,
		loading: true,
		spinner: sp,
		width:   80, height: 24,
	}
}

func (m ContainerSelectModel) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,   // start spinner animation
		m.loadContainers, // fetch containers from Docker
	)
}

// loadContainers is a tea.Cmd — runs in background, sends msg when done
// this is the bubbletea pattern for async work
// like a Promise in JS — returns a function that returns a message
func (m ContainerSelectModel) loadContainers() tea.Msg {
	collector, err := docker.NewDockerCollector()
	if err != nil {
		return containerLoadedMsg{err: err}
	}

	defer collector.Close()
	ctx := context.Background()
	if err := collector.Validate(ctx); err != nil {
		return containerLoadedMsg{err: fmt.Errorf("docker daemon not running: %w", err)}
	}

	targets, err := collector.ListContainers(ctx)
	return containerLoadedMsg{targets: targets, err: err}
}

func (m ContainerSelectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
		m.keepContainerVisible()
		return m, nil

	case containerLoadedMsg:
		m.loading = false
		m.err = msg.err
		m.targets = msg.targets
		m.cursor, m.offset = 0, 0
		return m, nil

	case tea.KeyMsg:
		if m.loading {
			return m, nil
		} // ignore keys while loading

		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
			m.keepContainerVisible()
		case "down", "j":
			if m.cursor < len(m.targets)-1 {
				m.cursor++
			}
			m.keepContainerVisible()
		case "enter":
			if len(m.targets) == 0 {
				return m, nil
			}
			selected := m.targets[m.cursor]
			return m, func() tea.Msg {
				return SwitchToChat{Target: selected}
			}
		case "r":
			m.loading = true
			return m, m.Init()
		case "b", "esc": // return to source selection
			return m, func() tea.Msg { return SwitchToSourceSelect{} }
		}

	default:
		if !m.loading {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}

	return m, nil
}

func (m ContainerSelectModel) View() string {
	title := styles.Title.Render("Select Container")

	// loading state
	if m.loading {
		return title + "\n\n" + m.spinner.View() + " Connecting to Docker...\n"
	}

	// error state
	if m.err != nil {
		errMsg := styles.LogError.Render("✗ " + m.err.Error())
		hint := styles.Muted.Render("\nStart Docker, then press r to retry or Esc to go back.")
		return title + "\n\n" + errMsg + hint
	}

	// empty state
	if len(m.targets) == 0 {
		empty := styles.Muted.Render("No containers found. Start one and press [r] to refresh.")
		return title + "\n\n" + empty
	}

	columns := fitSelectorColumns([]selectorColumn{{"Container", 16}, {"Status", 25}, {"Image", 20}}, m.width)
	end := min(len(m.targets), m.offset+m.visibleRows())
	count := fmt.Sprintf("%d–%d of %d", m.offset+1, end, len(m.targets))
	lines := []string{title, styles.Muted.Render(count),
		styles.AgentTool.Bold(true).Render(renderSelectorRow(columns, nil, "  ", ""))}
	for i := m.offset; i < end; i++ {
		t := m.targets[i]
		cells := []string{t.Name, t.Status, t.Image}
		dot := styles.StatusDot(t.IsLive)
		if i == m.cursor {
			lines = append(lines, styles.SelectorItemActive.Background(styles.ColorSurface).
				Render(renderSelectorRow(columns, cells, styles.SelectorCursor, dot)))
		} else {
			lines = append(lines, styles.Base.Render(renderSelectorRow(columns, cells, "  ", dot)))
		}
	}
	hint := "↑↓ / j k Move   Enter Select   r Refresh   Esc Back"
	if m.width < 58 {
		hint = "↑↓ Enter  r Refresh  Esc"
	}
	lines = append(lines, styles.Muted.Render(hint))
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "…")
	}
	return strings.Join(lines, "\n")
}

func (m ContainerSelectModel) visibleRows() int {
	return max(1, m.height-4)
}

func (m *ContainerSelectModel) keepContainerVisible() {
	rows := m.visibleRows()
	m.offset = max(0, min(m.offset, len(m.targets)-rows))
	if m.cursor < m.offset {
		m.offset = m.cursor
	} else if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
}
