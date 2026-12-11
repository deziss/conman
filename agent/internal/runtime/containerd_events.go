package runtime

import (
	"context"
	"encoding/binary"
	"strconv"
	"sync"
	"time"

	"conman-agent/pkg/protocol"
)

// anyPayload is the subset of typeurl.Any the decoder needs. Naming the
// interface here keeps the containerd typeurl package out of this file.
type anyPayload interface {
	GetValue() []byte
}

// containerdEventAction maps containerd topics to Docker-style actions. Topics
// not listed (task create, exec-added, exec-started, checkpoints, ...) are
// dropped: they are either duplicates of a container event or probe noise.
var containerdEventAction = map[string]string{
	"/tasks/start":       "start",
	"/tasks/exit":        "die",
	"/tasks/oom":         "oom",
	"/tasks/paused":      "pause",
	"/tasks/resumed":     "unpause",
	"/tasks/delete":      "delete",
	"/containers/create": "create",
	"/containers/delete": "destroy",
	"/containers/update": "update",
}

// decodeContainerdEvent turns a containerd envelope into a ContainerEvent.
// The container ID is protobuf field 1 in every event type decoded here, and
// the exit status of /tasks/exit is field 4, so a minimal wire reader is enough
// and no generated containerd API package is needed.
func decodeContainerdEvent(topic, namespace string, ts time.Time, payload anyPayload) (protocol.ContainerEvent, bool) {
	action, ok := containerdEventAction[topic]
	if !ok {
		return protocol.ContainerEvent{}, false
	}

	var raw []byte
	if payload != nil {
		raw = payload.GetValue()
	}
	strs, nums := parseProtoFields(raw)

	ev := protocol.ContainerEvent{
		Type:        "container",
		ContainerID: strs[1],
		Action:      action,
		Timestamp:   ts,
		Namespace:   namespace,
		Attributes:  map[string]string{},
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if namespace != "" {
		ev.Attributes["namespace"] = namespace
	}
	if action == "die" {
		ev.Attributes["exitCode"] = strconv.FormatUint(nums[4], 10)
	}
	if ev.ContainerID == "" {
		// Without an ID the event cannot be attributed to a container.
		return protocol.ContainerEvent{}, false
	}
	ev.ContainerName = shortID(ev.ContainerID)
	return ev, true
}

// parseProtoFields reads the top-level fields of a protobuf message: length
// delimited values into strs and varints into nums. Malformed input stops the
// scan and returns what was read so far.
func parseProtoFields(b []byte) (strs map[int]string, nums map[int]uint64) {
	strs = map[int]string{}
	nums = map[int]uint64{}
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		b = b[n:]
		field := int(key >> 3)
		switch key & 7 {
		case 0: // varint
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return strs, nums
			}
			nums[field] = v
			b = b[n:]
		case 1: // fixed64
			if len(b) < 8 {
				return strs, nums
			}
			b = b[8:]
		case 2: // length-delimited
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return strs, nums
			}
			b = b[n:]
			if _, seen := strs[field]; !seen {
				strs[field] = string(b[:l])
			}
			b = b[l:]
		case 5: // fixed32
			if len(b) < 4 {
				return strs, nums
			}
			b = b[4:]
		default:
			return strs, nums
		}
	}
	return strs, nums
}

// containerdEventFilter selects task and container events. containerd filters
// are regular expressions with `~=`; an exact `==` never matches a topic path.
const containerdEventFilter = `topic~="^/(tasks|containers)/"`

// WatchEvents streams task and container events from every watched namespace.
// containerd scopes a subscription to one namespace, so there is one
// subscription per namespace, merged here. Each envelope becomes a Docker-style
// action; exec probes are dropped by decodeContainerdEvent.
func (c *ContainerdProvider) WatchEvents(ctx context.Context) (<-chan protocol.ContainerEvent, <-chan error) {
	eventsCh := make(chan protocol.ContainerEvent, 100)
	errsCh := make(chan error, 1)

	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		errsCh <- err
		close(eventsCh)
		close(errsCh)
		return eventsCh, errsCh
	}
	watchedSet := map[string]bool{}
	for _, ns := range watched {
		watchedSet[ns] = true
	}

	var wg sync.WaitGroup
	for _, ns := range watched {
		envelopeCh, envelopeErrCh := c.client.Subscribe(nsCtx(ctx, ns), containerdEventFilter)
		wg.Add(1)
		go func(ns string) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case err := <-envelopeErrCh:
					if err != nil && ctx.Err() == nil {
						select {
						case errsCh <- err:
						default:
						}
					}
					return
				case env := <-envelopeCh:
					if env == nil {
						return
					}
					envNS := env.Namespace
					if envNS == "" {
						envNS = ns
					}
					if !watchedSet[envNS] {
						continue
					}
					ev, ok := decodeContainerdEvent(env.Topic, envNS, env.Timestamp, env.Event)
					if !ok {
						continue
					}
					ev.ContainerName = c.cachedName(ev.ContainerID, ev.ContainerName)
					select {
					case eventsCh <- ev:
					case <-ctx.Done():
						return
					}
				}
			}
		}(ns)
	}
	go func() {
		wg.Wait()
		close(eventsCh)
		close(errsCh)
	}()
	return eventsCh, errsCh
}

// cachedName returns the container name seen by the last scan, falling back to
// the short ID for containers that were removed since.
func (c *ContainerdProvider) cachedName(id, fallback string) string {
	c.mu.Lock()
	name, ok := c.names[id]
	c.mu.Unlock()
	if ok {
		return name
	}
	return fallback
}
