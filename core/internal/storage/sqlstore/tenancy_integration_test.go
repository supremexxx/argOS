//go:build integration

package sqlstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

func TestProjectsAndEnvironments(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, _ := blankDatabase(t, engine)
			if err := migrations.Apply(ctx, db, engine); err != nil {
				t.Fatal(err)
			}
			m := modelTest{t, db, engine}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			instance, err := provisioner.Initialize(ctx, sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}, "local-uid:1")
			if err != nil {
				t.Fatal(err)
			}
			tenancy, err := sqlstore.NewTenancy(db)
			if err != nil {
				t.Fatal(err)
			}
			outsider := key("outsider")
			m.ok("INSERT INTO users(user_id,identity_key) VALUES($1,'outsider')", outsider)
			m.ok("INSERT INTO memberships(org_id,user_id) VALUES($1,$2)", instance.Organization, outsider)
			if _, err = tenancy.CreateProject(ctx, instance.Organization, outsider, "web", "production", "local-uid:1"); !errors.Is(err, platform.Forbidden) {
				t.Fatal("non-owner granted", err)
			}
			if _, err = tenancy.CreateProject(ctx, key("missing"), instance.Owner, "web", "production", "local-uid:1"); !errors.Is(err, platform.NotFound) {
				t.Fatal("unknown organization", err)
			}
			if _, err = tenancy.CreateProject(ctx, instance.Organization, instance.Owner, " web", "production", "local-uid:1"); !errors.Is(err, platform.Validation) {
				t.Fatal("invalid slug", err)
			}
			if _, err = tenancy.CreateProject(ctx, instance.Organization, instance.Owner, "mobile", "production", "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("duplicate slug", err)
			}
			if m.number("SELECT COUNT(*) FROM projects") != 1 || m.number("SELECT COUNT(*) FROM audit_logs") != 1 {
				t.Fatal("refused creation left data")
			}
			web, err := tenancy.CreateProject(ctx, instance.Organization, instance.Owner, "web", "production", "local-uid:1")
			if err != nil || web.Project == instance.Project || web.Environment == instance.Environment {
				t.Fatal("second project", web, err)
			}
			if m.number("SELECT COUNT(*) FROM grants WHERE project_id=$1 AND user_id=$2", web.Project, instance.Owner) != 6 {
				t.Fatal("owner grants")
			}
			staging, err := tenancy.CreateEnvironment(ctx, web.Project, "staging", "local-uid:1")
			if err != nil || staging.Project != web.Project {
				t.Fatal("environment", staging, err)
			}
			if _, err = tenancy.CreateEnvironment(ctx, web.Project, "staging", "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("duplicate environment", err)
			}
			if _, err = tenancy.CreateEnvironment(ctx, project("missing"), "staging", "local-uid:1"); !errors.Is(err, platform.NotFound) {
				t.Fatal("unknown project", err)
			}
			projects, err := tenancy.ListProjects(ctx, instance.Organization, 10)
			if err != nil || len(projects) != 2 || projects[0].ID != instance.Project || projects[1].ID != web.Project || projects[1].Slug != "web" {
				t.Fatal("projects", projects, err)
			}
			environments, err := tenancy.ListEnvironments(ctx, web.Project, 10)
			if err != nil || len(environments) != 2 || environments[0].ID != web.Environment || environments[1] != staging {
				t.Fatal("environments", environments, err)
			}
			keys, err := sqlstore.NewCollectionKeys(db)
			if err != nil {
				t.Fatal(err)
			}
			expires := time.Now().Add(time.Hour)
			if _, err = keys.Create(ctx, instance.Project, staging.ID, "local-uid:1", expires); !errors.Is(err, platform.NotFound) {
				t.Fatal("environment crossed projects", err)
			}
			if _, err = keys.Create(ctx, web.Project, staging.ID, "local-uid:1", expires); err != nil {
				t.Fatal(err)
			}
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = admin.Create(ctx, web.Project, instance.Owner, "local-uid:1", expires, web.Permissions); err != nil {
				t.Fatal("owner token on the new project", err)
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action IN ('project.create','environment.create')") != 2 {
				t.Fatal("audit entries")
			}
		})
	}
}
