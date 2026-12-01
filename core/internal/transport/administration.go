package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// AdministrationService authorizes and performs administrative operations.
type AdministrationService interface {
	Members(context.Context, identity.Member, platform.Project) (any, error)
	AssignMember(context.Context, identity.Member, platform.Project, string, string) (any, error)
	RemoveMember(context.Context, identity.Member, platform.Project, string) error
	Environments(context.Context, identity.Member, platform.Project) (any, error)
	CreateEnvironment(context.Context, identity.Member, platform.Project, string) (any, error)
	CollectionKeys(context.Context, identity.Member, platform.Project) (any, error)
	CreateCollectionKey(context.Context, identity.Member, platform.Project, string, time.Time) (any, error)
	RevokeCollectionKey(context.Context, identity.Member, platform.Project, string) error
	RotateCollectionKey(context.Context, identity.Member, platform.Project, string, time.Time, time.Duration) (any, error)
	Projects(context.Context, identity.Member) (any, error)
	CreateProject(context.Context, identity.Member, string, string) (any, error)
	Audit(context.Context, identity.Member, int) (any, error)
}

// AdministrationHandler serves the project and organization administration
// routes to browser sessions.
type AdministrationHandler struct {
	Auth    Authenticator
	Service AdministrationService
}

type adminReply struct {
	status int
	body   any
}

func (h AdministrationHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	parts := strings.Split(path, "/")
	var project platform.Project
	var resource, id string
	switch {
	case len(parts) >= 2 && parts[0] == "organization":
		resource = "organization/" + strings.Join(parts[1:], "/")
	case len(parts) >= 3 && parts[0] == "projects" && uuidPattern.MatchString(parts[1]):
		project = platform.Project(parts[1])
		rest := parts[2:]
		// An identifier segment is replaced by a placeholder in the route name.
		if len(rest) == 3 && rest[0] == "collection-keys" {
			if !uuidPattern.MatchString(rest[1]) {
				writeError(w, http.StatusNotFound)
				return
			}
			resource, id = "collection-keys/{id}/"+rest[2], rest[1]
		} else {
			resource = strings.Join(rest, "/")
		}
	}
	methods := map[string][]string{
		"members": {"GET", "POST"}, "members/remove": {"POST"}, "environments": {"GET", "POST"},
		"collection-keys": {"GET", "POST"}, "collection-keys/{id}/revoke": {"POST"}, "collection-keys/{id}/rotate": {"POST"},
		"organization/projects": {"GET", "POST"}, "organization/audit": {"GET"},
	}[resource]
	if methods == nil {
		writeError(w, http.StatusNotFound)
		return
	}
	if r.Method != methods[0] && (len(methods) < 2 || r.Method != methods[1]) {
		w.Header().Set("Allow", strings.Join(methods, ", "))
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	member, ok := principal.(identity.Member)
	if !ok || member.SessionID == "" {
		writeError(w, http.StatusUnauthorized)
		return
	}
	reply, err := h.serve(w, r, member, project, id, r.Method+" "+resource)
	switch {
	case errors.Is(err, platform.Conflict):
		writeError(w, http.StatusConflict)
	case err != nil:
		writeAccessError(w, err)
	case reply.body == nil:
		w.WriteHeader(reply.status)
	default:
		w.WriteHeader(reply.status)
		_ = json.NewEncoder(w).Encode(reply.body)
	}
}

func (h AdministrationHandler) serve(w http.ResponseWriter, r *http.Request, member identity.Member, project platform.Project, id, route string) (adminReply, error) {
	ctx := r.Context()
	listed := func(body any, err error) (adminReply, error) { return adminReply{http.StatusOK, body}, err }
	created := func(body any, err error) (adminReply, error) { return adminReply{http.StatusCreated, body}, err }
	done := func(err error) (adminReply, error) { return adminReply{status: http.StatusNoContent}, err }
	invalid := adminReply{}
	switch route {
	case "GET members":
		return listed(h.Service.Members(ctx, member, project))
	case "POST members":
		var input struct {
			Login string `json:"login"`
			Role  string `json:"role"`
		}
		if !decodeStrict(w, r, 4096, &input) {
			return invalid, platform.Validation
		}
		return listed(h.Service.AssignMember(ctx, member, project, input.Login, input.Role))
	case "POST members/remove":
		var input struct {
			Login string `json:"login"`
		}
		if !decodeStrict(w, r, 4096, &input) {
			return invalid, platform.Validation
		}
		return done(h.Service.RemoveMember(ctx, member, project, input.Login))
	case "GET environments":
		return listed(h.Service.Environments(ctx, member, project))
	case "POST environments":
		var input struct {
			Name string `json:"environment_name"`
		}
		if !decodeStrict(w, r, 4096, &input) {
			return invalid, platform.Validation
		}
		return created(h.Service.CreateEnvironment(ctx, member, project, input.Name))
	case "GET collection-keys":
		return listed(h.Service.CollectionKeys(ctx, member, project))
	case "POST collection-keys":
		var input struct {
			Environment string    `json:"environment_id"`
			Expires     time.Time `json:"expires_at"`
		}
		if !decodeStrict(w, r, 4096, &input) || !uuidPattern.MatchString(input.Environment) {
			return invalid, platform.Validation
		}
		return created(h.Service.CreateCollectionKey(ctx, member, project, input.Environment, input.Expires))
	case "POST collection-keys/{id}/revoke":
		var input struct{}
		if !decodeStrict(w, r, 64, &input) {
			return invalid, platform.Validation
		}
		return done(h.Service.RevokeCollectionKey(ctx, member, project, id))
	case "POST collection-keys/{id}/rotate":
		var input struct {
			Expires time.Time `json:"expires_at"`
			Overlap *int64    `json:"overlap_seconds"`
		}
		if !decodeStrict(w, r, 4096, &input) {
			return invalid, platform.Validation
		}
		// Only an explicit zero ends the replaced key at once.
		overlap := int64(24 * 3600)
		if input.Overlap != nil {
			overlap = *input.Overlap
		}
		if overlap < 0 || overlap > 30*24*3600 {
			return invalid, platform.Validation
		}
		return created(h.Service.RotateCollectionKey(ctx, member, project, id, input.Expires, time.Duration(overlap)*time.Second))
	case "GET organization/projects":
		return listed(h.Service.Projects(ctx, member))
	case "POST organization/projects":
		var input struct {
			Slug        string `json:"project_slug"`
			Environment string `json:"environment_name"`
		}
		if !decodeStrict(w, r, 4096, &input) {
			return invalid, platform.Validation
		}
		return created(h.Service.CreateProject(ctx, member, input.Slug, input.Environment))
	default:
		limit := 100
		if value := r.URL.Query().Get("limit"); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > 1000 {
				return invalid, platform.Validation
			}
			limit = n
		}
		return listed(h.Service.Audit(ctx, member, limit))
	}
}
