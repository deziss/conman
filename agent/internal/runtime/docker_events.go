package runtime

// forwardedDockerEventType reports whether a Docker event type is forwarded to
// the event ring and the push path. Image, volume, network and builder events
// carry the prune and build activity the reports need; the remaining types
// (plugin, daemon, node, service, secret, config) stay out of the stream.
func forwardedDockerEventType(eventType string) bool {
	switch eventType {
	case "container", "image", "volume", "network", "builder":
		return true
	default:
		return false
	}
}
