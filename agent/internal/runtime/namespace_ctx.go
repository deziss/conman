package runtime

import "context"

type namespaceKey struct{}

// WithNamespace pins a containerd namespace on ctx. Provider calls use it
// instead of the container-ID index, which is how the agent's ?ns= query
// parameter reaches the runtime. Docker and Podman ignore it.
func WithNamespace(ctx context.Context, ns string) context.Context {
	if ns == "" {
		return ctx
	}
	return context.WithValue(ctx, namespaceKey{}, ns)
}

// NamespaceFromContext returns the namespace pinned by WithNamespace, if any.
func NamespaceFromContext(ctx context.Context) (string, bool) {
	ns, ok := ctx.Value(namespaceKey{}).(string)
	return ns, ok && ns != ""
}
