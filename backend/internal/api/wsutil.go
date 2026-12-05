package api

import (
	"time"

	"github.com/gorilla/websocket"
)

// Inbound frame size ceilings. WebSocket frames are streamed, so without a
// limit a single malicious client could make the server buffer unbounded data.
const (
	wsReadLimitExecInput = 64 << 10 // 64KiB: keystrokes + resize messages
	wsReadLimitRelay     = 1 << 20  // 1MiB: proxied relay traffic
)

// wsConfigure applies the common hardening to an upgraded WebSocket: a maximum
// inbound frame size, which bounds the memory any one connection can make the
// server hold. Outbound deadlines are not set here — each handler sets its own
// write deadline on the messages it sends. The http.Server WriteTimeout is not
// a substitute: net/http sets it on the connection before the handler runs and
// only clears it on the non-hijacked path, so it survives the upgrade until
// gorilla/websocket resets the deadlines right after Hijack. The streams are
// therefore kept alive by the per-message deadlines here, not by luck.
func wsConfigure(ws *websocket.Conn, readLimit int64) {
	ws.SetReadLimit(readLimit)
}

// wsKeepalive starts the standard browser-friendly keepalive pattern:
// a periodic ping, a read deadline refreshed on every pong, and the
// built-in control-frame rate limiter. Browsers answer protocol pings
// automatically, so no client changes are needed. The returned stop
// function must be deferred; when the deadline expires, the next
// ReadMessage in the caller's loop fails and the handler unwinds.
//
// Only use this in handlers that run a ReadMessage loop (exec/relay).
// Send-only streams use wsPingCloser instead.
func wsKeepalive(ws *websocket.Conn, pingInterval, pongTimeout time.Duration) (stop func()) {
	ws.SetPongHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(pongTimeout))
		return nil
	})
	ws.SetPingHandler(func(appData string) error {
		_ = ws.SetReadDeadline(time.Now().Add(pongTimeout))
		return ws.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(5*time.Second))
	})
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
					return
				}
			}
		}
	}()
	var once bool
	return func() {
		if !once {
			once = true
			close(done)
		}
	}
}

// wsPingCloser is the keepalive for write-only streams (logs/stats relay).
// No ReadMessage loop exists there, so a dead client would otherwise leave
// the Docker stream copy blocked forever (idle TCP peers can go undetected
// for minutes). A failed ping therefore closes the socket, which makes the
// in-flight WriteMessage fail and the handler unwind.
func wsPingCloser(ws *websocket.Conn, pingInterval time.Duration) (stop func()) {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
					_ = ws.Close()
					return
				}
			}
		}
	}()
	var once bool
	return func() {
		if !once {
			once = true
			close(done)
		}
	}
}
