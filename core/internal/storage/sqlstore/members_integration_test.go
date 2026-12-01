//go:build integration

package sqlstore_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

func TestProjectMembers(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, _ := blankDatabase(t, engine)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(migrations.Apply(ctx, db, engine))
			m := modelTest{t, db, engine}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			must(err)
			instance, err := provisioner.Initialize(ctx, sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}, "local-uid:1")
			must(err)
			members, err := sqlstore.NewMembers(db)
			must(err)
			tokens, err := sqlstore.NewTokenAdmin(db)
			must(err)
			access, err := sqlstore.NewManagementAccess(db)
			must(err)
			project := instance.Project
			for name, call := range map[string]func() error{
				"role": func() error {
					_, err := members.Assign(ctx, project, "dev@example.test", authorization.InstanceAdmin, "local-uid:1")
					return err
				},
				"login": func() error {
					_, err := members.Assign(ctx, project, "Dev@example.test", authorization.Viewer, "local-uid:1")
					return err
				},
			} {
				if err := call(); !errors.Is(err, platform.Validation) {
					t.Fatal(name, err)
				}
			}
			developer, err := members.Assign(ctx, project, "dev@example.test", authorization.Developer, "local-uid:1")
			must(err)
			if len(developer.Permissions) != 3 {
				t.Fatal(developer)
			}
			if _, err = tokens.Create(ctx, project, developer.User, "local-uid:1", time.Now().Add(time.Hour), []string{"events.export"}); !errors.Is(err, platform.Forbidden) {
				t.Fatal("developer export", err)
			}
			token, err := tokens.Create(ctx, project, developer.User, "local-uid:1", time.Now().Add(time.Hour), developer.Permissions)
			must(err)
			request := httptest.NewRequest("GET", "https://localhost/", nil)
			request.Header.Set("Authorization", "Bearer "+token.Secret)
			principal, err := access.Authenticate(request)
			must(err)
			must(access.CanListEvents(ctx, principal, project))
			audits := m.number("SELECT COUNT(*) FROM audit_logs")
			_, err = members.Assign(ctx, project, "dev@example.test", authorization.Developer, "local-uid:1")
			must(err)
			if m.number("SELECT COUNT(*) FROM audit_logs") != audits {
				t.Fatal("repeated assignment audited")
			}
			must(access.CanListEvents(ctx, principal, project))
			// A change of role ends existing credentials.
			_, err = members.Assign(ctx, project, "dev@example.test", authorization.Viewer, "local-uid:1")
			must(err)
			if _, err = access.Authenticate(request); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("token survived a role change", err)
			}
			// The same role can be granted again after revocation.
			_, err = members.Assign(ctx, project, "dev@example.test", authorization.Developer, "local-uid:1")
			must(err)
			list, err := members.List(ctx, project, 10)
			must(err)
			if len(list) != 2 || list[0].Login != "dev@example.test" || len(list[0].Roles) != 1 || list[0].Roles[0] != "developer" || len(list[0].Permissions) != 3 || len(list[1].Permissions) != 6 {
				t.Fatal(list)
			}
			if err = members.Remove(ctx, project, "owner@example.test", "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("last owner removed", err)
			}
			if _, err = members.Assign(ctx, project, "owner@example.test", authorization.Viewer, "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("last owner demoted", err)
			}
			_, err = members.Assign(ctx, project, "second@example.test", authorization.OrganizationOwner, "local-uid:1")
			must(err)
			must(members.Remove(ctx, project, "owner@example.test", "local-uid:1"))
			if err = members.Remove(ctx, project, "owner@example.test", "local-uid:1"); !errors.Is(err, platform.NotFound) {
				t.Fatal("repeated removal", err)
			}
			if err = members.Remove(ctx, project, "nobody@example.test", "local-uid:1"); !errors.Is(err, platform.NotFound) {
				t.Fatal("unknown member", err)
			}
			if _, err = db.Exec("DELETE FROM grants"); err == nil {
				t.Fatal("grant history deleted")
			}
			if _, err = db.Exec("UPDATE grants SET revoked_audit_id=NULL WHERE revoked_audit_id IS NOT NULL"); err == nil {
				t.Fatal("revocation undone")
			}
		})
	}
}
