package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type AuthorizedIssueReader interface {
	ReadIssue(context.Context, identity.Principal, platform.Project, string) (grouping.Issue, error)
}
type IssueHandler struct {
	Auth   Authenticator
	Issues AuthorizedIssueReader
}

func (h IssueHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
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
	if len(parts) != 6 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "issues" || !uuidPattern.MatchString(parts[3]) || !uuidPattern.MatchString(parts[5]) || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound)
		return
	}
	issue, err := h.Issues.ReadIssue(r.Context(), principal, platform.Project(parts[3]), parts[5])
	if err != nil {
		writeAccessError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(issue)
}
