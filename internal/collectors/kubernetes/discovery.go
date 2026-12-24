// Package kubernetes defines the resource-discovery boundary used by the TUI.
// It intentionally contains no Kubernetes client or discovery implementation.
package kubernetes

import (
	"context"
	"k8s.io/client-go/tools/clientcmd"
	"fmt"
	"sort"
)

type Namespace struct {
	Name   string
	Status string
}

type Pod struct {
	Name            string
	Status          string
	ReadyContainers int
	RestartCount    int
}

type Container struct {
	Name         string
	Image        string
	State        string
	Ready        bool
	RestartCount int
}

type Target struct {
	Context   ContextInfo
	Namespace Namespace
	Pod       Pod
	Container Container
}

// Discovery lists resources for the selected parent resource. Implementations
// should honor ctx and return errors suitable for display and retry.
type Discovery interface {
	ListContexts(context.Context) ([]ContextInfo, error)
	ListNamespaces(context.Context, string) ([]Namespace, error)
	ListPods(context.Context, string, string) ([]Pod, error)
	ListContainers(context.Context, string, string, string) ([]Container, error)
}

type KunernetesDiscovery struct {}

func (d *KunernetesDiscovery) ListContexts(ctx context.Context) ([]ContextInfo, error) {
	// 1. Set up default loading rules (checks KUBECONFIG env var, then ~/.kube/config)
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	configOverrides := &clientcmd.ConfigOverrides{}
	kubeConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, configOverrides)
	rawConfig, err := kubeConfig.RawConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to load kubeconfig: %w", err)
	}
	contexts := make(
        []ContextInfo, 0, len(rawConfig.Contexts),
    )

	for name, kubeContext := range rawConfig.Contexts {
		contexts = append(contexts, ContextInfo{
			Name:      name,
			Cluster:   kubeContext.Cluster,
			Namespace: kubeContext.Namespace,
			IsCurrent: name == rawConfig.CurrentContext,
		})
	}

	// sort contexts by name for consistent display
	sort.Slice(contexts, func(i, j int) bool { // O(N log N)
        return contexts[i].Name < contexts[j].Name
    })

    if err := ctx.Err(); err != nil {
        return nil, err
    }
	return contexts, nil
}
