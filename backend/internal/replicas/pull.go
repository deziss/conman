package replicas

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"conman-backend/internal/models"
)

// pullKey identifies one image on one host. Pull state is kept per key because
// a host that cannot reach the registry for one image may still run another.
type pullKey struct {
	AgentID string
	Image   string
}

// pullSet remembers the outcome of every (host, image) the current pass has
// already dealt with, so each is pulled at most once per pass however many
// replicas or groups need it.
type pullSet struct {
	done map[pullKey]bool // true: the image is there, or the host cannot pull
}

func newPullSet() *pullSet {
	return &pullSet{done: make(map[pullKey]bool)}
}

// preparePulls makes the group's image available on every host the batch is
// about to create on, and returns the batch without the creates that could not
// be satisfied. A rolling create that is dropped takes its paired remove with
// it, so a replica is never taken down for a replacement that cannot start. An
// error is returned only when the pass must stop: the lease was lost or ctx
// ended.
func (c *Controller) preparePulls(ctx context.Context, g models.ReplicaGroup, acts []Action, hosts map[string]Host, token int64, pulls *pullSet) ([]Action, error) {
	dropped := make(map[int]bool) // rolling indices whose create was dropped
	skipCreate := make(map[int]bool)
	for _, a := range acts {
		if a.Kind != ActionCreate {
			continue
		}
		ok, err := c.ensureImage(ctx, g, a, hosts, token, pulls)
		if err != nil {
			return nil, err
		}
		if !ok {
			skipCreate[a.Index] = true
			if a.Rolling {
				dropped[a.Index] = true
			}
		}
	}
	if len(skipCreate) == 0 {
		return acts, nil
	}
	out := make([]Action, 0, len(acts))
	for _, a := range acts {
		switch {
		case a.Kind == ActionCreate && skipCreate[a.Index]:
			continue
		case a.Kind == ActionRemove && a.Rolling && dropped[a.Index]:
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// ensureImage returns true when a create of the group's image may go ahead on
// the action's host. It returns false, with no error, when the pull failed or
// is backing off.
//
//   - A host without the image.pull capability is not asked to pull. The create
//     is attempted with whatever the host has.
//   - An image the host already has is not pulled. That keeps a registry outage
//     or a Docker Hub rate limit from blocking a create that needs no registry,
//     and keeps a mutable tag from being moved under replicas that are running.
//   - Otherwise exactly the template's image reference is pulled, once per pass.
//     A failure is a replica_failed event and starts a backoff (10s, 20s, ... up
//     to 5m) during which the host takes no create of this image: the planner
//     skips it, so another host in the placement can, and nothing hot-loops.
func (c *Controller) ensureImage(ctx context.Context, g models.ReplicaGroup, a Action, hosts map[string]Host, token int64, pulls *pullSet) (bool, error) {
	image := g.Template.Image
	key := pullKey{AgentID: a.AgentID, Image: image}
	if ok, seen := pulls.done[key]; seen {
		return ok, nil
	}
	settle := func(ok bool) (bool, error) {
		pulls.done[key] = ok
		return ok, nil
	}

	h := hosts[a.AgentID]
	if !h.CanPull {
		return settle(true)
	}
	if st := c.pullState(key); c.Now().Before(st.NotBefore) {
		return settle(false)
	}
	if has, err := c.Agents.HasImage(ctx, a.AgentID, image); err == nil && has {
		c.clearPullFailure(key)
		return settle(true)
	}

	name := ContainerName(g.Namespace, g.Name, a.Index)
	c.emit(g, a.AgentID, h.Name, "", name, EventPull, "pulling image "+image, c.Now())
	if err := c.pull(ctx, token, a.AgentID, image); err != nil {
		if errors.Is(err, errLeaseLost) {
			return false, err
		}
		if cerr := ctx.Err(); cerr != nil {
			return false, cerr
		}
		st := c.notePullFailure(key)
		c.emit(g, a.AgentID, h.Name, "", name, EventFailed,
			fmt.Sprintf("image pull failed for %s: %v; next attempt in %s", image, err, Backoff(st.Count)), c.Now())
		return settle(false)
	}
	c.clearPullFailure(key)
	return settle(true)
}

// pull runs one image pull. A pull can outlast the lease TTL, so the lease is
// renewed while it runs. If it is lost, the pull is cancelled and the pass
// ends: a standby that took over runs its own pull, and the image ends up on
// the host once either finishes. The renewing goroutine is always joined before
// pull returns.
func (c *Controller) pull(ctx context.Context, token int64, agentID, image string) error {
	pctx, cancel := context.WithTimeout(ctx, PullTimeout)
	defer cancel()

	every := c.KeepAlive
	if every <= 0 {
		every = LeaseTTL / 3
	}
	var (
		lost atomic.Bool
		stop = make(chan struct{})
		wg   sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-pctx.Done():
				return
			case <-t.C:
				if err := c.renew(token); errors.Is(err, errLeaseLost) {
					lost.Store(true)
					cancel()
					return
				}
			}
		}
	}()

	err := c.Agents.Pull(pctx, agentID, image)
	close(stop)
	wg.Wait()
	if lost.Load() {
		return errLeaseLost
	}
	return err
}

func (c *Controller) pullState(key pullKey) RestartState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pullFail[key]
}

// notePullFailure records one more failed pull of key and starts its backoff.
func (c *Controller) notePullFailure(key pullKey) RestartState {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.Now()
	st := c.pullFail[key]
	st.Count++
	st.LastStart = now
	st.NotBefore = now.Add(Backoff(st.Count))
	c.pullFail[key] = st
	return st
}

func (c *Controller) clearPullFailure(key pullKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pullFail, key)
}

// hostsFor returns the hosts as the planner should see them for a group that
// runs image: a host whose pull of that image is backing off is marked so no
// create is planned there. The shared map is returned as is when nothing is.
func (c *Controller) hostsFor(image string, hosts map[string]Host, now time.Time) map[string]Host {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pullFail) == 0 {
		return hosts
	}
	out := make(map[string]Host, len(hosts))
	for id, h := range hosts {
		if st, ok := c.pullFail[pullKey{AgentID: id, Image: image}]; ok && now.Before(st.NotBefore) {
			h.PullBlocked = true
		}
		out[id] = h
	}
	return out
}
