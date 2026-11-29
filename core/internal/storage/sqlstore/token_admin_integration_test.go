//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestManagementTokenLifecycle(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			m.ok("INSERT INTO users(user_id,identity_key) VALUES($1,'owner')", key("owner"))
			m.ok("INSERT INTO memberships(org_id,user_id) VALUES($1,$2)", key("org"), key("owner"))
			m.ok("INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,'reader')", key("org"), key("reader"))
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", key("org"), project("alpha"), key("owner"), key("reader"))
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			expires := time.Now().Add(time.Hour)
			if _, err = admin.Create(ctx, project("alpha"), key("owner"), "local-uid:42", expires, []string{"issues.read"}); !errors.Is(err, platform.Forbidden) {
				t.Fatal("unauthorized scope", err)
			}
			if _, err = admin.Create(ctx, project("beta"), key("owner"), "local-uid:42", expires, []string{"events.read"}); !errors.Is(err, platform.Forbidden) {
				t.Fatal("cross-project grant", err)
			}
			if _, err = admin.Create(ctx, project("alpha"), key("owner"), "local-uid:42", time.Now().Add(-time.Second), []string{"events.read"}); !errors.Is(err, platform.Validation) {
				t.Fatal("past expiry", err)
			}
			if m.number("SELECT COUNT(*) FROM credentials") != 0 || m.number("SELECT COUNT(*) FROM audit_logs") != 0 {
				t.Fatal("failed create left data")
			}
			token, err := admin.Create(ctx, project("alpha"), key("owner"), "local-uid:42", expires, []string{"events.read"})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(token.Secret, "argos_") || m.number("SELECT COUNT(*) FROM audit_logs WHERE action='token.create'") != 1 {
				t.Fatal("missing secret or audit")
			}
			list, err := admin.List(ctx, project("alpha"), key("owner"), 100)
			if err != nil || len(list) != 1 || list[0].ID != token.ID || len(list[0].Permissions) != 1 {
				t.Fatal(list, err)
			}
			b, _ := json.Marshal(list)
			if strings.Contains(string(b), token.Secret) || strings.Contains(string(b), "fingerprint") {
				t.Fatal("secret returned in metadata")
			}
			eventStore, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = eventStore.StoreAndEnqueue(ctx, project("alpha"), event("event", "log")); err != nil {
				t.Fatal(err)
			}
			if _, err = eventStore.StoreAndEnqueue(ctx, project("beta"), event("foreign", "log")); err != nil {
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
			if err = access.Check(ctx, principal, authorization.Read, authorization.Resource{Project: project("alpha"), Kind: "events", ID: key("event")}); err != nil {
				t.Fatal(err)
			}
			if err = access.Check(ctx, principal, authorization.Read, authorization.Resource{Project: project("alpha"), Kind: "events", ID: key("foreign")}); !errors.Is(err, platform.Forbidden) {
				t.Fatal("cross-project resource accepted", err)
			}
			if err = access.Check(ctx, principal, authorization.Read, authorization.Resource{Project: project("alpha"), Kind: "issues", ID: key("issue")}); !errors.Is(err, platform.Forbidden) {
				t.Fatal("scope elevated", err)
			}
			if err = admin.Revoke(ctx, project("beta"), token.ID, "local-uid:42"); !errors.Is(err, platform.NotFound) {
				t.Fatal("cross project revoke", err)
			}
			var wg sync.WaitGroup
			outcomes := make(chan error, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); outcomes <- admin.Revoke(ctx, project("alpha"), token.ID, "local-uid:42") }()
			}
			wg.Wait()
			close(outcomes)
			for err := range outcomes {
				if err != nil {
					t.Fatal("concurrent revocation", err)
				}
			}

			if _, err = access.Authenticate(req); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("revoked key", err)
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action='token.revoke'") != 1 {
				t.Fatal("revocation audit")
			}
			list, err = admin.List(ctx, project("alpha"), key("owner"), 100)
			if err != nil || list[0].RevokedAt == nil {
				t.Fatal("revocation missing", list, err)
			}
			if _, err = admin.List(ctx, project("alpha"), key("owner"), 0); !errors.Is(err, platform.Validation) {
				t.Fatal(err)
			}
		})
	}
}
