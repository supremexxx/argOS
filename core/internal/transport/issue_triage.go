package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type AuthorizedIssueTriage interface {
	TriageIssue(context.Context, identity.Principal, platform.Project, string, string) error
}
type IssueTriageHandler struct {
	Auth   Authenticator
	Issues AuthorizedIssueTriage
}

func (h IssueTriageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Issues == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 7 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "issues" || parts[6] != "status" || !uuidPattern.MatchString(parts[3]) || !uuidPattern.MatchString(parts[5]) || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		writeError(w, http.StatusBadRequest)
		return
	}
	status := ""
	seen := false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || key != "status" || seen {
			writeError(w, http.StatusBadRequest)
			return
		}
		seen = true
		if err = decoder.Decode(&status); err != nil {
			writeError(w, http.StatusBadRequest)
			return
		}
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') || !seen {
		writeError(w, http.StatusBadRequest)
		return
	}
	var extra any
	if err = decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest)
		return
	}
	err = h.Issues.TriageIssue(r.Context(), principal, platform.Project(parts[3]), parts[5], status)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
