package screens

import (
	"context"

	k8s "github.com/vishnuprasad2004/argus/internal/collectors/kubernetes"
)

// KubernetesPreviewDiscovery supplies static examples only. The selector marks
// these values as a development preview; they are never a cluster connection.
type KubernetesPreviewDiscovery struct{}

func NewKubernetesPreviewDiscovery() KubernetesPreviewDiscovery { return KubernetesPreviewDiscovery{} }

func (KubernetesPreviewDiscovery) ListContexts(context.Context) ([]k8s.ContextInfo, error) {
	return []k8s.ContextInfo{{Name: "preview-context", Cluster: "preview-cluster", Namespace: "default", IsCurrent: true}}, nil
}
func (KubernetesPreviewDiscovery) ListNamespaces(context.Context, string) ([]k8s.Namespace, error) {
	return []k8s.Namespace{{Name: "default", Status: "Active"}, {Name: "payments", Status: "Active"}}, nil
}
func (KubernetesPreviewDiscovery) ListPods(context.Context, string, string) ([]k8s.Pod, error) {
	return []k8s.Pod{{Name: "payments-api-preview", Phase: "Running", Status: "Running", ReadyContainers: 2, RestartCount: 1}, {Name: "payments-worker-preview", Phase: "Pending", Status: "Pending"}}, nil
}
func (KubernetesPreviewDiscovery) ListContainers(context.Context, string, string, string) ([]k8s.Container, error) {
	return []k8s.Container{{Name: "api", Kind: "Container", Image: "example.invalid/payments-api:preview", State: "Running", Ready: true, RestartCount: 1}, {Name: "sidecar", Kind: "Container", Image: "example.invalid/sidecar:preview", State: "Running", Ready: true}}, nil
}
