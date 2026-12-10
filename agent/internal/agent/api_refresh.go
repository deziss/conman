package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// refreshTimeout bounds one POST /api/refresh collection.
const refreshTimeout = 10 * time.Second

// handleRefresh runs one collection now and returns the resulting report, the
// same shape as GET /api/report. The backend calls it after a mutation so its
// view is current without waiting for the next tick.
func (a *Agent) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), refreshTimeout)
	defer cancel()
	a.collect(ctx)

	a.mu.RLock()
	report := a.buildReport()
	a.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(report)
}
