package middleware

import (
	"log"
	"net/http"
	"time"

	chiMiddleware "github.com/go-chi/chi/v5/middleware"
)

// RedactedLogger keeps access logging useful while never recording query
// strings, which can carry JWTs for WebSocket authentication.
func RedactedLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		wrapped := chiMiddleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			status := wrapped.Status()
			if status == 0 {
				status = http.StatusOK
			}
			log.Printf("%s %s %d %dB in %s",
				r.Method, r.URL.EscapedPath(), status, wrapped.BytesWritten(), time.Since(started))
		}()
		next.ServeHTTP(wrapped, r)
	})
}
