package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// Guard authorizes an operation inside the transaction that performs it. The
// local operator commands run without one.
type Guard func(context.Context, *sql.Tx) error

func (g Guard) check(ctx context.Context, tx *sql.Tx) error {
	if g == nil {
		return nil
	}
	return g(ctx, tx)
}

// Administration performs the administrative operations of a signed-in member.
// Each one needs a browser session, an administrative role and a current second
// factor, rechecked in the transaction that makes the change.
type Administration struct {
	db      *sql.DB
	members *Members
	tenancy *Tenancy
	keys    *CollectionKeys
	tokens  *TokenAdmin
	data    *DataAdmin
}

func NewAdministration(db *sql.DB) (*Administration, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &Administration{db: db, members: &Members{db: db}, tenancy: &Tenancy{db: db}, keys: &CollectionKeys{db: db}, tokens: &TokenAdmin{db: db}, data: &DataAdmin{db: db}}, nil
}

// guard evaluates the role policy for the session's project. An organization
// operation names no project and uses the one the member signed in to.
func guard(member identity.Member, project platform.Project, operation authorization.Operation) Guard {
	return func(ctx context.Context, tx *sql.Tx) error {
		if member.SessionID == "" || member.UserID == "" || member.OrganizationID == "" || member.CredentialID == "" {
			return platform.Forbidden
		}
		now := time.Now().UTC().UnixMicro()
		// The write lock prevents revocation while the operation runs.
		n, err := affected(ctx, tx, `UPDATE credentials SET expires_at=expires_at WHERE org_id=$1 AND credential_id=$2 AND user_id=$3 AND kind='user_session' AND revoked_at IS NULL AND expires_at>$4`, member.OrganizationID, member.CredentialID, member.UserID, now)
		if err != nil {
			return err
		}
		if n != 1 {
			return platform.Forbidden
		}
		var signedIn platform.Project
		err = tx.QueryRowContext(ctx, `SELECT c.project_id FROM credentials c JOIN management_sessions s ON s.org_id=c.org_id AND s.source_credential_id=c.credential_id WHERE c.org_id=$1 AND c.credential_id=$2 AND s.session_id=$3 AND s.revoked_at IS NULL AND s.idle_until>$4 AND s.expires_at>$4`, member.OrganizationID, member.CredentialID, member.SessionID, now).Scan(&signedIn)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.Forbidden
		}
		if err != nil {
			return dbError(ctx, err)
		}
		if project != "" && project != signedIn {
			return platform.Forbidden
		}
		var proofs int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM mfa_evidence WHERE org_id=$1 AND credential_id=$2 AND verified_until>$3`, member.OrganizationID, member.CredentialID, now).Scan(&proofs); err != nil {
			return dbError(ctx, err)
		}
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT r.name FROM grants g JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id WHERE g.org_id=$1 AND g.user_id=$2 AND g.project_id=$3 AND g.revoked_audit_id IS NULL`, member.OrganizationID, member.UserID, signedIn)
		if err != nil {
			return dbError(ctx, err)
		}
		defer rows.Close()
		var roles []authorization.Role
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err != nil {
				return dbError(ctx, err)
			}
			role := authorization.Role(strings.ToLower(name))
			if role == "owner" {
				role = authorization.OrganizationOwner
			}
			roles = append(roles, role)
		}
		if err = rows.Err(); err != nil {
			return dbError(ctx, err)
		}
		if err = rows.Close(); err != nil {
			return dbError(ctx, err)
		}
		for _, role := range roles {
			request := authorization.Request{Authenticated: true, Active: true, Role: role, PrincipalOrganization: member.OrganizationID, ResourceOrganization: member.OrganizationID, PrincipalProject: signedIn, ResourceProject: project, Operation: operation, MFARequired: true, MFAAuthenticated: proofs > 0}
			if _, err = authorization.Evaluate(ctx, request); err == nil {
				return nil
			}
		}
		return platform.Forbidden
	}
}

// read authorizes a listing before its query.
func (a *Administration) read(ctx context.Context, check Guard) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = check(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

func actorOf(member identity.Member) string { return "user:" + member.UserID }

func (a *Administration) Members(ctx context.Context, member identity.Member, project platform.Project) (any, error) {
	if err := a.read(ctx, guard(member, project, authorization.ManageProjectMembers)); err != nil {
		return nil, err
	}
	list, err := a.members.List(ctx, project, 1000)
	return map[string]any{"members": list}, err
}

func (a *Administration) AssignMember(ctx context.Context, member identity.Member, project platform.Project, login, role string) (any, error) {
	scoped := *a.members
	scoped.guard = guard(member, project, authorization.ManageProjectMembers)
	return scoped.Assign(ctx, project, login, authorization.Role(role), actorOf(member))
}

func (a *Administration) RemoveMember(ctx context.Context, member identity.Member, project platform.Project, login string) error {
	scoped := *a.members
	scoped.guard = guard(member, project, authorization.ManageProjectMembers)
	return scoped.Remove(ctx, project, login, actorOf(member))
}

func (a *Administration) Environments(ctx context.Context, member identity.Member, project platform.Project) (any, error) {
	if err := a.read(ctx, guard(member, project, authorization.ConfigureProject)); err != nil {
		return nil, err
	}
	list, err := a.tenancy.ListEnvironments(ctx, project, 1000)
	return map[string]any{"environments": list}, err
}

func (a *Administration) CreateEnvironment(ctx context.Context, member identity.Member, project platform.Project, name string) (any, error) {
	scoped := *a.tenancy
	scoped.guard = guard(member, project, authorization.ConfigureProject)
	return scoped.CreateEnvironment(ctx, project, name, actorOf(member))
}

func (a *Administration) CollectionKeys(ctx context.Context, member identity.Member, project platform.Project) (any, error) {
	if err := a.read(ctx, guard(member, project, authorization.ConfigureProject)); err != nil {
		return nil, err
	}
	list, err := a.keys.List(ctx, project, 1000)
	return map[string]any{"collection_keys": list}, err
}

func (a *Administration) CreateCollectionKey(ctx context.Context, member identity.Member, project platform.Project, environment string, expires time.Time) (any, error) {
	scoped := *a.keys
	scoped.guard = guard(member, project, authorization.ConfigureProject)
	return scoped.Create(ctx, project, environment, actorOf(member), expires)
}

func (a *Administration) RevokeCollectionKey(ctx context.Context, member identity.Member, project platform.Project, id string) error {
	scoped := *a.keys
	scoped.guard = guard(member, project, authorization.ConfigureProject)
	return scoped.Revoke(ctx, project, id, actorOf(member))
}

func (a *Administration) RotateCollectionKey(ctx context.Context, member identity.Member, project platform.Project, id string, expires time.Time, overlap time.Duration) (any, error) {
	scoped := *a.tokens
	scoped.guard = guard(member, project, authorization.ConfigureProject)
	return scoped.Rotate(ctx, project, id, "ingestion", actorOf(member), expires, overlap)
}

func (a *Administration) Projects(ctx context.Context, member identity.Member) (any, error) {
	if err := a.read(ctx, guard(member, "", authorization.ManageOrganization)); err != nil {
		return nil, err
	}
	list, err := a.tenancy.ListProjects(ctx, member.OrganizationID, 1000)
	return map[string]any{"projects": list}, err
}

func (a *Administration) CreateProject(ctx context.Context, member identity.Member, slug, environment string) (any, error) {
	scoped := *a.tenancy
	scoped.guard = guard(member, "", authorization.ManageOrganization)
	return scoped.CreateProject(ctx, member.OrganizationID, member.UserID, slug, environment, actorOf(member))
}

func (a *Administration) Audit(ctx context.Context, member identity.Member, limit int) (any, error) {
	if err := a.read(ctx, guard(member, "", authorization.ManageOrganization)); err != nil {
		return nil, err
	}
	entries, err := a.data.Audit(ctx, member.OrganizationID, limit)
	return map[string]any{"entries": entries}, err
}
