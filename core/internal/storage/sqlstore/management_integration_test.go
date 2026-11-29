//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

func TestManagementServerAccess(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			m.ok("INSERT INTO users(user_id,identity_key) VALUES($1,'user')", key("user"))
			m.ok("INSERT INTO memberships(org_id,user_id) VALUES($1,$2)", key("org"), key("user"))
			m.ok("INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,'reader')", key("org"), key("reader"))
			for _, permission := range []string{"events.read", "issues.read"} {
				m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,$5)", key("org"), project("alpha"), key("user"), key("reader"), permission)
			}
			secret := bytes.Repeat([]byte{42}, 32)
			digest := sha256.Sum256(secret)
			bearer := "argos_" + base64.RawURLEncoding.EncodeToString(secret)
			m.ok("INSERT INTO credentials(org_id,credential_id,project_id,user_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,$4,'token',$5,$6)", key("org"), key("credential"), project("alpha"), key("user"), digest[:], time.Now().Add(time.Hour).UnixMicro())
			for _, permission := range []string{"events.read", "issues.read"} {
				m.ok("INSERT INTO token_permissions(org_id,credential_id,permission) VALUES($1,$2,$3)", key("org"), key("credential"), permission)
			}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			store, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: store, Project: project("alpha"), Kind: "process_event", Owner: "test", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			for _, item := range []struct{ id, msg string }{{"secured-source", "request failed"}, {"secured-candidate", "request failed temporarily"}} {
				id := key(item.id)
				e := privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"Error","message":%q,"handled":false,"frames":[{"function":"load"}],"causes":[]}}`, id, item.msg)}
				if _, err = events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			handler, err := bootstrap.ManagementHandler(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(handler)
			defer server.Close()
			client := server.Client()
			path := fmt.Sprintf("/api/v1/projects/%s/events/%s/similar-issues", project("alpha"), key("secured-source"))
			get := func(token, path string) (int, string) {
				req, err := http.NewRequest("GET", server.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return resp.StatusCode, string(body)
			}
			if code, body := get(bearer, path); code != 200 || !bytes.Contains([]byte(body), []byte(`"issue_id"`)) {
				t.Fatal(code, body)
			}
			if code, _ := get("", path); code != 401 {
				t.Fatal("anonymous", code)
			}
			if code, _ := get("argos_bad", path); code != 401 {
				t.Fatal("invalid", code)
			}
			beta := fmt.Sprintf("/api/v1/projects/%s/events/%s/similar-issues", project("beta"), key("secured-source"))
			if code, _ := get(bearer, beta); code != 404 {
				t.Fatal("cross project", code)
			}
			m.ok("DELETE FROM token_permissions WHERE org_id=$1 AND credential_id=$2 AND permission='issues.read'", key("org"), key("credential"))
			if code, body := get(bearer, path); code != 200 || !bytes.Contains([]byte(body), []byte(`"suggestions":[]`)) {
				t.Fatal("token scope", code, body)
			}
			m.ok("DELETE FROM token_permissions WHERE org_id=$1 AND credential_id=$2 AND permission='events.read'", key("org"), key("credential"))
			if code, _ := get(bearer, path); code != 404 {
				t.Fatal("token source permission", code)
			}
			m.ok("INSERT INTO token_permissions(org_id,credential_id,permission) VALUES($1,$2,'events.read')", key("org"), key("credential"))
			m.ok("INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,'test','revoke','success','grant',1)", key("org"), key("revoke-audit"))
			m.ok("UPDATE grants SET revoked_audit_id=$1 WHERE project_id=$2 AND user_id=$3 AND permission='events.read'", key("revoke-audit"), project("alpha"), key("user"))
			if code, _ := get(bearer, path); code != 404 {
				t.Fatal("revoked grant", code)
			}
			m.ok("UPDATE credentials SET expires_at=$1 WHERE org_id=$2 AND credential_id=$3", time.Now().Add(-time.Second).UnixMicro(), key("org"), key("credential"))
			if code, _ := get(bearer, path); code != 401 {
				t.Fatal("expired token", code)
			}
			m.ok("UPDATE credentials SET expires_at=$1 WHERE org_id=$2 AND credential_id=$3", time.Now().Add(time.Hour).UnixMicro(), key("org"), key("credential"))
			collectorSecret := bytes.Repeat([]byte{43}, 32)
			collectorDigest := sha256.Sum256(collectorSecret)
			m.ok("INSERT INTO credentials(org_id,credential_id,project_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,'ingestion',$4,$5)", key("org"), key("collector"), project("alpha"), collectorDigest[:], time.Now().Add(time.Hour).UnixMicro())
			if code, _ := get("argos_"+base64.RawURLEncoding.EncodeToString(collectorSecret), path); code != 401 {
				t.Fatal("ingestion key", code)
			}
			m.ok("UPDATE credentials SET revoked_at=$1 WHERE org_id=$2 AND credential_id=$3", time.Now().UnixMicro(), key("org"), key("credential"))
			if code, _ := get(bearer, path); code != 401 {
				t.Fatal("revoked token", code)
			}
		})
	}
}
