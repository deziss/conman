package middleware

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRedactedLoggerLogsRequestWithoutQueryCredentials(t *testing.T) {
	var output bytes.Buffer
	oldWriter, oldFlags, oldPrefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(&output)
	log.SetFlags(0)
	log.SetPrefix("")
	defer func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	}()

	handler := RedactedLogger(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-1/logs?token=dashboard-jwt&page=3", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	entry := output.String()
	if !strings.Contains(entry, "GET /api/v1/agents/agent-1/logs 204") {
		t.Fatalf("expected path, status, and request logging; got %q", entry)
	}
	for _, secret := range []string{"dashboard-jwt", "token=", "page=3"} {
		if strings.Contains(entry, secret) {
			t.Errorf("log entry contains query data %q: %s", secret, entry)
		}
	}
}
