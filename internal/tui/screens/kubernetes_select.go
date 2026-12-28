package screens

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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
	screenID   int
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
	loadCtx    context.Context
	cancelLoad context.CancelFunc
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
	ctx, cancel := context.WithCancel(context.Background())
	return KubernetesSelectModel{
		loadCtx: ctx, cancelLoad: cancel,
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
	ctx, screenID := m.loadCtx, m.spinner.ID()
	return func() tea.Msg {
		msg := kubernetesResourcesMsg{screenID: screenID, generation: gen, stage: stage}
		if discovery == nil {
			msg.err = fmt.Errorf("Kubernetes discovery is not connected")
			return msg
		}
		var err error
		switch stage {
		case kubernetesContexts:
			msg.contexts, err = discovery.ListContexts(ctx)
		case kubernetesNamespaces:
			msg.namespaces, err = discovery.ListNamespaces(ctx, selected.Context.Name)
		case kubernetesPods:
			msg.pods, err = discovery.ListPods(ctx, selected.Context.Name, selected.Namespace.Name)
		case kubernetesContainers:
			msg.containers, err = discovery.ListContainers(ctx, selected.Context.Name, selected.Namespace.Name, selected.Pod.Name)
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
		if !m.loading || msg.screenID != m.spinner.ID() || msg.generation != m.generation || msg.stage != m.stage {
			return m, nil
		}
		m.CancelLoad()
		m.loading, m.err, m.cursor, m.offset = false, msg.err, 0, 0
		m.contexts, m.namespaces, m.pods, m.containers = msg.contexts, msg.namespaces, msg.pods, msg.containers
		return m, nil
	case tea.KeyMsg:
		key := msg.String()
		if key == "enter" && m.stage == kubernetesConfirmation && !m.preview {
			target := m.selected
			return m, func() tea.Msg { return SwitchToKubernetesWorkspace{Target: target} }
		}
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
				m.CancelLoad()
				m.loading = false
				return m, func() tea.Msg { return SwitchToSourceSelect{} }
			}
			m.stage--
			m.filter.SetValue("")
			return m.beginLoad()
		}
		if key == "f" && !m.loading && m.err == nil && m.stage != kubernetesConfirmation {
			m.filtering = true
			return m, m.filter.Focus()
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
		if m.filtering {
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			return m, cmd
		}
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m KubernetesSelectModel) beginLoad() (tea.Model, tea.Cmd) {
	m.CancelLoad()
	m.loadCtx, m.cancelLoad = context.WithCancel(context.Background())
	m.spinner = spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(styles.AgentTool))
	m.generation++
	m.loading, m.err, m.cursor, m.offset = true, nil, 0, 0
	return m, tea.Batch(m.spinner.Tick, m.fetch())
}

// CancelLoad stops the outstanding discovery request when leaving the screen.
func (m KubernetesSelectModel) CancelLoad() {
	if m.cancelLoad != nil {
		m.cancelLoad()
	}
}

func (m *KubernetesSelectModel) selectCurrent() {
	index := m.filteredIndex(m.cursor)
	switch m.stage {
	case kubernetesContexts:
		m.selected.Context = m.contexts[index]
		m.selected.Namespace = k8s.Namespace{}
		m.selected.Pod = k8s.Pod{}
		m.selected.Container = k8s.Container{}
		m.namespaces, m.pods, m.containers = nil, nil, nil
		m.stage = kubernetesNamespaces
	case kubernetesNamespaces:
		m.selected.Namespace = m.namespaces[index]
		m.selected.Pod = k8s.Pod{}
		m.selected.Container = k8s.Container{}
		m.pods, m.containers = nil, nil
		m.stage = kubernetesPods
	case kubernetesPods:
		m.selected.Pod = m.pods[index]
		m.selected.Container = k8s.Container{}
		m.containers = nil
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
		return p.Name + " " + p.Phase + " " + p.Status
	case kubernetesContainers:
		c := m.containers[i]
		return c.Name + " " + c.Kind + " " + c.Image + " " + c.State
	}
	return ""
}

func (m *KubernetesSelectModel) keepCursorVisible() {
	rows := m.visibleRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
}

func (m KubernetesSelectModel) visibleRows() int {
	reserved := 6 // title, progress, filter, count, table header and controls
	if m.preview {
		reserved++
	}
	return max(1, m.height-reserved)
}

func (m KubernetesSelectModel) View() string {
	width := max(1, m.width)
	titles := [...]string{"Select Kubernetes Context", "Select Namespace", "Select Pod", "Select Container", "Selected Kubernetes Target"}
	stages := [...]string{"Context", "Namespace", "Pod", "Container", "Review"}
	var lines []string
	lines = append(lines, styles.Title.Render(titles[m.stage]))
	if m.preview {
		lines = append(lines, styles.LogWarn.Render("DEVELOPMENT PREVIEW — no cluster connection"))
	}

	progress := fmt.Sprintf("%d/5  %s", m.stage+1, stages[m.stage])
	if width >= 58 {
		steps := make([]string, len(stages))
		for i, label := range stages {
			switch {
			case i < int(m.stage):
				steps[i] = styles.AgentTool.Render("✓ " + label)
			case i == int(m.stage):
				steps[i] = styles.Title.Render(label)
			default:
				steps[i] = styles.Muted.Render(label)
			}
		}
		progress = strings.Join(steps, "  ›  ")
	}
	lines = append(lines, progress)
	target := m.selected
	if m.stage == kubernetesConfirmation {
		lines = append(lines,
			"Context    "+target.Context.Name+" ("+target.Context.Cluster+")",
			"Namespace  "+target.Namespace.Name+statusLabel(target.Namespace.Status, namespaceStatusDot(target.Namespace.Status)),
			"Pod        "+target.Pod.Name+" · "+target.Pod.Phase+statusLabel(target.Pod.Status, runtimeStatusDot(target.Pod.Status)),
			"Container  "+target.Container.Name+" · "+target.Container.Kind,
			"Image      "+target.Container.Image,
			"State      "+runtimeStatusDot(target.Container.State)+target.Container.State,
			fmt.Sprintf("Ready      %t   Restarts %d", target.Container.Ready, target.Container.RestartCount),
		)
		controls := "Enter investigate   Esc back"
		if m.preview {
			controls = "Esc back   Live logs require a real Kubernetes target"
		}
		lines = append(lines, styles.Muted.Render(controls))
	} else {
		filterLine := styles.Muted.Render("/ Filter resources")
		if m.filtering {
			filter := m.filter
			filter.Width = max(1, width-3)
			filterLine = filter.View()
		} else if value := m.filter.Value(); value != "" {
			filterLine = styles.AgentTool.Render("/ " + value)
		} else if m.stage > kubernetesContexts {
			path := target.Context.Name
			if m.stage >= kubernetesPods {
				path += " / " + target.Namespace.Name
			}
			if m.stage >= kubernetesContainers {
				path += " / " + target.Pod.Name
			}
			filterLine = styles.AgentTool.Render(path)
		}
		lines = append(lines, filterLine)
		controls := "↑↓ / j k Move   Enter Select   f Filter   r Refresh   Esc Back"
		if width < 58 {
			controls = "↑↓ Enter  f Filter  r  Esc"
		}
		if m.filtering {
			controls = "Enter Apply filter   Esc Clear"
		}
		switch {
		case m.loading:
			lines = append(lines, m.spinner.View()+" Loading resources…")
		case m.err != nil:
			errorText := strings.Join(strings.Fields(ansi.Strip(m.err.Error())), " ")
			for _, line := range strings.Split(ansi.Hardwrap(errorText, width, false), "\n") {
				lines = append(lines, styles.LogError.Render(line))
			}
			controls = "r Retry   Esc Back"
		default:
			indices := m.filteredIndices()
			if len(indices) == 0 {
				message := "No resources found. Press r to refresh."
				if strings.TrimSpace(m.filter.Value()) != "" {
					message = "No matching resources. Press f to change the filter."
				}
				lines = append(lines, styles.Base.Render(message))
			} else {
				end := min(len(indices), m.offset+m.visibleRows())
				lines = append(lines, styles.Muted.Render(fmt.Sprintf("%d–%d of %d", m.offset+1, end, len(indices))))
				columns := m.tableColumns(width)
				lines = append(lines, styles.AgentTool.Bold(true).Render(renderSelectorRow(columns, nil, "  ", "")))
				now := time.Now()
				for row := m.offset; row < end; row++ {
					cells := m.tableCells(indices[row], now)
					dot := m.tableStatusDot(indices[row])
					if row == m.cursor {
						line := renderSelectorRow(columns, cells, styles.SelectorCursor, dot)
						lines = append(lines, styles.SelectorItemActive.Background(styles.ColorSurface).Render(line))
					} else {
						lines = append(lines, styles.Base.Render(renderSelectorRow(columns, cells, "  ", dot)))
					}
				}
			}
		}
		lines = append(lines, styles.Muted.Render(controls))
	}
	// Keep the controls visible even when a long error or a short terminal
	// leaves too little room for the full body.
	budget := m.height
	if len(lines) > budget && budget >= 2 {
		lines[budget-1] = lines[len(lines)-1]
		lines = lines[:budget]
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "…")
	}
	return strings.Join(lines, "\n")
}

func (m KubernetesSelectModel) tableColumns(width int) []selectorColumn {
	var columns []selectorColumn
	switch m.stage {
	case kubernetesContexts:
		columns = []selectorColumn{{"Context", 16}, {"Current", 7}, {"Cluster", 18}, {"Namespace", 14}}
	case kubernetesNamespaces:
		columns = []selectorColumn{{"Namespace", 16}, {"Status", 22}, {"Age", 6}}
	case kubernetesPods:
		columns = []selectorColumn{{"Pod", 16}, {"Status", 19}, {"Ready", 5}, {"Restarts", 8}, {"Age", 6}, {"Phase", 10}, {"Namespace", 14}}
	case kubernetesContainers:
		columns = []selectorColumn{{"Container", 16}, {"State", 23}, {"Ready", 5}, {"Restarts", 8}, {"Kind", 10}, {"Image", 20}}
	}
	return fitSelectorColumns(columns, width)
}

func (m KubernetesSelectModel) tableCells(i int, now time.Time) []string {
	switch m.stage {
	case kubernetesContexts:
		c := m.contexts[i]
		current := "—"
		if c.IsCurrent {
			current = "Yes"
		}
		return []string{c.Name, current, c.Cluster, c.Namespace}
	case kubernetesNamespaces:
		n := m.namespaces[i]
		return []string{n.Name, n.Status, kubernetesAge(n.CreatedAt, now)}
	case kubernetesPods:
		p := m.pods[i]
		return []string{p.Name, p.Status, fmt.Sprint(p.ReadyContainers), fmt.Sprint(p.RestartCount), kubernetesAge(p.CreatedAt, now), p.Phase, m.selected.Namespace.Name}
	case kubernetesContainers:
		c := m.containers[i]
		ready := "No"
		if c.Ready {
			ready = "Yes"
		}
		return []string{c.Name, c.State, ready, fmt.Sprint(c.RestartCount), c.Kind, c.Image}
	}
	return nil
}

func kubernetesAge(created, now time.Time) string {
	if created.IsZero() {
		return "—"
	}
	age := max(0, now.Sub(created))
	switch {
	case age >= 24*time.Hour:
		return fmt.Sprintf("%dd", age/(24*time.Hour))
	case age >= time.Hour:
		return fmt.Sprintf("%dh", age/time.Hour)
	case age >= time.Minute:
		return fmt.Sprintf("%dm", age/time.Minute)
	default:
		return fmt.Sprintf("%ds", age/time.Second)
	}
}

func (m KubernetesSelectModel) tableStatusDot(i int) string {
	switch m.stage {
	case kubernetesContexts:
		// Current describes kubeconfig selection, not cluster health.
		if m.contexts[i].IsCurrent {
			return styles.StatusDot(true)
		}
	case kubernetesNamespaces:
		return namespaceStatusDot(m.namespaces[i].Status)
	case kubernetesPods:
		return runtimeStatusDot(m.pods[i].Status)
	case kubernetesContainers:
		return runtimeStatusDot(m.containers[i].State)
	}
	return ""
}

func namespaceStatusDot(status string) string {
	switch status {
	case "Active", "Inactive", "Terminating":
		return styles.StatusDot(status == "Active") + " "
	}
	return ""
}

func runtimeStatusDot(status string) string {
	if status == "" || strings.HasPrefix(status, "Unknown") {
		return ""
	}
	return styles.StatusDot(status == "Running") + " "
}

func statusLabel(status, dot string) string {
	if status == "" {
		return ""
	}
	return " · " + dot + status
}
