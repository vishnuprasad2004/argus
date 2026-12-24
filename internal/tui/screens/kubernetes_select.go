package screens

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	k8s "github.com/vishnuprasad2004/argus/internal/collectors/kubernetes"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
)

type kubernetesStage int

const (
	kubernetesContexts kubernetesStage = iota
	kubernetesNamespaces
	kubernetesPods
	kubernetesContainers
	kubernetesConfirmation
)

type kubernetesResourcesMsg struct {
	generation uint64
	stage      kubernetesStage
	contexts   []k8s.ContextInfo
	namespaces []k8s.Namespace
	pods       []k8s.Pod
	containers []k8s.Container
	err        error
}

// KubernetesSelectModel is a frontend-only resource selector. Discovery is
// injected; the default application does not invent connected cluster data.
type KubernetesSelectModel struct {
	discovery  k8s.Discovery
	preview    bool
	stage      kubernetesStage
	selected   k8s.Target
	contexts   []k8s.ContextInfo
	namespaces []k8s.Namespace
	pods       []k8s.Pod
	containers []k8s.Container
	cursor     int
	offset     int
	width      int
	height     int
	generation uint64
	loading    bool
	err        error
	filtering  bool
	filter     textinput.Model
	spinner    spinner.Model
}

func NewKubernetesSelectModel(discovery k8s.Discovery, preview bool) KubernetesSelectModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = styles.Muted
	f := textinput.New()
	f.Prompt = "/ "
	f.Placeholder = "filter resources"
	f.CharLimit = 128
	return KubernetesSelectModel{
		discovery: discovery, preview: preview, stage: kubernetesContexts,
		width: 80, height: 24, generation: 1, loading: true,
		filter: f, spinner: sp,
	}
}

func (m KubernetesSelectModel) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.fetch())
}

func (m KubernetesSelectModel) fetch() tea.Cmd {
	gen, stage, discovery := m.generation, m.stage, m.discovery
	selected := m.selected
	return func() tea.Msg {
		if discovery == nil {
			return kubernetesResourcesMsg{generation: gen, stage: stage, err: fmt.Errorf("Kubernetes discovery is not connected")}
		}
		msg := kubernetesResourcesMsg{generation: gen, stage: stage}
		var err error
		switch stage {
		case kubernetesContexts:
			msg.contexts, err = discovery.ListContexts(context.Background())
		case kubernetesNamespaces:
			msg.namespaces, err = discovery.ListNamespaces(context.Background(), selected.Context.Name)
		case kubernetesPods:
			msg.pods, err = discovery.ListPods(context.Background(), selected.Context.Name, selected.Namespace.Name)
		case kubernetesContainers:
			msg.containers, err = discovery.ListContainers(context.Background(), selected.Context.Name, selected.Namespace.Name, selected.Pod.Name)
		}
		msg.err = err
		return msg
	}
}

func (m KubernetesSelectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.width < 1 {
			m.width = 1
		}
		if m.height < 1 {
			m.height = 1
		}
		m.keepCursorVisible()
		return m, nil
	case kubernetesResourcesMsg:
		if msg.generation != m.generation || msg.stage != m.stage {
			return m, nil
		}
		m.loading, m.err, m.cursor, m.offset = false, msg.err, 0, 0
		m.contexts, m.namespaces, m.pods, m.containers = msg.contexts, msg.namespaces, msg.pods, msg.containers
		return m, nil
	case tea.KeyMsg:
		key := msg.String()
		if m.filtering {
			switch key {
			case "esc":
				m.filtering = false
				m.filter.Blur()
				m.filter.SetValue("")
				m.cursor, m.offset = 0, 0
				return m, nil
			case "enter":
				m.filtering = false
				m.filter.Blur()
				m.cursor, m.offset = 0, 0
				return m, nil
			}
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			m.cursor, m.offset = 0, 0
			return m, cmd
		}
		if key == "esc" {
			if m.stage == kubernetesContexts {
				return m, func() tea.Msg { return SwitchToSourceSelect{} }
			}
			m.stage--
			m.generation++
			m.loading, m.err, m.cursor, m.offset = m.stage != kubernetesConfirmation, nil, 0, 0
			if m.stage == kubernetesConfirmation {
				return m, nil
			}
			return m, tea.Batch(m.spinner.Tick, m.fetch())
		}
		if key == "f" && !m.loading && m.err == nil && m.stage != kubernetesConfirmation {
			m.filtering = true
			m.filter.Focus()
			return m, textinput.Blink
		}
		if key == "r" && m.stage != kubernetesConfirmation {
			return m.beginLoad()
		}
		if key == "up" || key == "k" {
			if !m.loading && m.cursor > 0 {
				m.cursor--
				m.keepCursorVisible()
			}
			return m, nil
		}
		if key == "down" || key == "j" {
			if !m.loading && m.cursor+1 < m.itemCount() {
				m.cursor++
				m.keepCursorVisible()
			}
			return m, nil
		}
		if key == "enter" && !m.loading && m.err == nil && m.stage != kubernetesConfirmation {
			if m.itemCount() == 0 {
				return m, nil
			}
			m.selectCurrent()
			if m.stage == kubernetesConfirmation {
				return m, nil
			}
			return m.beginLoad()
		}
	default:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m KubernetesSelectModel) beginLoad() (tea.Model, tea.Cmd) {
	m.generation++
	m.loading, m.err, m.cursor, m.offset = true, nil, 0, 0
	return m, tea.Batch(m.spinner.Tick, m.fetch())
}

func (m *KubernetesSelectModel) selectCurrent() {
	index := m.filteredIndex(m.cursor)
	switch m.stage {
	case kubernetesContexts:
		m.selected.Context = m.contexts[index]
		m.stage = kubernetesNamespaces
	case kubernetesNamespaces:
		m.selected.Namespace = m.namespaces[index]
		m.stage = kubernetesPods
	case kubernetesPods:
		m.selected.Pod = m.pods[index]
		m.stage = kubernetesContainers
	case kubernetesContainers:
		m.selected.Container = m.containers[index]
		m.stage = kubernetesConfirmation
	}
	m.filter.SetValue("")
	m.generation++
	if m.stage != kubernetesConfirmation {
		m.loading = true
	}
}

func (m KubernetesSelectModel) itemCount() int               { return len(m.filteredIndices()) }
func (m KubernetesSelectModel) filteredIndex(cursor int) int { return m.filteredIndices()[cursor] }

func (m KubernetesSelectModel) filteredIndices() []int {
	count := 0
	switch m.stage {
	case kubernetesContexts:
		count = len(m.contexts)
	case kubernetesNamespaces:
		count = len(m.namespaces)
	case kubernetesPods:
		count = len(m.pods)
	case kubernetesContainers:
		count = len(m.containers)
	}
	query := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	indices := make([]int, 0, count)
	for i := 0; i < count; i++ {
		if query == "" || strings.Contains(strings.ToLower(m.itemSearchText(i)), query) {
			indices = append(indices, i)
		}
	}
	return indices
}

func (m KubernetesSelectModel) itemSearchText(i int) string {
	switch m.stage {
	case kubernetesContexts:
		c := m.contexts[i]
		return c.Name + " " + c.Cluster
	case kubernetesNamespaces:
		n := m.namespaces[i]
		return n.Name + " " + n.Status
	case kubernetesPods:
		p := m.pods[i]
		return p.Name + " " + p.Status
	case kubernetesContainers:
		c := m.containers[i]
		return c.Name + " " + c.Image + " " + c.State
	}
	return ""
}

func (m *KubernetesSelectModel) keepCursorVisible() {
	rows := max(1, m.height-9)
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
}

func (m KubernetesSelectModel) View() string {
	var b strings.Builder
	title := "Select Kubernetes Context"
	switch m.stage {
	case kubernetesNamespaces:
		title = "Select Namespace"
	case kubernetesPods:
		title = "Select Pod"
	case kubernetesContainers:
		title = "Select Container"
	case kubernetesConfirmation:
		title = "Selected Kubernetes Target"
	}
	b.WriteString(styles.Title.Render(title))
	if m.preview {
		b.WriteString("  " + styles.LogWarn.Render("DEVELOPMENT PREVIEW — no cluster connection"))
	}
	b.WriteByte('\n')
	if m.stage != kubernetesContexts && m.stage != kubernetesConfirmation {
		b.WriteString(styles.Muted.Render(fmt.Sprintf("Context: %s", m.selected.Context.Name)))
		if m.stage >= kubernetesPods {
			b.WriteString(styles.Muted.Render("  Namespace: " + m.selected.Namespace.Name))
		}
		if m.stage >= kubernetesContainers {
			b.WriteString(styles.Muted.Render("  Pod: " + m.selected.Pod.Name))
		}
		b.WriteByte('\n')
	}
	if m.stage == kubernetesConfirmation {
		b.WriteString(fmt.Sprintf("\nContext:   %s (%s)\nNamespace: %s\nPod:       %s — %s\nContainer: %s\nImage:     %s\nState:     %s\nReady:     %t\nRestarts:  %d\n",
			m.selected.Context.Name, m.selected.Context.Cluster, m.selected.Namespace.Name,
			m.selected.Pod.Name, m.selected.Pod.Status, m.selected.Container.Name,
			m.selected.Container.Image, m.selected.Container.State, m.selected.Container.Ready, m.selected.Container.RestartCount))
		return b.String()
	}
	if m.filtering {
		b.WriteString(m.filter.View())
	} else {
		b.WriteString(styles.Muted.Render("↑/↓ or j/k navigate  enter select  f filter  r refresh  esc back"))
	}
	b.WriteString("\n\n")
	if m.loading {
		b.WriteString(m.spinner.View() + " Loading resources...\n")
		return b.String()
	}
	if m.err != nil {
		b.WriteString(styles.LogError.Render("✗ "+m.err.Error()) + "\n" + styles.Muted.Render("r retry  esc back") + "\n")
		return b.String()
	}
	if m.itemCount() == 0 {
		b.WriteString(styles.Muted.Render("No matching resources. Press f to change the filter.") + "\n")
		return b.String()
	}
	indices := m.filteredIndices()
	rows := max(1, m.height-9)
	end := min(len(indices), m.offset+rows)
	for row := m.offset; row < end; row++ {
		b.WriteString(m.renderItem(indices[row], row == m.cursor) + "\n")
	}
	if end < len(indices) {
		b.WriteString(styles.Muted.Render(fmt.Sprintf("… %d more", len(indices)-end)) + "\n")
	}
	return b.String()
}

func (m KubernetesSelectModel) renderItem(i int, active bool) string {
	var text string
	switch m.stage {
	case kubernetesContexts:
		c := m.contexts[i]
		current := ""
		if c.IsCurrent {
			current = "  (current)"
		}
		text = fmt.Sprintf("%s  Cluster: %s%s", c.Name, c.Cluster, current)
	case kubernetesNamespaces:
		n := m.namespaces[i]
		text = fmt.Sprintf("%s  Status: %s", n.Name, n.Status)
	case kubernetesPods:
		p := m.pods[i]
		text = fmt.Sprintf("%s  %s  Ready: %d  Restarts: %d", p.Name, p.Status, p.ReadyContainers, p.RestartCount)
	case kubernetesContainers:
		c := m.containers[i]
		text = fmt.Sprintf("%s  %s  %s  Ready: %t  Restarts: %d", c.Name, c.Image, c.State, c.Ready, c.RestartCount)
	}
	maxWidth := max(1, m.width-4)
	if len([]rune(text)) > maxWidth {
		text = string([]rune(text)[:max(1, maxWidth-1)]) + "…"
	}
	if active {
		return styles.AgentTool.Render(styles.SelectorCursor) + styles.SelectorItemActive.Render(text)
	}
	return "  " + styles.SelectorItem.Render(text)
}
