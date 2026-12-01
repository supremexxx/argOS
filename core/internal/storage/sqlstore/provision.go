package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// InstanceSpec names the first tenancy rows of a new instance.
type InstanceSpec struct {
	Organization string
	Project      string
	Environment  string
	Owner        string
}

// ValidLabel accepts a bounded printable label without surrounding spaces.
func ValidLabel(value string) bool {
	return value != "" && len(value) <= 256 && utf8.ValidString(value) && strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}

// Validate requires bounded labels and a lowercase owner login, which login
// matches exactly.
func (s InstanceSpec) Validate() error {
	for _, value := range []string{s.Organization, s.Project, s.Environment, s.Owner} {
		if !ValidLabel(value) {
			return platform.Validation
		}
	}
	if strings.ToLower(s.Owner) != s.Owner {
		return platform.Validation
	}
	return nil
}

// Instance identifies the rows created by Initialize. It carries no secret.
type Instance struct {
	Organization string           `json:"organization_id"`
	Project      platform.Project `json:"project_id"`
	Environment  string           `json:"environment_id"`
	Owner        string           `json:"user_id"`
	Permissions  []string         `json:"permissions"`
}

var ownerPermissions = []string{"events.read", "issues.read", "issues.triage", "jobs.cancel", "jobs.replay", "events.export"}

// Provisioner performs the first initialization of an empty instance.
type Provisioner struct {
	db   *sql.DB
	lock string
}

func NewProvisioner(db *sql.DB, engine string) (*Provisioner, error) {
	if db == nil {
		return nil, platform.Validation
	}
	switch engine {
	case "sqlite3":
		// A write, even of no row, takes the database write lock.
		return &Provisioner{db: db, lock: `UPDATE organizations SET name=name`}, nil
	case "postgres":
		return &Provisioner{db: db, lock: `LOCK TABLE organizations IN EXCLUSIVE MODE`}, nil
	default:
		return nil, platform.Validation
	}
}

// Initialize is a privileged local operation. It creates the owner and the
// first organization, project and environment in one audited transaction, and
// returns Conflict once any organization or user exists. It sets no password,
// MFA factor or credential.
func (p *Provisioner) Initialize(ctx context.Context, spec InstanceSpec, actor string) (Instance, error) {
	return p.create(ctx, spec, actor, true, nil, nil)
}

// AddOrganization creates a further organization with its first project,
// environment and owner on an initialized instance. An existing user is reused.
func (p *Provisioner) AddOrganization(ctx context.Context, spec InstanceSpec, actor string) (Instance, error) {
	return p.create(ctx, spec, actor, false, nil, nil)
}

// create runs before after taking the lock and after once the rows exist, both
// inside the creating transaction.
func (p *Provisioner) create(ctx context.Context, spec InstanceSpec, actor string, first bool, before func(*sql.Tx) error, after func(*sql.Tx, Instance) error) (Instance, error) {
	var empty Instance
	if err := spec.Validate(); err != nil {
		return empty, err
	}
	if actor == "" || len(actor) > 256 {
		return empty, platform.Validation
	}
	var ids [6]string
	for i := range ids {
		id, err := randomID()
		if err != nil {
			return empty, platform.Unavailable
		}
		ids[i] = id
	}
	org, project, environment, user, role, audit := ids[0], ids[1], ids[2], ids[3], ids[4], ids[5]
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	// Serialize concurrent initializations before checking for existing rows.
	if _, err = tx.ExecContext(ctx, p.lock); err != nil {
		return empty, dbError(ctx, err)
	}
	if before != nil {
		if err = before(tx); err != nil {
			return empty, err
		}
	}
	var existing int
	err = tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM organizations)+(SELECT COUNT(*) FROM users)`).Scan(&existing)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if first == (existing != 0) {
		return empty, platform.Conflict
	}
	insertUser := true
	var known string
	switch err = tx.QueryRowContext(ctx, `SELECT user_id FROM users WHERE identity_key=$1`, spec.Owner).Scan(&known); {
	case err == nil:
		user, insertUser = known, false
	case !errors.Is(err, sql.ErrNoRows):
		return empty, dbError(ctx, err)
	}
	type statement struct {
		query string
		args  []any
	}
	statements := []statement{
		{`INSERT INTO organizations(org_id,name) VALUES($1,$2)`, []any{org, spec.Organization}},
		{`INSERT INTO projects(project_id,org_id,slug) VALUES($1,$2,$3)`, []any{project, org, spec.Project}},
		{`INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,$3)`, []any{project, environment, spec.Environment}},
		{`INSERT INTO memberships(org_id,user_id) VALUES($1,$2)`, []any{org, user}},
		{`INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,'organization_owner')`, []any{org, role}},
	}
	if insertUser {
		statements = append([]statement{{`INSERT INTO users(user_id,identity_key) VALUES($1,$2)`, []any{user, spec.Owner}}}, statements...)
	}
	action := "organization.create"
	if first {
		action = "instance.init"
	}
	statements = append(statements, statement{`INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,$4,'success',$5,$6)`, []any{org, audit, actor, action, user, time.Now().UTC().UnixMicro()}})
	for _, permission := range ownerPermissions {
		statements = append(statements, statement{`INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,$5)`, []any{org, project, user, role, permission}})
	}
	for _, s := range statements {
		if _, err = tx.ExecContext(ctx, s.query, s.args...); err != nil {
			return empty, dbError(ctx, err)
		}
	}
	instance := Instance{Organization: org, Project: platform.Project(project), Environment: environment, Owner: user, Permissions: append([]string(nil), ownerPermissions...)}
	if after != nil {
		if err = after(tx, instance); err != nil {
			return empty, err
		}
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return instance, nil
}
