package screens

import (
	"github.com/tmc/langchaingo/llms/googleai"
	"github.com/vishnuprasad2004/argus/internal/collectors/docker"
	k8s "github.com/vishnuprasad2004/argus/internal/collectors/kubernetes"
)

type SwitchToSourceSelect struct{}

type SwitchToKubernetesSelect struct{}

type SwitchToKubernetesWorkspace struct{ Target k8s.Target }

type BackToKubernetesTarget struct{}

type SwitchToContainerSelect struct {
	Source string
}

// SwitchToChat — removed Collector interface{}, use concrete types
type SwitchToChat struct {
	Target docker.ContainerTarget // the selected container
	LLM    *googleai.GoogleAI     // passed through so chat screen can use it
}
