package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
)

type AuthorizedEventReader interface {
	ReadEvent(context.Context, identity.Principal, platform.Project, string) (privacy.Canonical, error)
}
type EventHandler struct {
	Auth   Authenticator
	Events AuthorizedEventReader
}

func (h EventHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Events == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 6 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "events" || !uuidPattern.MatchString(parts[3]) || !uuidPattern.MatchString(parts[5]) || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound)
		return
	}
	event, err := h.Events.ReadEvent(r.Context(), principal, platform.Project(parts[3]), parts[5])
	if err != nil {
		writeAccessError(w, err)
		return
	}
	if !json.Valid([]byte(event.JSON)) {
		writeError(w, http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte(event.JSON))
}
