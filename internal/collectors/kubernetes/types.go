package kubernetes

type ContextInfo struct {
	Name      string
	Cluster   string
	Namespace string
	IsCurrent bool
}

type KubernetesCollector struct {
	// clientset remains opaque until the Kubernetes client implementation and
	// its dependency are added. The selection frontend uses Discovery instead.
	clientset   any
	contextName string
}
