package tui

import (
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/config"
	k8s "github.com/vishnuprasad2004/argus/internal/collectors/kubernetes"
	"github.com/vishnuprasad2004/argus/internal/tui/screens"
)

type Screen int

const (
	ScreenWizard	Screen = iota
	ScreenWelcome
	ScreenSourceSelect
	ScreenContainerSelect
	ScreenKubernetesSelect
	ScreenProcessSetup
	ScreenProcessChat
	ScreenFileSetup 
  ScreenFileChat
	ScreenChat
	ScreenKubernetesWorkspace
)

type RootModel struct {
	screen int
	width  int
	height int

	welcome         screens.WelcomeModel
	sourceSelect    screens.SourceSelectModel
	containerSelect screens.ContainerSelectModel
	kubernetesSelect screens.KubernetesSelectModel
	kubernetesWorkspace screens.KubernetesWorkspaceModel
	processSetup    screens.ProcessSetupModel  // ← was missing
	processChat     screens.ProcessChatModel
	wizard screens.SetupWizardModel

	fileSetup screens.FileSetupModel
	fileChat  screens.FileChatModel

	chat            screens.ChatModel
	llm             *agents.GeminiClient
	kubernetesDiscovery k8s.Discovery
}

// NewRootModelWithKubernetesDiscovery allows an application integration to
// provide a real collector without coupling this frontend to its client.
func NewRootModelWithKubernetesDiscovery(llm *agents.GeminiClient, discovery k8s.Discovery) RootModel {
	m := NewRootModel(llm)
	m.kubernetesDiscovery = discovery
	return m
}

func (m RootModel) newSourceSelectModel() screens.SourceSelectModel {
	preview := os.Getenv("ARGUS_K8S_PREVIEW") == "1"
	return screens.NewSourceSelectModel(preview)
}

func NewRootModel(llm *agents.GeminiClient) RootModel {
	// show wizard on first run, welcome screen otherwise
	if config.IsFirstRun() {
		return RootModel{
			screen: int(ScreenWizard),
			wizard: screens.NewSetupWizardModel(),
			llm:    llm,
		}
	}

	return RootModel{
		screen:  int(ScreenWelcome),
		welcome: screens.NewWelcomeModel(),
		llm:     llm,
	}
}

func (m RootModel) Init() tea.Cmd {
	return tea.Batch(
		m.welcome.Init(),
		tea.WindowSize(),
	)
}

func (m RootModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		m.width  = msg.Width
		m.height = msg.Height
		// forward resize to whichever screen is active
		switch Screen(m.screen) {
		case ScreenProcessSetup:
			updated, cmd := m.processSetup.Update(msg)
			m.processSetup = updated.(screens.ProcessSetupModel)
			return m, cmd
		case ScreenContainerSelect:
			updated, cmd := m.containerSelect.Update(msg)
			m.containerSelect = updated.(screens.ContainerSelectModel)
			return m, cmd
		case ScreenChat:
			newModel, cmd := m.chat.Update(msg)
			m.chat = newModel.(screens.ChatModel)
			return m, cmd
		case ScreenProcessChat:
			newModel, cmd := m.processChat.Update(msg)
			m.processChat = newModel.(screens.ProcessChatModel)
			return m, cmd
		case ScreenFileChat:                         
      newModel, cmd := m.fileChat.Update(msg)
      m.fileChat = newModel.(screens.FileChatModel)
      return m, cmd
		case ScreenKubernetesSelect:
			newModel, cmd := m.kubernetesSelect.Update(msg)
			m.kubernetesSelect = newModel.(screens.KubernetesSelectModel)
			return m, cmd
		case ScreenKubernetesWorkspace:
			return m.updateKubernetesWorkspace(msg)
		}
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			if Screen(m.screen) == ScreenFileChat || Screen(m.screen) == ScreenProcessChat {
				break // let the active workspace cancel the request or close itself
			}
			if Screen(m.screen) == ScreenKubernetesWorkspace {
				return m.updateKubernetesWorkspace(msg)
			}
			if Screen(m.screen) == ScreenKubernetesSelect {
				m.kubernetesSelect.CancelLoad()
			}
			return m, tea.Quit
		}

	// ── screen transitions ────────────────────────────────────────────

	case screens.WizardDoneMsg:
		m.screen  = int(ScreenWelcome)
		m.welcome = screens.NewWelcomeModel()
		return m, m.welcome.Init()

	case screens.SwitchToSourceSelect:
		m.screen = int(ScreenSourceSelect)
		m.sourceSelect = m.newSourceSelectModel()
		return m, m.sourceSelect.Init()

	case screens.SwitchToKubernetesSelect:
		discovery, preview := m.kubernetesDiscovery, os.Getenv("ARGUS_K8S_PREVIEW") == "1"
		if preview {
			discovery = screens.NewKubernetesPreviewDiscovery()
		}
		m.screen = int(ScreenKubernetesSelect)
		m.kubernetesSelect = screens.NewKubernetesSelectModel(discovery, preview)
		if m.width > 0 && m.height > 0 {
			sized, _ := m.kubernetesSelect.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
			m.kubernetesSelect = sized.(screens.KubernetesSelectModel)
		}
		return m, m.kubernetesSelect.Init()

	case screens.SwitchToKubernetesWorkspace:
		if Screen(m.screen) != ScreenKubernetesSelect {
			return m, nil
		}
		source, ok := m.kubernetesDiscovery.(screens.KubernetesLogSource)
		if !ok {
			return m, nil
		}
		m.kubernetesSelect.CancelLoad()
		m.screen = int(ScreenKubernetesWorkspace)
		m.kubernetesWorkspace = screens.NewKubernetesWorkspaceModel(msg.Target, source, m.llm)
		init := m.kubernetesWorkspace.Init()
		if m.width > 0 && m.height > 0 {
			sized, start := m.kubernetesWorkspace.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
			m.kubernetesWorkspace = sized.(screens.KubernetesWorkspaceModel)
			return m, tea.Batch(init, start)
		}
		return m, init

	case screens.BackToKubernetesTarget:
		if Screen(m.screen) != ScreenKubernetesWorkspace {
			return m, nil
		}
		m.kubernetesWorkspace.Close()
		m.kubernetesWorkspace = screens.KubernetesWorkspaceModel{}
		m.screen = int(ScreenKubernetesSelect)
		if m.width > 0 && m.height > 0 {
			sized, _ := m.kubernetesSelect.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
			m.kubernetesSelect = sized.(screens.KubernetesSelectModel)
		}
		return m, nil

	case screens.SwitchToContainerSelect:
    switch msg.Source {
    case "process":
        m.screen = int(ScreenProcessSetup)
        m.processSetup = screens.NewProcessSetupModel()
        if m.width > 0 && m.height > 0 {
            sized, _ := m.processSetup.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
            m.processSetup = sized.(screens.ProcessSetupModel)
        }
        return m, m.processSetup.Init()
    case "file":           // ← new
        m.screen = int(ScreenFileSetup)
        m.fileSetup = screens.NewFileSetupModel()
        return m, m.fileSetup.Init()
    default:
        m.screen = int(ScreenContainerSelect)
        m.containerSelect = screens.NewContainerSelectModel(msg.Source)
        if m.width > 0 && m.height > 0 {
            sized, _ := m.containerSelect.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
            m.containerSelect = sized.(screens.ContainerSelectModel)
        }
        return m, m.containerSelect.Init()
    }

	case screens.SwitchToFileChat:
    m.screen = int(ScreenFileChat)
    m.fileChat = screens.NewFileChatModel(
        msg.Collector, msg.FullFile, msg.TailLines, m.llm)
    return m, m.fileChat.Init()


	case screens.SwitchToProcessChat:
		m.screen = int(ScreenProcessChat)
		m.processChat = screens.NewProcessChatModel(msg.Command, m.llm)
		return m, m.processChat.Init()

	case screens.SwitchToChat:
		m.screen = int(ScreenChat)
		m.chat = screens.NewChatModel(msg.Target, m.llm)
		return m, m.chat.Init()
	}

	// ── delegate to active screen ─────────────────────────────────────

	switch Screen(m.screen) {
	case ScreenWizard:
		newModel, cmd := m.wizard.Update(msg)
		m.wizard = newModel.(screens.SetupWizardModel)
		return m, cmd
	case ScreenWelcome:
		newModel, cmd := m.welcome.Update(msg)
		m.welcome = newModel.(screens.WelcomeModel)
		return m, cmd

	case ScreenSourceSelect:
		newModel, cmd := m.sourceSelect.Update(msg)
		m.sourceSelect = newModel.(screens.SourceSelectModel)
		return m, cmd

	case ScreenContainerSelect:
		newModel, cmd := m.containerSelect.Update(msg)
		m.containerSelect = newModel.(screens.ContainerSelectModel)
		return m, cmd

	case ScreenKubernetesSelect:
		newModel, cmd := m.kubernetesSelect.Update(msg)
		m.kubernetesSelect = newModel.(screens.KubernetesSelectModel)
		return m, cmd
	case ScreenKubernetesWorkspace:
		return m.updateKubernetesWorkspace(msg)

	case ScreenProcessSetup:  // ← was missing
		newModel, cmd := m.processSetup.Update(msg)
		m.processSetup = newModel.(screens.ProcessSetupModel)
		return m, cmd

	case ScreenProcessChat:
		newModel, cmd := m.processChat.Update(msg)
		m.processChat = newModel.(screens.ProcessChatModel)
		return m, cmd

	case ScreenChat:
		newModel, cmd := m.chat.Update(msg)
		m.chat = newModel.(screens.ChatModel)
		return m, cmd
	
	case ScreenFileSetup:
    newModel, cmd := m.fileSetup.Update(msg)
    m.fileSetup = newModel.(screens.FileSetupModel)
    return m, cmd

	case ScreenFileChat:
		newModel, cmd := m.fileChat.Update(msg)
		m.fileChat = newModel.(screens.FileChatModel)
		return m, cmd
	}

	return m, nil
}

func (m RootModel) updateKubernetesWorkspace(msg tea.Msg) (tea.Model, tea.Cmd) {
	updated, cmd := m.kubernetesWorkspace.Update(msg)
	m.kubernetesWorkspace = updated.(screens.KubernetesWorkspaceModel)
	return m, cmd
}

func (m RootModel) View() string {
	switch Screen(m.screen) {
	case ScreenWizard:
		return m.wizard.View()
	case ScreenWelcome:
		return m.welcome.View()
	case ScreenSourceSelect:
		return m.sourceSelect.View()
	case ScreenContainerSelect:
		return m.containerSelect.View()
	case ScreenKubernetesSelect:
		return m.kubernetesSelect.View()
	case ScreenKubernetesWorkspace:
		return m.kubernetesWorkspace.View()
	case ScreenProcessSetup:  // ← was missing
		return m.processSetup.View()
	case ScreenProcessChat:
		return m.processChat.View()
	case ScreenChat:
		return m.chat.View()
	case ScreenFileSetup:
    return m.fileSetup.View()
	case ScreenFileChat:
    return m.fileChat.View()
	}
	return ""
}
