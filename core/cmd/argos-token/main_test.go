package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/migrations"
)

func TestLocalTokenCommands(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	org := "00000000-0000-4000-8000-000000000001"
	project := "00000000-0000-4000-8000-000000000002"
	user := "00000000-0000-4000-8000-000000000003"
	role := "00000000-0000-4000-8000-000000000004"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO organizations VALUES($1,'org')", []any{org}}, {"INSERT INTO projects VALUES($1,$2,'project')", []any{project, org}}, {"INSERT INTO users VALUES($1,'user')", []any{user}}, {"INSERT INTO memberships VALUES($1,$2)", []any{org, user}}, {"INSERT INTO roles VALUES($1,$2,'reader')", []any{org, role}}, {"INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", []any{org, project, user, role}},
	} {
		if _, err = db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"create", "-engine", "sqlite3", "-sqlite-path", path, "-project", project, "-user", user, "-expires", time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "-permissions", "events.read"}
	var out bytes.Buffer
	if err = run(ctx, args, func(string) string { return "" }, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err = json.Unmarshal(out.Bytes(), &created); err != nil || created.ID == "" || created.Secret == "" {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err = run(ctx, []string{"list", "-engine", "sqlite3", "-sqlite-path", path, "-project", project, "-user", user}, func(string) string { return "" }, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte(created.Secret)) {
		t.Fatal("list exposed token")
	}
	out.Reset()
	if err = run(ctx, []string{"revoke", "-engine", "sqlite3", "-sqlite-path", path, "-project", project, "-token-id", created.ID}, func(string) string { return "" }, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	environmentID := "00000000-0000-4000-8000-000000000005"
	if _, err = db.Exec("INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,'prod')", project, environmentID); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = run(ctx, []string{"collection-create", "-engine", "sqlite3", "-sqlite-path", path, "-project", project, "-environment", environmentID, "-expires", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, func(string) string { return "" }, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	var collection struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err = json.Unmarshal(out.Bytes(), &collection); err != nil || collection.ID == "" || !strings.HasPrefix(collection.Secret, "argos_ingest_") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err = run(ctx, []string{"collection-list", "-engine", "sqlite3", "-sqlite-path", path, "-project", project}, func(string) string { return "" }, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte(collection.ID)) || bytes.Contains(out.Bytes(), []byte(collection.Secret)) {
		t.Fatal("unsafe collection list", out.String())
	}
	out.Reset()
	if err = run(ctx, []string{"collection-revoke", "-engine", "sqlite3", "-sqlite-path", path, "-project", project, "-token-id", collection.ID}, func(string) string { return "" }, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	key := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	env := func(name string) string {
		if name == "ARGOS_MFA_KEY" {
			return key
		}
		return ""
	}
	out.Reset()
	enroll := []string{"mfa-enroll", "-engine", "sqlite3", "-sqlite-path", path, "-organization", org, "-user", user}
	if err = run(ctx, enroll, env, &out, nil, 42); err != nil {
		t.Fatal(err)
	}
	var factor struct {
		Secret string `json:"totp_secret"`
	}
	if err = json.Unmarshal(out.Bytes(), &factor); err != nil || factor.Secret == "" {
		t.Fatal("enrollment output", err)
	}
	out.Reset()
	if err = run(ctx, enroll, env, &out, nil, 42); err == nil {
		t.Fatal("duplicate MFA enrollment")
	}
	out.Reset()
	passwordArgs := []string{"password-set", "-engine", "sqlite3", "-sqlite-path", path, "-user", user}
	if err = run(ctx, passwordArgs, env, &out, strings.NewReader("a suitably unique passphrase 42\n"), 42); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte("suitably")) {
		t.Fatal("password exposed")
	}
	var count int
	if err = db.QueryRow("SELECT COUNT(*) FROM audit_logs WHERE actor='local-uid:42' AND action IN ('token.create','token.revoke')").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
