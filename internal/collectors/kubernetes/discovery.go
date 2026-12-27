package kubernetes

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type Namespace struct {
	Name      string
	Status    string
	CreatedAt time.Time
}

type Pod struct {
	Name            string
	CreatedAt       time.Time
	Phase           string
	Status          string
	ReadyContainers int
	RestartCount    int
}

type Container struct {
	Name         string
	Kind         string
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

// ListContexts reads local kubeconfig data only; it does not contact clusters.
func (c *KubernetesCollector) ListContexts(ctx context.Context) ([]ContextInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config, err := c.loadConfig()
	if err != nil {
		return nil, err
	}
	contexts := make([]ContextInfo, 0, len(config.Contexts))
	for name, kubeContext := range config.Contexts {
		if kubeContext == nil {
			continue
		}
		contexts = append(contexts, ContextInfo{
			Name:      name,
			Cluster:   kubeContext.Cluster,
			Namespace: kubeContext.Namespace,
			IsCurrent: name == config.CurrentContext,
		})
	}
	sort.Slice(contexts, func(i, j int) bool { return contexts[i].Name < contexts[j].Name })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return contexts, nil
}

func (c *KubernetesCollector) ListNamespaces(ctx context.Context, contextName string) ([]Namespace, error) {
	client, config, err := c.clientForContext(ctx, contextName)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := c.requestContext(ctx)
	defer cancel()
	list, err := client.CoreV1().Namespaces().List(requestCtx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsForbidden(err) {
			configured := config.Contexts[contextName].Namespace
			if configured != "" {
				return []Namespace{{Name: configured, Status: "Configured; namespace listing is forbidden"}}, nil
			}
			return nil, fmt.Errorf("cannot list namespaces in context %q (RBAC forbids it); configure a default namespace in kubeconfig or ask an administrator for namespace list access: %w", contextName, err)
		}
		return nil, resourceError("list namespaces", contextName, err)
	}
	namespaces := make([]Namespace, 0, len(list.Items))
	for _, namespace := range list.Items {
		namespaces = append(namespaces, Namespace{Name: namespace.Name, Status: string(namespace.Status.Phase), CreatedAt: namespace.CreationTimestamp.Time})
	}
	sort.Slice(namespaces, func(i, j int) bool { return namespaces[i].Name < namespaces[j].Name })
	return namespaces, nil
}

func (c *KubernetesCollector) ListPods(ctx context.Context, contextName, namespace string) ([]Pod, error) {
	if strings.TrimSpace(namespace) == "" {
		return nil, fmt.Errorf("namespace is empty; select a namespace before listing pods")
	}
	client, _, err := c.clientForContext(ctx, contextName)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := c.requestContext(ctx)
	defer cancel()
	list, err := client.CoreV1().Pods(namespace).List(requestCtx, metav1.ListOptions{})
	if err != nil {
		return nil, resourceError(fmt.Sprintf("list pods in namespace %q", namespace), contextName, err)
	}
	pods := make([]Pod, 0, len(list.Items))
	for i := range list.Items {
		item := &list.Items[i]
		ready := 0
		for _, status := range item.Status.ContainerStatuses {
			if status.Ready {
				ready++
			}
		}
		pods = append(pods, Pod{
			Name: item.Name, CreatedAt: item.CreationTimestamp.Time, Phase: string(item.Status.Phase), Status: podRuntimeStatus(item),
			ReadyContainers: ready, RestartCount: totalRestarts(item),
		})
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	return pods, nil
}

func (c *KubernetesCollector) ListContainers(ctx context.Context, contextName, namespace, podName string) ([]Container, error) {
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(podName) == "" {
		return nil, fmt.Errorf("namespace and pod are required to list containers")
	}
	client, _, err := c.clientForContext(ctx, contextName)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := c.requestContext(ctx)
	defer cancel()
	pod, err := client.CoreV1().Pods(namespace).Get(requestCtx, podName, metav1.GetOptions{})
	if err != nil {
		return nil, resourceError(fmt.Sprintf("get pod %q in namespace %q", podName, namespace), contextName, err)
	}
	containers := make([]Container, 0, len(pod.Spec.InitContainers)+len(pod.Spec.Containers)+len(pod.Spec.EphemeralContainers))
	for _, spec := range pod.Spec.InitContainers {
		containers = append(containers, containerFromSpec(spec.Name, "Init", spec.Image, pod.Status.InitContainerStatuses))
	}
	for _, spec := range pod.Spec.Containers {
		containers = append(containers, containerFromSpec(spec.Name, "Container", spec.Image, pod.Status.ContainerStatuses))
	}
	for _, spec := range pod.Spec.EphemeralContainers {
		containers = append(containers, containerFromSpec(spec.Name, "Ephemeral", spec.Image, pod.Status.EphemeralContainerStatuses))
	}
	sort.Slice(containers, func(i, j int) bool {
		left, right := containerKindOrder(containers[i].Kind), containerKindOrder(containers[j].Kind)
		if left != right {
			return left < right
		}
		return containers[i].Name < containers[j].Name
	})
	return containers, nil
}

func containerFromSpec(name, kind, image string, statuses []corev1.ContainerStatus) Container {
	result := Container{Name: name, Kind: kind, Image: image, State: "Unknown (status unavailable)"}
	for _, status := range statuses {
		if status.Name != name {
			continue
		}
		result.Ready = status.Ready
		result.RestartCount = int(status.RestartCount)
		switch {
		case status.State.Waiting != nil:
			if status.State.Waiting.Reason != "" {
				result.State = "Waiting: " + status.State.Waiting.Reason
			} else {
				result.State = "Waiting"
			}
		case status.State.Running != nil:
			result.State = "Running"
		case status.State.Terminated != nil:
			terminated := status.State.Terminated
			reason := terminated.Reason
			if reason == "" {
				reason = "completed"
			}
			result.State = fmt.Sprintf("Terminated: %s (exit %d)", reason, terminated.ExitCode)
		default:
			result.State = "Unknown (status unavailable)"
		}
		break
	}
	return result
}

func containerKindOrder(kind string) int {
	switch kind {
	case "Init":
		return 0
	case "Container":
		return 1
	case "Ephemeral":
		return 2
	default:
		return 3
	}
}

func totalRestarts(pod *corev1.Pod) int {
	total := 0
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses} {
		for _, status := range statuses {
			total += int(status.RestartCount)
		}
	}
	return total
}

func podRuntimeStatus(pod *corev1.Pod) string {
	if pod.Status.Reason != "" {
		return pod.Status.Reason
	}
	allStatuses := [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses}
	for _, statuses := range allStatuses {
		for _, status := range statuses {
			if status.State.Waiting != nil && status.State.Waiting.Reason != "" {
				return status.State.Waiting.Reason
			}
		}
	}
	for group, statuses := range allStatuses {
		for _, status := range statuses {
			if terminated := status.State.Terminated; terminated != nil && terminated.Reason != "" {
				// A successful init container is expected on a running pod.
				if group == 0 && terminated.ExitCode == 0 {
					continue
				}
				return terminated.Reason
			}
		}
	}
	if pod.Status.Phase == "" {
		return "Unknown"
	}
	return string(pod.Status.Phase)
}

func resourceError(operation, contextName string, err error) error {
	switch {
	case apierrors.IsForbidden(err):
		return fmt.Errorf("cannot %s in context %q: Kubernetes RBAC denied access; grant the required read-only permission: %w", operation, contextName, err)
	case apierrors.IsUnauthorized(err):
		return fmt.Errorf("cannot %s in context %q: authentication failed; check kubeconfig credentials or exec plugin: %w", operation, contextName, err)
	case apierrors.IsNotFound(err):
		return fmt.Errorf("cannot %s in context %q: resource was not found or was deleted: %w", operation, contextName, err)
	default:
		return fmt.Errorf("cannot %s in context %q: %w", operation, contextName, err)
	}
}
