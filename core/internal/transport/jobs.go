package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type AuthorizedJobs interface {
	ChangeAuthorized(context.Context, identity.Principal, platform.Project, string, jobs.Action) error
}
type JobsHandler struct {
	Auth Authenticator
	Jobs AuthorizedJobs
}

func (h JobsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Jobs == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	if _, ok := principal.(identity.Member); !ok {
		writeError(w, http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 7 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "jobs" || !uuidPattern.MatchString(parts[3]) || !uuidPattern.MatchString(parts[5]) || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound)
		return
	}
	var action jobs.Action
	switch parts[6] {
	case "cancel":
		action = jobs.Cancel
	case "replay":
		action = jobs.Replay
	default:
		writeError(w, http.StatusNotFound)
		return
	}
	err = h.Jobs.ChangeAuthorized(r.Context(), principal, platform.Project(parts[3]), parts[5], action)
	if errors.Is(err, platform.Conflict) {
		writeError(w, http.StatusConflict)
		return
	}
	if err != nil {
		writeAccessError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
