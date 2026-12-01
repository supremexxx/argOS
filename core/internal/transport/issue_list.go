package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type IssueListAuthorizer interface {
	CanListIssues(context.Context, identity.Principal, platform.Project) error
	CanListEvents(context.Context, identity.Principal, platform.Project) error
}
type IssueLister interface {
	ListIssues(context.Context, grouping.IssueQuery) (grouping.IssuePage, error)
}
type IssueListHandler struct {
	Auth   Authenticator
	Access IssueListAuthorizer
	Issues IssueLister
}

func (h IssueListHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Access == nil || h.Issues == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "issues" || !uuidPattern.MatchString(parts[3]) {
		writeError(w, http.StatusNotFound)
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest)
		return
	}
	for key, items := range values {
		if (key != "limit" && key != "status" && key != "cursor") || len(items) != 1 {
			writeError(w, http.StatusBadRequest)
			return
		}
	}
	limit := 50
	if v := values.Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, http.StatusBadRequest)
			return
		}
	}
	status, cursor := values.Get("status"), values.Get("cursor")
	switch status {
	case "", "new", "acknowledged", "investigating", "resolved", "regressed", "ignored", "archived":
	default:
		writeError(w, http.StatusBadRequest)
		return
	}
	project := platform.Project(parts[3])
	if err = h.Access.CanListIssues(r.Context(), principal, project); err != nil {
		writeAccessError(w, err)
		return
	}
	// Descriptions come from event content, so they need event access too.
	describe, err := h.mayDescribe(r.Context(), principal, project)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	page, err := h.Issues.ListIssues(r.Context(), grouping.IssueQuery{Project: project, Status: status, Cursor: cursor, Limit: limit, Describe: describe})
	if err != nil {
		writeAccessError(w, err)
		return
	}
	// Do not return data after a grant, token, session or MFA proof has been revoked.
	if err = h.Access.CanListIssues(r.Context(), principal, project); err != nil {
		writeAccessError(w, err)
		return
	}
	if describe {
		if describe, err = h.mayDescribe(r.Context(), principal, project); err != nil {
			writeAccessError(w, err)
			return
		}
	}
	if !describe {
		for i := range page.Issues {
			page.Issues[i].Type, page.Issues[i].Title = "", ""
		}
	}
	_ = json.NewEncoder(w).Encode(page)
}

// mayDescribe treats a refusal as a plain no, and reports other failures.
func (h IssueListHandler) mayDescribe(ctx context.Context, principal identity.Principal, project platform.Project) (bool, error) {
	switch err := h.Access.CanListEvents(ctx, principal, project); platform.Public(err) {
	case platform.NotFound, platform.Forbidden:
		return false, nil
	default:
		return err == nil, err
	}
}
