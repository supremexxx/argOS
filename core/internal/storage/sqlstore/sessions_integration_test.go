//go:build integration

package sqlstore_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestSessionLifecycle(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role := key("org"), key("session-user"), key("session-role")
			m.ok("INSERT INTO users VALUES($1,'session-user')", user)
			m.ok("INSERT INTO memberships VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles VALUES($1,$2,'viewer')", org, role)
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", org, project("alpha"), user, role)
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			token, err := admin.Create(ctx, project("alpha"), user, "local", time.Now().Add(time.Hour), []string{"events.read"})
			if err != nil {
				t.Fatal(err)
			}
			access, err := sqlstore.NewManagementAccess(db)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest("GET", "https://localhost/", nil)
			request.Header.Set("Authorization", "Bearer "+token.Secret)
			principal, err := access.Authenticate(request)
			if err != nil {
				t.Fatal(err)
			}
			store, err := sqlstore.NewSessionStore(db)
			if err != nil {
				t.Fatal(err)
			}
			session, err := store.Issue(ctx, principal)
			if err != nil {
				t.Fatal(err)
			}
			if session.Session == "" || session.CSRF == "" || session.Session == session.CSRF || session.ExpiresAt.After(token.ExpiresAt) {
				t.Fatal("invalid secrets or expiry")
			}
			got, err := store.Authenticate(ctx, session.Session, "", false)
			if err != nil || got.UserID != user || got.CredentialID != token.ID {
				t.Fatal(got, err)
			}
			if _, err = store.Authenticate(ctx, session.Session, "incorrect", true); !errors.Is(err, platform.Forbidden) {
				t.Fatal("invalid csrf", err)
			}
			if _, err = store.Authenticate(ctx, session.Session, session.CSRF, true); err != nil {
				t.Fatal(err)
			}
			if _, err = store.Rotate(ctx, session.Session, "invalid"); !errors.Is(err, platform.Forbidden) {
				t.Fatal("rotation without csrf", err)
			}
			rotated, err := store.Rotate(ctx, session.Session, session.CSRF)
			if err != nil {
				t.Fatal(err)
			}
			if rotated.Session == session.Session || rotated.CSRF == session.CSRF || !rotated.ExpiresAt.Equal(session.ExpiresAt) {
				t.Fatal("rotation")
			}
			if _, err = store.Authenticate(ctx, session.Session, "", false); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("old session active", err)
			}
			if _, err = store.Authenticate(ctx, rotated.Session, rotated.CSRF, true); err != nil {
				t.Fatal(err)
			}
			if err = store.Revoke(ctx, rotated.Session); err != nil {
				t.Fatal(err)
			}
			if err = store.Revoke(ctx, rotated.Session); err != nil {
				t.Fatal(err)
			}
			if _, err = store.Authenticate(ctx, rotated.Session, "", false); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("logout", err)
			}
			session, err = store.Issue(ctx, principal)
			if err != nil {
				t.Fatal(err)
			}
			m.ok("UPDATE management_sessions SET idle_until=0 WHERE revoked_at IS NULL")
			if _, err = store.Authenticate(ctx, session.Session, "", false); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("idle expiry", err)
			}
			session, err = store.Issue(ctx, principal)
			if err != nil {
				t.Fatal(err)
			}
			m.ok("UPDATE management_sessions SET created_at=0,idle_until=1,expires_at=1 WHERE revoked_at IS NULL")
			if _, err = store.Authenticate(ctx, session.Session, "", false); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("absolute expiry", err)
			}
			session, err = store.Issue(ctx, principal)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			results := make(chan error, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); _, err := store.Rotate(ctx, session.Session, session.CSRF); results <- err }()
			}
			wg.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else if !errors.Is(err, platform.Unauthorized) {
					t.Fatal("concurrent rotation", err)
				}
			}
			if successes != 1 {
				t.Fatal("multiple session rotations", successes)
			}
			session, err = store.Issue(ctx, principal)
			if err != nil {
				t.Fatal(err)
			}
			if err = admin.Revoke(ctx, project("alpha"), token.ID, "local"); err != nil {
				t.Fatal(err)
			}
			if _, err = store.Authenticate(ctx, session.Session, "", false); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("source revocation", err)
			}
		})
	}
}
