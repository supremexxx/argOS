package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// rolePermissions is the whole of what assigning a role grants (ADR 0002).
var rolePermissions = map[authorization.Role][]string{
	authorization.Viewer:            {"events.read", "issues.read"},
	authorization.Developer:         {"events.read", "issues.read", "issues.triage"},
	authorization.ProjectAdmin:      {"events.read", "issues.read", "issues.triage", "jobs.cancel", "jobs.replay"},
	authorization.OrganizationOwner: ownerPermissions,
}

// Members assigns project roles through local database access.
type Members struct {
	db    *sql.DB
	guard Guard
}

// MemberInfo is a member's active access to one project.
type MemberInfo struct {
	User        string   `json:"user_id"`
	Login       string   `json:"login"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
}

func NewMembers(db *sql.DB) (*Members, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &Members{db: db}, nil
}

// ValidLogin accepts the lowercase identifier that sign-in matches exactly.
func ValidLogin(login string) bool {
	return ValidLabel(login) && strings.ToLower(login) == login
}

type membership struct {
	tx          *sql.Tx
	org, user   string
	audit       string
	now         int64
	permissions map[string]bool
	roles       map[string]bool
}

// open locks the project, resolves or creates the user and reads the active
// grants. The first statement writes, which serializes concurrent changes.
func (m *Members) open(ctx context.Context, project platform.Project, login string, create bool) (membership, error) {
	var state membership
	audit, err := randomID()
	if err != nil {
		return state, platform.Unavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return state, dbError(ctx, err)
	}
	state = membership{tx: tx, audit: audit, now: time.Now().UTC().UnixMicro(), permissions: map[string]bool{}, roles: map[string]bool{}}
	fail := func(err error) (membership, error) {
		_ = tx.Rollback()
		return membership{}, err
	}
	if err = m.guard.check(ctx, tx); err != nil {
		return fail(err)
	}
	n, err := affected(ctx, tx, `UPDATE projects SET slug=slug WHERE project_id=$1`, project)
	if err != nil {
		return fail(err)
	}
	if n != 1 {
		return fail(platform.NotFound)
	}
	if err = tx.QueryRowContext(ctx, `SELECT org_id FROM projects WHERE project_id=$1`, project).Scan(&state.org); err != nil {
		return fail(dbError(ctx, err))
	}
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM users WHERE identity_key=$1`, login).Scan(&state.user)
	if errors.Is(err, sql.ErrNoRows) {
		if !create {
			return fail(platform.NotFound)
		}
		if state.user, err = randomID(); err != nil {
			return fail(platform.Unavailable)
		}
		if _, err := affected(ctx, tx, `INSERT INTO users(user_id,identity_key) VALUES($1,$2)`, state.user, login); err != nil {
			return fail(err)
		}
	} else if err != nil {
		return fail(dbError(ctx, err))
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.name,g.permission FROM grants g JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id WHERE g.project_id=$1 AND g.user_id=$2 AND g.revoked_audit_id IS NULL`, project, state.user)
	if err != nil {
		return fail(dbError(ctx, err))
	}
	defer rows.Close()
	for rows.Next() {
		var role, permission string
		if err = rows.Scan(&role, &permission); err != nil {
			return fail(dbError(ctx, err))
		}
		state.roles[strings.ToLower(role)] = true
		state.permissions[permission] = true
	}
	if err = rows.Err(); err != nil {
		return fail(dbError(ctx, err))
	}
	return state, nil
}

func (s membership) isOwner() bool {
	return s.roles["organization_owner"] || s.roles["owner"]
}

// keepsAnOwner refuses a change that would leave the project without an owner.
func (s membership) keepsAnOwner(ctx context.Context, project platform.Project) error {
	var others int
	err := s.tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT g.user_id) FROM grants g JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id WHERE g.project_id=$1 AND g.user_id<>$2 AND g.revoked_audit_id IS NULL AND lower(r.name) IN ('organization_owner','owner')`, project, s.user).Scan(&others)
	if err != nil {
		return dbError(ctx, err)
	}
	if others == 0 {
		return platform.Conflict
	}
	return nil
}

func (s membership) record(ctx context.Context, actor, action string) error {
	_, err := affected(ctx, s.tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,$4,'success',$5,$6)`, s.org, s.audit, actor, action, s.user, s.now)
	return err
}

// revoke ends the member's grants, tokens and sessions on the project. The
// audit entry must already exist.
func (s membership) revoke(ctx context.Context, project platform.Project) error {
	if _, err := affected(ctx, s.tx, `UPDATE grants SET revoked_audit_id=$1 WHERE project_id=$2 AND user_id=$3 AND revoked_audit_id IS NULL`, s.audit, project, s.user); err != nil {
		return err
	}
	if _, err := affected(ctx, s.tx, `UPDATE management_sessions SET revoked_at=$1 WHERE project_id=$2 AND user_id=$3 AND revoked_at IS NULL`, s.now, project, s.user); err != nil {
		return err
	}
	_, err := affected(ctx, s.tx, `UPDATE credentials SET revoked_at=$1 WHERE project_id=$2 AND user_id=$3 AND kind IN ('token','user_session') AND revoked_at IS NULL`, s.now, project, s.user)
	return err
}

// Assign gives a login exactly one role on a project, creating the user and
// organization membership when needed. Changing a role revokes the member's
// tokens and sessions on the project. Assigning the current role does nothing.
func (m *Members) Assign(ctx context.Context, project platform.Project, login string, role authorization.Role, actor string) (MemberInfo, error) {
	var empty MemberInfo
	permissions, known := rolePermissions[role]
	if project == "" || !known || !ValidLogin(login) || actor == "" || len(actor) > 256 {
		return empty, platform.Validation
	}
	state, err := m.open(ctx, project, login, true)
	if err != nil {
		return empty, err
	}
	defer state.tx.Rollback()
	info := MemberInfo{User: state.user, Login: login, Roles: []string{string(role)}, Permissions: append([]string(nil), permissions...)}
	sort.Strings(info.Permissions)
	same := len(state.roles) == 1 && state.roles[string(role)] && len(state.permissions) == len(permissions)
	for _, permission := range permissions {
		same = same && state.permissions[permission]
	}
	if same {
		return info, nil
	}
	if state.isOwner() && role != authorization.OrganizationOwner {
		if err = state.keepsAnOwner(ctx, project); err != nil {
			return empty, err
		}
	}
	if _, err = affected(ctx, state.tx, `INSERT INTO memberships(org_id,user_id) VALUES($1,$2) ON CONFLICT(org_id,user_id) DO NOTHING`, state.org, state.user); err != nil {
		return empty, err
	}
	if err = state.record(ctx, actor, "member.assign."+string(role)); err != nil {
		return empty, err
	}
	if len(state.roles) > 0 {
		if err = state.revoke(ctx, project); err != nil {
			return empty, err
		}
	}
	roleID, err := ensureRole(ctx, state.tx, state.org, role)
	if err != nil {
		return empty, err
	}
	for _, permission := range permissions {
		if _, err = affected(ctx, state.tx, `INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,$5)`, state.org, project, state.user, roleID, permission); err != nil {
			return empty, err
		}
	}
	if err = state.tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return info, nil
}

func ensureRole(ctx context.Context, tx *sql.Tx, org string, role authorization.Role) (string, error) {
	id, err := randomID()
	if err != nil {
		return "", platform.Unavailable
	}
	if _, err = affected(ctx, tx, `INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,$3) ON CONFLICT(org_id,name) DO NOTHING`, org, id, string(role)); err != nil {
		return "", err
	}
	if err = tx.QueryRowContext(ctx, `SELECT role_id FROM roles WHERE org_id=$1 AND name=$2`, org, string(role)).Scan(&id); err != nil {
		return "", dbError(ctx, err)
	}
	return id, nil
}

// Remove ends all of a member's access to a project.
func (m *Members) Remove(ctx context.Context, project platform.Project, login, actor string) error {
	if project == "" || !ValidLogin(login) || actor == "" || len(actor) > 256 {
		return platform.Validation
	}
	state, err := m.open(ctx, project, login, false)
	if err != nil {
		return err
	}
	defer state.tx.Rollback()
	if len(state.roles) == 0 {
		return platform.NotFound
	}
	if state.isOwner() {
		if err = state.keepsAnOwner(ctx, project); err != nil {
			return err
		}
	}
	if err = state.record(ctx, actor, "member.remove"); err != nil {
		return err
	}
	if err = state.revoke(ctx, project); err != nil {
		return err
	}
	// Leaving the organization's last project ends the member's passkeys there,
	// so that a later invitation does not revive them.
	if _, err = affected(ctx, state.tx, `UPDATE passkeys SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND revoked_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM grants g WHERE g.org_id=passkeys.org_id AND g.user_id=passkeys.user_id AND g.revoked_audit_id IS NULL)`, state.now, state.org, state.user); err != nil {
		return err
	}
	if err = state.tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// List returns the members with active access to a project, ordered by login.
func (m *Members) List(ctx context.Context, project platform.Project, limit int) ([]MemberInfo, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return nil, platform.Validation
	}
	rows, err := m.db.QueryContext(ctx, `SELECT u.user_id,u.identity_key,r.name,g.permission FROM grants g JOIN users u ON u.user_id=g.user_id JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id
 WHERE g.project_id=$1 AND g.revoked_audit_id IS NULL AND g.user_id IN (SELECT DISTINCT user_id FROM grants WHERE project_id=$1 AND revoked_audit_id IS NULL ORDER BY user_id LIMIT $2) ORDER BY u.identity_key,r.name,g.permission`, project, limit)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []MemberInfo{}
	for rows.Next() {
		var user, login, role, permission string
		if err = rows.Scan(&user, &login, &role, &permission); err != nil {
			return nil, dbError(ctx, err)
		}
		if len(out) == 0 || out[len(out)-1].User != user {
			out = append(out, MemberInfo{User: user, Login: login})
		}
		last := &out[len(out)-1]
		if len(last.Roles) == 0 || last.Roles[len(last.Roles)-1] != role {
			last.Roles = append(last.Roles, role)
		}
		last.Permissions = append(last.Permissions, permission)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}
