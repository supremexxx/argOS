//go:build integration

package sqlstore_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestPasswordsAndSessionRevocation(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role := key("org"), key("password-user"), key("password-role")
			m.ok("INSERT INTO users VALUES($1,'login-name')", user)
			m.ok("INSERT INTO memberships VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles VALUES($1,$2,'viewer')", org, role)
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", org, project("alpha"), user, role)
			hasher, err := identity.NewPasswordHasher(2)
			if err != nil {
				t.Fatal(err)
			}
			pw, err := sqlstore.NewPasswords(db, hasher)
			if err != nil {
				t.Fatal(err)
			}
			if err = pw.Set(ctx, user, "local-uid:1", "unique secure passphrase 2749"); err != nil {
				t.Fatal(err)
			}
			if id, err := pw.Verify(ctx, "login-name", "unique secure passphrase 2749"); err != nil || id != user {
				t.Fatal(id, err)
			}
			for i := 0; i < 5; i++ {
				if _, err = pw.Verify(ctx, "login-name", "incorrect password"); !errors.Is(err, platform.Unauthorized) {
					t.Fatal(err)
				}
			}
			if _, err = pw.Verify(ctx, "login-name", "unique secure passphrase 2749"); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("lockout", err)
			}
			if _, err = pw.Verify(ctx, "unknown", "unique secure passphrase 2749"); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("unknown login", err)
			}
			admin, _ := sqlstore.NewTokenAdmin(db)
			token, err := admin.Create(ctx, project("alpha"), user, "local", time.Now().Add(time.Hour), []string{"events.read"})
			if err != nil {
				t.Fatal(err)
			}
			access, _ := sqlstore.NewManagementAccess(db)
			request := httptest.NewRequest("GET", "https://localhost/", nil)
			request.Header.Set("Authorization", "Bearer "+token.Secret)
			principal, err := access.Authenticate(request)
			if err != nil {
				t.Fatal(err)
			}
			sessions, _ := sqlstore.NewSessionStore(db)
			session, err := sessions.Issue(ctx, principal)
			if err != nil {
				t.Fatal(err)
			}
			if err = pw.Set(ctx, user, "local-uid:1", "another unique passphrase 4972"); err != nil {
				t.Fatal(err)
			}
			if _, err = sessions.Authenticate(ctx, session.Session, "", false); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("session survives password change", err)
			}
			if _, err = pw.Verify(ctx, "login-name", "unique secure passphrase 2749"); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("old password", err)
			}
			if id, err := pw.Verify(ctx, "login-name", "another unique passphrase 4972"); err != nil || id != user {
				t.Fatal(id, err)
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action='password.set' AND actor='local-uid:1'") != 2 {
				t.Fatal("audit")
			}
		})
	}
}
