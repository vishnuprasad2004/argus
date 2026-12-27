package kubernetes

import (
	"context"
	"fmt"
	"sync"
	"time"

	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const discoveryRequestTimeout = 15 * time.Second

// KubernetesCollector implements read-only kubeconfig based discovery. Client
// sets are cached per context; client-go handles standard auth and exec plugins.
type KubernetesCollector struct {
	loadingRules *clientcmd.ClientConfigLoadingRules
	mu           sync.Mutex
	clients      map[string]k8sclient.Interface
	timeout      time.Duration
}

var _ Discovery = (*KubernetesCollector)(nil)

// NewKubernetesCollector creates a collector using client-go's standard
// KUBECONFIG and ~/.kube/config loading rules. It does not contact the cluster.
func NewKubernetesCollector() *KubernetesCollector {
	return &KubernetesCollector{
		loadingRules: clientcmd.NewDefaultClientConfigLoadingRules(),
		clients:      make(map[string]k8sclient.Interface),
		timeout:      discoveryRequestTimeout,
	}
}

func (c *KubernetesCollector) loadConfig() (*clientcmdapi.Config, error) {
	if c.loadingRules == nil {
		return nil, fmt.Errorf("kubeconfig loader is not initialized")
	}
	config, err := c.loadingRules.Load()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig (check KUBECONFIG and ~/.kube/config): %w", err)
	}
	if len(config.Contexts) == 0 {
		return nil, fmt.Errorf("no Kubernetes contexts found in kubeconfig; configure KUBECONFIG or ~/.kube/config")
	}
	return config, nil
}

func (c *KubernetesCollector) clientForContext(ctx context.Context, contextName string) (k8sclient.Interface, *clientcmdapi.Config, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	config, err := c.loadConfig()
	if err != nil {
		return nil, nil, err
	}
	kubeContext, ok := config.Contexts[contextName]
	if !ok || kubeContext == nil {
		return nil, nil, fmt.Errorf("Kubernetes context %q was not found in kubeconfig", contextName)
	}
	if _, ok := config.Clusters[kubeContext.Cluster]; !ok {
		return nil, nil, fmt.Errorf("Kubernetes context %q references missing cluster %q", contextName, kubeContext.Cluster)
	}

	c.mu.Lock()
	client := c.clients[contextName]
	c.mu.Unlock()
	if client != nil {
		return client, config, nil
	}

	contextConfig := clientcmd.NewNonInteractiveClientConfig(*config, contextName, &clientcmd.ConfigOverrides{}, c.loadingRules)
	restConfig, err := contextConfig.ClientConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("configure Kubernetes context %q: %w", contextName, err)
	}
	client, err = k8sclient.NewForConfig(restConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("create Kubernetes client for context %q: %w", contextName, err)
	}

	c.mu.Lock()
	if existing := c.clients[contextName]; existing != nil {
		client = existing
	} else {
		c.clients[contextName] = client
	}
	c.mu.Unlock()
	return client, config, nil
}

func (c *KubernetesCollector) requestContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = discoveryRequestTimeout
	}
	return context.WithTimeout(parent, timeout)
}
