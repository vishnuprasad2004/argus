package kubernetes

type ContextInfo struct {
	Name      string
	Cluster   string
	Namespace string
	IsCurrent bool
}
