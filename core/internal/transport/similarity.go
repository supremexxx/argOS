// Package transport exposes authenticated management endpoints.
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Authenticator interface {
	Authenticate(*http.Request) (identity.Principal, error)
}
type SimilarityFinder interface {
	Find(context.Context, platform.Project, string, int) (grouping.SimilarIssues, error)
}

type SimilarityHandler struct {
	Auth   Authenticator
	Access authorization.Authorizer
	Search SimilarityFinder
}

type suggestion struct {
	IssueID           string  `json:"issue_id"`
	Score             float64 `json:"score"`
	Coverage          float64 `json:"coverage"`
	Classification    string  `json:"classification"`
	Stack             float64 `json:"stack"`
	Message           float64 `json:"message"`
	Causes            float64 `json:"causes"`
	Technical         float64 `json:"technical"`
	TechnicalCoverage float64 `json:"technical_coverage"`
}
type response struct {
	Suggestions []suggestion `json:"suggestions"`
	Truncated   bool         `json:"truncated"`
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (h SimilarityHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Access == nil || h.Search == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	if principal == nil {
		writeError(w, http.StatusUnauthorized)
		return
	}
	switch p := principal.(type) {
	case identity.Member:
		if p.UserID == "" {
			writeError(w, http.StatusUnauthorized)
			return
		}
	case *identity.Member:
		if p == nil || p.UserID == "" {
			writeError(w, http.StatusUnauthorized)
			return
		}
	case identity.Collector, *identity.Collector:
		writeError(w, http.StatusForbidden)
		return
	default:
		writeError(w, http.StatusForbidden)
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 7 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "events" || parts[6] != "similar-issues" || !uuidPattern.MatchString(parts[3]) || !uuidPattern.MatchString(parts[5]) {
		writeError(w, http.StatusNotFound)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest)
		return
	}
	limit := 10
	if len(query) > 1 || (len(query) == 1 && len(query["limit"]) != 1) {
		writeError(w, http.StatusBadRequest)
		return
	}
	if values, ok := query["limit"]; ok {
		limit, err = strconv.Atoi(values[0])
		if err != nil || limit < 1 || limit > 50 {
			writeError(w, http.StatusBadRequest)
			return
		}
	}
	project := platform.Project(parts[3])
	eventID := parts[5]
	if err = h.Access.Check(r.Context(), principal, authorization.Read, authorization.Resource{Project: project, Kind: "events", ID: eventID}); err != nil {
		writeAccessError(w, err)
		return
	}
	found, err := h.Search.Find(r.Context(), project, eventID, limit)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	out := response{Suggestions: make([]suggestion, 0, len(found.Matches)), Truncated: found.Truncated}
	for _, item := range found.Matches {
		err = h.Access.Check(r.Context(), principal, authorization.Read, authorization.Resource{Project: project, Kind: "issues", ID: item.IssueID})
		if errors.Is(err, platform.Forbidden) || errors.Is(err, platform.NotFound) {
			continue
		}
		if err != nil {
			writeAccessError(w, err)
			return
		}
		c := item.Comparison
		out.Suggestions = append(out.Suggestions, suggestion{item.IssueID, c.Score, c.Coverage, c.Classification, c.Stack, c.Message, c.Causes, c.Technical, c.TechnicalCoverage})
	}
	json.NewEncoder(w).Encode(out)
}

func writeAccessError(w http.ResponseWriter, err error) {
	switch platform.Public(err) {
	case platform.Unauthorized:
		writeError(w, http.StatusUnauthorized)
	case platform.Forbidden, platform.NotFound:
		writeError(w, http.StatusNotFound)
	case platform.Validation:
		writeError(w, http.StatusBadRequest)
	case platform.Deadline, platform.Unavailable:
		writeError(w, http.StatusServiceUnavailable)
	default:
		writeError(w, http.StatusInternalServerError)
	}
}
func writeError(w http.ResponseWriter, status int) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
}
