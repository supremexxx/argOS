//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

func TestAuthorizedJobAPI(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role := key("org"), key("jobs-user"), key("jobs-role")
			m.ok("INSERT INTO users(user_id,identity_key) VALUES($1,'jobs-user')", user)
			m.ok("INSERT INTO memberships VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles VALUES($1,$2,'developer')", org, role)
			for _, p := range []string{"jobs.cancel", "jobs.replay"} {
				m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,$5)", org, project("alpha"), user, role, p)
			}
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			token, err := admin.Create(ctx, project("alpha"), user, "local-uid:1", time.Now().Add(time.Hour), []string{"jobs.cancel", "jobs.replay"})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range []struct{ name, state string }{{"pending-job", "pending"}, {"dead-job", "dead_letter"}} {
				m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at,attempt) VALUES($1,$2,'test',$3,$4,2,0,5)", project("alpha"), key(item.name), item.name, item.state)
			}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'test','foreign','pending',0,0)", project("beta"), key("foreign-job"))
			handler, err := bootstrap.ManagementHandler(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			call := func(tokenValue, projectName, id, action string) int {
				path := fmt.Sprintf("/api/v1/projects/%s/jobs/%s/%s", project(projectName), id, action)
				req := httptest.NewRequest("POST", path, nil)
				if tokenValue != "" {
					req.Header.Set("Authorization", "Bearer "+tokenValue)
				}
				out := httptest.NewRecorder()
				handler.ServeHTTP(out, req)
				return out.Code
			}
			if code := call("", "alpha", key("pending-job"), "cancel"); code != http.StatusUnauthorized {
				t.Fatal("anonymous", code)
			}
			if code := call(token.Secret, "beta", key("foreign-job"), "cancel"); code != http.StatusNotFound {
				t.Fatal("cross project", code)
			}
			if code := call(token.Secret, "alpha", key("foreign-job"), "cancel"); code != http.StatusNotFound {
				t.Fatal("cross resource", code)
			}
			if code := call(token.Secret, "alpha", key("pending-job"), "cancel"); code != http.StatusNoContent {
				t.Fatal("cancel", code)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND state='cancelled'", project("alpha"), key("pending-job")) != 1 {
				t.Fatal("not cancelled")
			}
			if code := call(token.Secret, "alpha", key("dead-job"), "replay"); code != http.StatusNoContent {
				t.Fatal("replay", code)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND state='pending' AND attempt=0 AND idempotency_key='dead-job'", project("alpha"), key("dead-job")) != 1 {
				t.Fatal("replay state")
			}
			if code := call(token.Secret, "alpha", key("dead-job"), "replay"); code != http.StatusConflict {
				t.Fatal("invalid transition", code)
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action IN ('cancel','replay') AND actor=$1", "token:"+token.ID) != 2 {
				t.Fatal("missing audit")
			}
			m.ok("DELETE FROM token_permissions WHERE org_id=$1 AND credential_id=$2 AND permission='jobs.cancel'", org, token.ID)
			if code := call(token.Secret, "alpha", key("dead-job"), "cancel"); code != http.StatusNotFound {
				t.Fatal("revoked scope", code)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND state='pending'", project("alpha"), key("dead-job")) != 1 {
				t.Fatal("unauthorized write")
			}
			m.ok("INSERT INTO token_permissions(org_id,credential_id,permission) VALUES($1,$2,'jobs.cancel')", org, token.ID)
			m.ok("UPDATE roles SET name='viewer' WHERE org_id=$1 AND role_id=$2", org, role)
			if code := call(token.Secret, "alpha", key("dead-job"), "cancel"); code != http.StatusNotFound {
				t.Fatal("viewer mutation", code)
			}
			m.ok("UPDATE roles SET name='project_admin' WHERE org_id=$1 AND role_id=$2", org, role)
			if code := call(token.Secret, "alpha", key("dead-job"), "cancel"); code != http.StatusNotFound {
				t.Fatal("administrator without MFA", code)
			}
			factor, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			secret, err := factor.Enroll(ctx, org, user, "local-uid:1")
			if err != nil {
				t.Fatal(err)
			}
			auth, err := sqlstore.NewManagementAccess(db)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "https://localhost/", nil)
			req.Header.Set("Authorization", "Bearer "+token.Secret)
			principal, err := auth.Authenticate(req)
			if err != nil {
				t.Fatal(err)
			}
			if err = factor.Verify(ctx, principal, testOTP(secret, time.Now().Unix()/30)); err != nil {
				t.Fatal(err)
			}
			if code := call(token.Secret, "alpha", key("dead-job"), "cancel"); code != http.StatusNoContent {
				t.Fatal("administrator with MFA", code)
			}

		})
	}
}

func TestJobPermissionMigration(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role := key("org"), key("migration-user"), key("migration-role")
			m.ok("INSERT INTO users VALUES($1,'migration-user')", user)
			m.ok("INSERT INTO memberships VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles VALUES($1,$2,'developer')", org, role)
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", org, project("alpha"), user, role)
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			token, err := admin.Create(ctx, project("alpha"), user, "local-uid:1", time.Now().Add(time.Hour), []string{"events.read"})
			if err != nil {
				t.Fatal(err)
			}
			m.ok("DROP TABLE token_permissions")
			if engine == "sqlite3" {
				m.ok("CREATE TABLE token_permissions(org_id TEXT NOT NULL,credential_id TEXT NOT NULL,permission TEXT NOT NULL CHECK(permission IN ('events.read','issues.read')),PRIMARY KEY(org_id,credential_id,permission),FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE) STRICT")
			} else {
				m.ok("CREATE TABLE token_permissions(org_id UUID NOT NULL,credential_id UUID NOT NULL,permission TEXT NOT NULL CHECK(permission IN ('events.read','issues.read')),PRIMARY KEY(org_id,credential_id,permission),FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE)")
			}
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'events.read')", org, token.ID)
			m.ok("DELETE FROM schema_migrations WHERE version IN (12,16)")
			if err = migrations.Apply(ctx, db, engine); err != nil {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM token_permissions WHERE org_id=$1 AND credential_id=$2 AND permission='events.read'", org, token.ID) != 1 {
				t.Fatal("existing scope lost")
			}
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'jobs.cancel')", org, token.ID)
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'issues.triage')", org, token.ID)
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'events.export')", org, token.ID)
		})
	}
}
