package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/supremexxx/argOS/core/internal/events"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type EventListAuthorizer interface {
	CanListEvents(context.Context, identity.Principal, platform.Project) error
}
type EventListHandler struct {
	Auth   Authenticator
	Access EventListAuthorizer
	Events events.Repository
}

func (h EventListHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Access == nil || h.Events == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "events" || !uuidPattern.MatchString(parts[3]) {
		writeError(w, http.StatusNotFound)
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest)
		return
	}
	for key, items := range values {
		if (key != "limit" && key != "kind" && key != "cursor") || len(items) != 1 {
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
	kind, cursor := values.Get("kind"), values.Get("cursor")
	if len(kind) > 128 || len(cursor) > 4096 {
		writeError(w, http.StatusBadRequest)
		return
	}
	project := platform.Project(parts[3])
	if err = h.Access.CanListEvents(r.Context(), principal, project); err != nil {
		writeAccessError(w, err)
		return
	}
	page, err := h.Events.List(r.Context(), events.Query{Project: project, Kind: kind, Cursor: cursor, Limit: limit})
	if err != nil {
		writeAccessError(w, err)
		return
	}
	// Do not return data after a grant, token, session or MFA proof has been revoked.
	if err = h.Access.CanListEvents(r.Context(), principal, project); err != nil {
		writeAccessError(w, err)
		return
	}
	output := struct {
		Events []json.RawMessage `json:"events"`
		Next   string            `json:"next_cursor,omitempty"`
	}{Events: make([]json.RawMessage, 0, len(page.Events)), Next: page.Next}
	for _, event := range page.Events {
		if !json.Valid([]byte(event.JSON)) {
			writeError(w, http.StatusInternalServerError)
			return
		}
		output.Events = append(output.Events, json.RawMessage(event.JSON))
	}
	_ = json.NewEncoder(w).Encode(output)
}
