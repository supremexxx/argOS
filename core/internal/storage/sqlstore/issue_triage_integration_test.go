//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestIssueTriageAuthorization(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role := key("org"), key("triage-user"), key("triage-role")
			m.ok("INSERT INTO users VALUES($1,'triage-user')", user)
			m.ok("INSERT INTO memberships VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles VALUES($1,$2,'developer')", org, role)
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'issues.triage')", org, project("alpha"), user, role)
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			token, err := admin.Create(ctx, project("alpha"), user, "local", time.Now().Add(time.Hour), []string{"issues.triage"})
			if err != nil {
				t.Fatal(err)
			}
			id := key("triage-issue")
			m.ok("INSERT INTO issues VALUES($1,$2,'new',0)", project("alpha"), id)
			handler, err := bootstrap.ManagementHandler(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			call := func(secret, scope, id, body string) int {
				req := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/projects/%s/issues/%s/status", scope, id), bytes.NewBufferString(body))
				if secret != "" {
					req.Header.Set("Authorization", "Bearer "+secret)
				}
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				return res.Code
			}
			payload := `{"status":"investigating"}`
			if c := call("", string(project("alpha")), id, payload); c != 401 {
				t.Fatal("anonymous", c)
			}
			if c := call(token.Secret, string(project("beta")), id, payload); c != 404 {
				t.Fatal("project", c)
			}
			if c := call(token.Secret, string(project("alpha")), key("missing"), payload); c != 404 {
				t.Fatal("missing", c)
			}
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"unknown"}`); c != 400 {
				t.Fatal("status", c)
			}
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"new","status":"resolved"}`); c != 400 {
				t.Fatal("duplicate status", c)
			}
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"resolved","extra":true}`); c != 400 {
				t.Fatal("unknown field", c)
			}
			if c := call(token.Secret, string(project("alpha")), id, payload); c != 204 {
				t.Fatal("allowed", c)
			}
			if c := call(token.Secret, string(project("alpha")), id, payload); c != 204 {
				t.Fatal("idempotent", c)
			}
			if n := m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1 AND issue_id=$2 AND status='investigating'", project("alpha"), id); n != 1 {
				t.Fatal("state", n)
			}
			if n := m.number("SELECT COUNT(*) FROM audit_logs WHERE action='issue.status.investigating' AND resource=$1", id); n != 1 {
				t.Fatal("audit", n)
			}
			m.ok("DELETE FROM token_permissions WHERE org_id=$1 AND credential_id=$2 AND permission='issues.triage'", org, token.ID)
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"resolved"}`); c != 404 {
				t.Fatal("scope", c)
			}
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'issues.triage')", org, token.ID)
			m.ok("UPDATE roles SET name='viewer' WHERE org_id=$1 AND role_id=$2", org, role)
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"resolved"}`); c != 404 {
				t.Fatal("viewer", c)
			}
			m.ok("UPDATE roles SET name='project_admin' WHERE org_id=$1 AND role_id=$2", org, role)
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"resolved"}`); c != 404 {
				t.Fatal("admin without MFA", c)
			}
			factor, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			otpSecret, err := factor.Enroll(ctx, org, user, "local")
			if err != nil {
				t.Fatal(err)
			}
			access, err := sqlstore.NewManagementAccess(db)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "https://localhost/", nil)
			req.Header.Set("Authorization", "Bearer "+token.Secret)
			principal, err := access.Authenticate(req)
			if err != nil {
				t.Fatal(err)
			}
			if err = factor.Verify(ctx, principal, testOTP(otpSecret, time.Now().Unix()/30)); err != nil {
				t.Fatal(err)
			}
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"acknowledged"}`); c != 204 {
				t.Fatal("admin with MFA", c)
			}
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"investigating"}`); c != 204 {
				t.Fatal("restore status", c)
			}
			m.ok("UPDATE roles SET name='developer' WHERE org_id=$1 AND role_id=$2", org, role)
			if engine == "sqlite3" {
				m.ok(`CREATE TRIGGER deny_triage BEFORE INSERT ON audit_logs WHEN NEW.action='issue.status.resolved' BEGIN SELECT RAISE(ABORT,'test'); END`)
			} else {
				m.ok(`CREATE FUNCTION deny_triage() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='issue.status.resolved' THEN RAISE EXCEPTION 'test'; END IF; RETURN NEW; END $$`)
				m.ok(`CREATE TRIGGER deny_triage BEFORE INSERT ON audit_logs FOR EACH ROW EXECUTE FUNCTION deny_triage()`)
			}
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"resolved"}`); c != 503 {
				t.Fatal("audit failure", c)
			}
			if n := m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1 AND issue_id=$2 AND status='investigating'", project("alpha"), id); n != 1 {
				t.Fatal("audit failure was not rolled back", n)
			}
			m.ok("INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,'test','grant.revoke','success',$3,1)", org, key("triage-revocation"), id)
			m.ok("UPDATE grants SET revoked_audit_id=$1 WHERE org_id=$2 AND user_id=$3 AND permission='issues.triage'", key("triage-revocation"), org, user)
			if c := call(token.Secret, string(project("alpha")), id, `{"status":"ignored"}`); c != 404 {
				t.Fatal("revoked grant", c)
			}
			if n := m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1 AND issue_id=$2 AND status='investigating'", project("alpha"), id); n != 1 {
				t.Fatal("revoked grant changed state", n)
			}
			m.ok("UPDATE credentials SET revoked_at=$1 WHERE org_id=$2 AND credential_id=$3", time.Now().UnixMicro(), org, token.ID)
			if c := call(token.Secret, string(project("alpha")), id, payload); c != 401 {
				t.Fatal("revoked", c)
			}
		})
	}
}
