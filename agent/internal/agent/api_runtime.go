package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/internal/stack"
	"conman-agent/pkg/protocol"

	"github.com/gorilla/websocket"
)

// notSupportedBody is the JSON body of every 501 response and the text frame
// a websocket receives when its stream cannot start on this runtime.
type notSupportedBody struct {
	Error      string `json:"error"`
	Capability string `json:"capability,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// capability returns the runtime's report for one capability key. A runtime
// that does not report the key, or a missing runtime, is unsupported.
func (a *Agent) capability(ctx context.Context, key string) protocol.Capability {
	if a.runtime == nil {
		return protocol.Capability{Supported: false, Reason: "no container runtime is configured"}
	}
	if c, ok := a.runtime.Capabilities(ctx)[key]; ok {
		return c
	}
	return protocol.Capability{Supported: false, Reason: "not reported by this runtime"}
}

func (a *Agent) notSupportedBody(ctx context.Context, key string, err error) notSupportedBody {
	body := notSupportedBody{Error: conmanruntime.ErrNotSupported.Error(), Capability: key}
	if key != "" {
		body.Reason = a.capability(ctx, key).Reason
	}
	if body.Reason == "" && err != nil {
		body.Reason = err.Error()
	}
	return body
}

// writeRuntimeError is the single place a runtime failure becomes an HTTP
// response. ErrNotSupported (however wrapped) is 501 with a JSON body naming the
// capability; anything else gets the handler's fallback status as plain text.
func (a *Agent) writeRuntimeError(w http.ResponseWriter, r *http.Request, capability string, err error, fallback int) {
	if errors.Is(err, conmanruntime.ErrNotSupported) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(a.notSupportedBody(r.Context(), capability, err))
		return
	}
	if errors.Is(err, conmanruntime.ErrAmbiguousContainer) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	http.Error(w, err.Error(), fallback)
}

// wsRuntimeError tells a websocket client why its stream cannot start. The
// caller returns afterwards, which closes the socket. Unsupported operations get
// the JSON body; other failures keep the prefix the client already parses.
func (a *Agent) wsRuntimeError(ctx context.Context, ws *websocket.Conn, capability, prefix string, err error) {
	var payload []byte
	if errors.Is(err, conmanruntime.ErrNotSupported) {
		payload, _ = json.Marshal(a.notSupportedBody(ctx, capability, err))
	} else {
		payload = []byte(prefix + err.Error())
	}
	_ = ws.WriteMessage(websocket.TextMessage, payload)
}

// composeRunner returns the injected compose implementation. Agents built
// without one (tests, or a bare struct) use the docker CLI runner, which is what
// the stack handlers have always run.
func (a *Agent) composeRunner() conmanruntime.ComposeRunner {
	if a.compose != nil {
		return a.compose
	}
	return conmanruntime.NewDockerComposeRunner()
}

// composeProjectFor describes a stack directory to the compose runner, with the
// -f merge set of a multi-file stack.
func composeProjectFor(dir string, files stack.ComposeFileSet) conmanruntime.ComposeProject {
	return conmanruntime.ComposeProject{Dir: dir, Global: files.ArgsWithOverrides()}
}

// validateKillSignal accepts an empty signal (Docker's default) or a signal
// name/number of the form the engine understands. It never reaches a shell.
func validateKillSignal(sig string) bool {
	if sig == "" {
		return true
	}
	if len(sig) > 16 {
		return false
	}
	for _, c := range sig {
		if !(c >= 'A' && c <= 'Z') && !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '+' && c != '-' {
			return false
		}
	}
	return sig[0] != '-'
}

// validNetworkDriver accepts the driver names the engines ship with or that a
// plugin would register: lowercase letters, digits, dashes and underscores.
func validNetworkDriver(driver string) bool {
	if driver == "" || len(driver) > 64 || driver[0] == '-' {
		return false
	}
	for _, c := range driver {
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
