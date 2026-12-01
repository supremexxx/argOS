package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// Tenancy manages the projects and environments of an initialized instance.
type Tenancy struct {
	db    *sql.DB
	guard Guard
}

type ProjectInfo struct {
	ID   platform.Project `json:"project_id"`
	Slug string           `json:"slug"`
}
type EnvironmentInfo struct {
	ID      string           `json:"environment_id"`
	Project platform.Project `json:"project_id"`
	Name    string           `json:"name"`
}

func NewTenancy(db *sql.DB) (*Tenancy, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &Tenancy{db: db}, nil
}

// CreateProject is a privileged local operation. It creates a project and its
// first environment, and grants the management permissions on it to an owner of
// the organization, in one audited transaction.
func (t *Tenancy) CreateProject(ctx context.Context, org, owner, slug, environment, actor string) (Instance, error) {
	var empty Instance
	if org == "" || owner == "" || !ValidLabel(slug) || !ValidLabel(environment) || actor == "" || len(actor) > 256 {
		return empty, platform.Validation
	}
	var ids [3]string
	for i := range ids {
		id, err := randomID()
		if err != nil {
			return empty, platform.Unavailable
		}
		ids[i] = id
	}
	project, environmentID, audit := ids[0], ids[1], ids[2]
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = t.guard.check(ctx, tx); err != nil {
		return empty, err
	}
	// Writing first locks the organization, and the database on SQLite, before
	// the ownership read.
	n, err := affected(ctx, tx, `UPDATE organizations SET name=name WHERE org_id=$1`, org)
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, platform.NotFound
	}
	var role string
	err = tx.QueryRowContext(ctx, `SELECT r.role_id FROM grants g JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id WHERE g.org_id=$1 AND g.user_id=$2 AND g.revoked_audit_id IS NULL AND lower(r.name) IN ('organization_owner','owner') ORDER BY r.role_id LIMIT 1`, org, owner).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, platform.Forbidden
	}
	if err != nil {
		return empty, dbError(ctx, err)
	}
	n, err = affected(ctx, tx, `INSERT INTO projects(project_id,org_id,slug) VALUES($1,$2,$3) ON CONFLICT(org_id,slug) DO NOTHING`, project, org, slug)
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, platform.Conflict
	}
	if _, err = affected(ctx, tx, `INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,$3)`, project, environmentID, environment); err != nil {
		return empty, err
	}
	for _, permission := range ownerPermissions {
		if _, err = affected(ctx, tx, `INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,$5)`, org, project, owner, role, permission); err != nil {
			return empty, err
		}
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'project.create','success',$4,$5)`, org, audit, actor, project, time.Now().UTC().UnixMicro()); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return Instance{Organization: org, Project: platform.Project(project), Environment: environmentID, Owner: owner, Permissions: append([]string(nil), ownerPermissions...)}, nil
}

// CreateEnvironment is a privileged local operation, audited with the change.
func (t *Tenancy) CreateEnvironment(ctx context.Context, project platform.Project, name, actor string) (EnvironmentInfo, error) {
	var empty EnvironmentInfo
	if project == "" || !ValidLabel(name) || actor == "" || len(actor) > 256 {
		return empty, platform.Validation
	}
	id, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	audit, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = t.guard.check(ctx, tx); err != nil {
		return empty, err
	}
	n, err := affected(ctx, tx, `UPDATE projects SET slug=slug WHERE project_id=$1`, project)
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, platform.NotFound
	}
	var org string
	if err = tx.QueryRowContext(ctx, `SELECT org_id FROM projects WHERE project_id=$1`, project).Scan(&org); err != nil {
		return empty, dbError(ctx, err)
	}
	n, err = affected(ctx, tx, `INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,$3) ON CONFLICT(project_id,name) DO NOTHING`, project, id, name)
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, platform.Conflict
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'environment.create','success',$4,$5)`, org, audit, actor, id, time.Now().UTC().UnixMicro()); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return EnvironmentInfo{ID: id, Project: project, Name: name}, nil
}

// ListProjects returns the projects of an organization, ordered by slug.
func (t *Tenancy) ListProjects(ctx context.Context, org string, limit int) ([]ProjectInfo, error) {
	if org == "" || limit < 1 || limit > 1000 {
		return nil, platform.Validation
	}
	rows, err := t.db.QueryContext(ctx, `SELECT project_id,slug FROM projects WHERE org_id=$1 ORDER BY slug,project_id LIMIT $2`, org, limit)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []ProjectInfo{}
	for rows.Next() {
		var item ProjectInfo
		if err = rows.Scan(&item.ID, &item.Slug); err != nil {
			return nil, dbError(ctx, err)
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}

// ListEnvironments returns the environments of a project, ordered by name.
func (t *Tenancy) ListEnvironments(ctx context.Context, project platform.Project, limit int) ([]EnvironmentInfo, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return nil, platform.Validation
	}
	rows, err := t.db.QueryContext(ctx, `SELECT environment_id,name FROM environments WHERE project_id=$1 ORDER BY name,environment_id LIMIT $2`, project, limit)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []EnvironmentInfo{}
	for rows.Next() {
		item := EnvironmentInfo{Project: project}
		if err = rows.Scan(&item.ID, &item.Name); err != nil {
			return nil, dbError(ctx, err)
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}
