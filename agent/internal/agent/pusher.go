package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"conman-agent/internal/buildinfo"
	"conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"
)

const (
	backoffBase     = 5 * time.Second
	backoffMax      = 60 * time.Second
	registerMaxWait = 5 * time.Minute
)

// backoffDuration returns exponential backoff with jitter for the given attempt number.
func backoffDuration(attempt int) time.Duration {
	d := time.Duration(float64(backoffBase) * math.Pow(2, float64(attempt)))
	if d > backoffMax {
		d = backoffMax
	}
	// Add jitter: 0.5x to 1.5x
	jitter := 0.5 + rand.Float64()
	return time.Duration(float64(d) * jitter)
}

// runPushClient runs the push client that sends data to the central server.
// Blocks on registration with exponential backoff before starting the push loop.
func (a *Agent) runPushClient(ctx context.Context) {
	// Block until registered with exponential backoff
	deadline := time.Now().Add(registerMaxWait)
	for attempt := 0; ; attempt++ {
		if err := a.registerWithServer(ctx); err != nil {
			if time.Now().After(deadline) {
				log.Printf("Failed to register after %v, continuing without registration: %v", registerMaxWait, err)
				a.mu.Lock()
				a.registered = false
				a.registerFailed = true
				a.mu.Unlock()
				break
			}
			wait := backoffDuration(attempt)
			log.Printf("Registration attempt %d failed: %v (retrying in %v)", attempt+1, err, wait)
			select {
			case <-ctx.Done():
				return
			case <-a.stopCh:
				return
			case <-time.After(wait):
				continue
			}
		} else {
			break
		}
	}

	ticker := time.NewTicker(a.cfg.CollectInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case <-ticker.C:
			if err := a.pushReport(ctx); err != nil {
				a.mu.Lock()
				a.pushFailures++
				failures := a.pushFailures
				a.mu.Unlock()
				wait := backoffDuration(failures)
				log.Printf("Failed to push report (attempt %d): %v (backing off %v)", failures, err, wait)
				// Buffer the failed report for later retry
				a.mu.RLock()
				report := a.buildReport()
				a.mu.RUnlock()
				a.buffer.Enqueue(*report)
				// Actually pause before the next attempt instead of hammering.
				select {
				case <-ctx.Done():
					return
				case <-a.stopCh:
					return
				case <-time.After(wait):
				}
			} else {
				a.mu.Lock()
				a.pushFailures = 0
				a.mu.Unlock()
				// Drain any buffered reports on success
				a.drainBuffer(ctx)
			}
		}
	}
}

// runHeartbeat sends periodic heartbeats to the server with backoff on failure.
func (a *Agent) runHeartbeat(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case <-ticker.C:
			if err := a.sendHeartbeat(ctx); err != nil {
				a.mu.Lock()
				a.heartbeatFailures++
				failures := a.heartbeatFailures
				a.mu.Unlock()
				wait := backoffDuration(failures)
				log.Printf("Failed to send heartbeat (attempt %d): %v (backing off %v)", failures, err, wait)
				select {
				case <-ctx.Done():
					return
				case <-a.stopCh:
					return
				case <-time.After(wait):
				}
			} else {
				a.mu.Lock()
				a.heartbeatFailures = 0
				a.mu.Unlock()
			}
		}
	}
}

// runEventWatcher watches for runtime container events and forwards them.
// It uses the runtime interface's WatchEvents API so it works with any
// runtime provider (Docker, Podman API, containerd) instead of assuming a
// Docker SDK client exists (which panics for containerd / podman-cli).
func (a *Agent) runEventWatcher(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-a.stopCh:
			return
		default:
		}

		// Give each subscription attempt its own cancellable context so the
		// previous stream is torn down (not leaked) when we re-subscribe.
		attemptCtx, cancelAttempt := context.WithCancel(ctx)
		eventsCh, errsCh := a.runtime.WatchEvents(attemptCtx)

		var streamErr error
	eventLoop:
		for {
			select {
			case <-ctx.Done():
				cancelAttempt()
				return
			case <-a.stopCh:
				cancelAttempt()
				return
			case err, ok := <-errsCh:
				if !ok {
					// Provider closed the error channel without an error;
					// treat as a stream end and re-subscribe.
					streamErr = fmt.Errorf("event stream closed")
					break eventLoop
				}
				if err != nil {
					streamErr = err
					break eventLoop
				}
			case event, ok := <-eventsCh:
				if !ok {
					streamErr = fmt.Errorf("event stream closed")
					break eventLoop
				}

				// Filter noisy healthcheck exec events
				if strings.HasPrefix(event.Action, "exec_") {
					continue
				}

				targetName := event.ContainerName
				if targetName == "" {
					targetName = event.ContainerID
				}

				eventTs := event.Timestamp
				if eventTs.IsZero() {
					eventTs = time.Now()
				}

				eventType := event.Type
				if eventType == "" {
					eventType = "container"
				}

				containerEvent := protocol.ContainerEvent{
					AgentID:       a.cfg.AgentID,
					Type:          eventType,
					ContainerID:   event.ContainerID,
					ContainerName: targetName,
					Action:        event.Action,
					Timestamp:     eventTs,
					Attributes:    withBootID(event.Attributes, a.bootID),
				}

				// Keep the event in the agent ring (served by GET /api/events), then
				// queue it for push. The queue drains through runEventPusher with retry.
				stored := a.events.Add(containerEvent)
				if eventType == "container" {
					a.invalidateContainerFacts(event.ContainerID)
				}
				if a.cfg.PushEnabled {
					a.enqueuePush(stored)
				}
			}
		}

		// End the previous subscription before re-subscribing.
		cancelAttempt()

		// Runtime does not support events at all: disable the watcher.
		if errors.Is(streamErr, runtime.ErrNotSupported) {
			log.Printf("Runtime events not supported: %v (event watcher disabled)", streamErr)
			return
		}

		log.Printf("Runtime events error: %v (re-subscribing in 5s)", streamErr)
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func scrapeURLScheme(cfg *Config) string {
	if cfg != nil && cfg.TLSCert != "" && cfg.TLSKey != "" {
		return "https"
	}
	return "http"
}

// registerWithServer registers the agent with the central server
func (a *Agent) registerWithServer(ctx context.Context) error {
	a.mu.RLock()
	hostInfo := a.hostInfo
	a.mu.RUnlock()

	registration := protocol.AgentRegistration{
		AgentID:     a.cfg.AgentID,
		AgentName:   a.cfg.AgentName,
		HostInfo:    hostInfo,
		Version:     buildinfo.Version,
		Mode:        string(a.cfg.Mode),
		RuntimeType: a.cfg.RuntimeType,
		Timestamp:   time.Now(),
	}

	if a.cfg.ScrapeEnabled {
		host := a.cfg.AgentName
		if a.cfg.AdvertisedAddress != "" {
			host = a.cfg.AdvertisedAddress
		}
		scheme := scrapeURLScheme(a.cfg)
		registration.ScrapeURL = fmt.Sprintf("%s://%s:%d", scheme, host, a.cfg.ScrapePort)
	}

	data, err := json.Marshal(registration)
	if err != nil {
		return err
	}

	url := fmt.Sprintf("%s/api/v1/agents/register", a.cfg.ServerURL)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(data))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	if a.cfg.ServerToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.ServerToken)
		req.Header.Set("X-Agent-Token", a.cfg.ServerToken)
	}

	client := a.serverHTTPClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("registration failed with status: %d", resp.StatusCode)
	}

	a.mu.Lock()
	a.registered = true
	a.registerFailed = false
	a.mu.Unlock()

	log.Println("Successfully registered with server")
	return nil
}

// pushReport sends the full data report to the server
func (a *Agent) pushReport(ctx context.Context) error {
	a.mu.RLock()
	report := a.buildReport()
	a.mu.RUnlock()

	data, err := json.Marshal(report)
	if err != nil {
		return err
	}

	url := fmt.Sprintf("%s/api/v1/agents/%s/report", a.cfg.ServerURL, a.cfg.AgentID)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(data))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	if a.cfg.ServerToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.ServerToken)
		req.Header.Set("X-Agent-Token", a.cfg.ServerToken)
	}

	client := a.serverHTTPClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized {
		log.Printf("Server returned %d, attempting to re-register...", resp.StatusCode)
		if err := a.registerWithServer(ctx); err != nil {
			a.mu.Lock()
			a.registered = false
			a.registerFailed = true
			a.mu.Unlock()
			return fmt.Errorf("re-registration failed: %v", err)
		}
		return fmt.Errorf("server session lost, re-registered")
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("push report failed with status: %d", resp.StatusCode)
	}

	a.mu.Lock()
	a.lastReport = time.Now()
	a.mu.Unlock()
	a.ext.markDiskUsageDelivered(report.DiskUsage)

	return nil
}

// sendHeartbeat sends a heartbeat to the server
func (a *Agent) sendHeartbeat(ctx context.Context) error {
	a.mu.RLock()
	runningCount := 0
	for _, c := range a.containers {
		if c.State == "running" {
			runningCount++
		}
	}
	heartbeat := protocol.AgentHeartbeat{
		AgentID:        a.cfg.AgentID,
		AgentName:      a.cfg.AgentName,
		Timestamp:      time.Now(),
		ContainerCount: len(a.containers),
		RunningCount:   runningCount,
		Status:         a.healthStatusLocked(),
	}
	a.mu.RUnlock()

	data, err := json.Marshal(heartbeat)
	if err != nil {
		return err
	}

	url := fmt.Sprintf("%s/api/v1/agents/%s/heartbeat", a.cfg.ServerURL, a.cfg.AgentID)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(data))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	if a.cfg.ServerToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.ServerToken)
		req.Header.Set("X-Agent-Token", a.cfg.ServerToken)
	}

	client := a.serverHTTPClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized {
		log.Printf("Server returned %d, attempting to re-register...", resp.StatusCode)
		if err := a.registerWithServer(ctx); err != nil {
			a.mu.Lock()
			a.registered = false
			a.registerFailed = true
			a.mu.Unlock()
			return fmt.Errorf("re-registration failed: %v", err)
		}
		return fmt.Errorf("server session lost, re-registered")
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("heartbeat failed with status: %d", resp.StatusCode)
	}

	a.mu.Lock()
	a.lastHeartbeat = time.Now()
	a.mu.Unlock()

	return nil
}

// pushEvent sends a container event to the server
func (a *Agent) pushEvent(ctx context.Context, event protocol.ContainerEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}

	url := fmt.Sprintf("%s/api/v1/agents/%s/events", a.cfg.ServerURL, a.cfg.AgentID)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(data))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	if a.cfg.ServerToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.ServerToken)
		req.Header.Set("X-Agent-Token", a.cfg.ServerToken)
	}

	client := a.serverHTTPClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("push event failed with status: %d", resp.StatusCode)
	}

	return nil
}

// drainBuffer sends any buffered reports that failed to push earlier.
func (a *Agent) drainBuffer(ctx context.Context) {
	reports := a.buffer.Drain()
	for i, report := range reports {
		data, err := json.Marshal(report)
		if err != nil {
			continue
		}

		url := fmt.Sprintf("%s/api/v1/agents/%s/report", a.cfg.ServerURL, a.cfg.AgentID)
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(data))
		if err != nil {
			continue
		}

		req.Header.Set("Content-Type", "application/json")
		if a.cfg.ServerToken != "" {
			req.Header.Set("Authorization", "Bearer "+a.cfg.ServerToken)
			req.Header.Set("X-Agent-Token", a.cfg.ServerToken)
		}

		client := a.serverHTTPClient(30 * time.Second)
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("Failed to send buffered report: %v", err)
			// Re-buffer the failed report and all remaining untried reports
			// (in order) so nothing is silently dropped, then stop.
			for _, remaining := range reports[i:] {
				a.buffer.Enqueue(remaining)
			}
			return
		}
		resp.Body.Close()

		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted {
			continue
		}

		if resp.StatusCode == http.StatusRequestTimeout ||
			resp.StatusCode == http.StatusTooManyRequests ||
			(resp.StatusCode >= 500 && resp.StatusCode <= 599) {
			log.Printf("Buffered report rejected transiently with status %d, retaining for retry", resp.StatusCode)
			for _, remaining := range reports[i:] {
				a.buffer.Enqueue(remaining)
			}
			return
		}

		// Permanent client/protocol rejections must not remain in the bounded
		// buffer indefinitely. Drop this report and continue with later reports.
		log.Printf("Buffered report rejected permanently with status %d, discarding", resp.StatusCode)
	}
}
