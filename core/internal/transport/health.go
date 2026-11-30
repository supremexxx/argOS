package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// HealthHandler serves unauthenticated liveness and readiness probes. Liveness
// ignores dependencies. Readiness is a yes or no about durable storage, checked
// at most once per second so that callers cannot load the database.
type HealthHandler struct {
	check   func(context.Context) error
	now     func() time.Time
	mu      sync.Mutex
	checked time.Time
	ready   bool
}

func NewHealthHandler(check func(context.Context) error) *HealthHandler {
	return &HealthHandler{check: check, now: time.Now}
}

func (h *HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/health/live":
		writeHealth(w, true)
	case "/health/ready":
		writeHealth(w, h.isReady())
	default:
		writeError(w, http.StatusNotFound)
	}
}

func (h *HealthHandler) isReady() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.check == nil {
		return false
	}
	if !h.checked.IsZero() && h.now().Sub(h.checked) < time.Second {
		return h.ready
	}
	// The result is shared, so one caller's cancellation must not decide it.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h.ready = h.check(ctx) == nil
	h.checked = h.now()
	return h.ready
}

func writeHealth(w http.ResponseWriter, ok bool) {
	status, text := http.StatusOK, "ok"
	if !ok {
		status, text = http.StatusServiceUnavailable, "unavailable"
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": text})
}
