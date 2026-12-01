package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/migrations"
)

func TestInitCommand(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fresh.db")
	key := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	env := func(name string) string {
		if name == "ARGOS_MFA_KEY" {
			return key
		}
		return ""
	}
	database := []string{"-engine", "sqlite3", "-sqlite-path", path}
	command := func(out *bytes.Buffer, input, operation string, flags ...string) error {
		args := append(append([]string{operation}, database...), flags...)
		return run(ctx, args, env, out, strings.NewReader(input), 42)
	}
	spec := []string{"-organization-name", "Example", "-project-slug", "mobile", "-environment-name", "production", "-login", "owner@example.test"}
	var out bytes.Buffer
	if err := command(&out, "", "init", "-organization-name", "Example"); err == nil {
		t.Fatal("incomplete initialization accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected input created a database", err)
	}
	if err := command(&out, "", "init", spec...); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("database permissions", err)
	}
	var instance struct {
		Organization string   `json:"organization_id"`
		Project      string   `json:"project_id"`
		Environment  string   `json:"environment_id"`
		User         string   `json:"user_id"`
		Permissions  []string `json:"permissions"`
	}
	if err = json.Unmarshal(out.Bytes(), &instance); err != nil || !uuid.MatchString(instance.Organization) || !uuid.MatchString(instance.Project) || !uuid.MatchString(instance.Environment) || !uuid.MatchString(instance.User) {
		t.Fatal(out.String(), err)
	}
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, step := range []struct {
		input, operation string
		flags            []string
	}{
		{"a suitably unique passphrase 42\n", "password-set", []string{"-user", instance.User}},
		{"", "mfa-enroll", []string{"-organization", instance.Organization, "-user", instance.User}},
		{"", "collection-create", []string{"-project", instance.Project, "-environment", instance.Environment, "-expires", expires}},
		{"", "create", []string{"-project", instance.Project, "-user", instance.User, "-expires", expires, "-permissions", strings.Join(instance.Permissions, ",")}},
	} {
		if err = command(&out, step.input, step.operation, step.flags...); err != nil {
			t.Fatal(step.operation, err)
		}
	}
	if err = command(&out, "", "init", spec...); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatal("second initialization", err)
	}
	web := []string{"-organization", instance.Organization, "-user", instance.User, "-project-slug", "web", "-environment-name", "production"}
	out.Reset()
	if err = command(&out, "", "project-create", web...); err != nil {
		t.Fatal(err)
	}
	var created struct {
		Project string `json:"project_id"`
	}
	if err = json.Unmarshal(out.Bytes(), &created); err != nil || !uuid.MatchString(created.Project) {
		t.Fatal(out.String(), err)
	}
	if err = command(&out, "", "project-create", web...); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatal("duplicate project", err)
	}
	out.Reset()
	if err = command(&out, "", "environment-create", "-project", created.Project, "-environment-name", "staging"); err != nil {
		t.Fatal(err)
	}
	var staging struct {
		ID string `json:"environment_id"`
	}
	if err = json.Unmarshal(out.Bytes(), &staging); err != nil || !uuid.MatchString(staging.ID) {
		t.Fatal(out.String(), err)
	}
	if err = command(&out, "", "collection-create", "-project", created.Project, "-environment", staging.ID, "-expires", expires); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = command(&out, "", "project-list", "-organization", instance.Organization); err != nil || !strings.Contains(out.String(), instance.Project) || !strings.Contains(out.String(), created.Project) {
		t.Fatal("project list", out.String(), err)
	}
	out.Reset()
	if err = command(&out, "", "environment-list", "-project", created.Project); err != nil || !strings.Contains(out.String(), staging.ID) {
		t.Fatal("environment list", out.String(), err)
	}
	out.Reset()
	if err = command(&out, "", "member-assign", "-project", instance.Project, "-login", "dev@example.test", "-role", "developer"); err != nil || !strings.Contains(out.String(), "issues.triage") {
		t.Fatal("member assignment", out.String(), err)
	}
	out.Reset()
	if err = command(&out, "", "member-list", "-project", instance.Project); err != nil || !strings.Contains(out.String(), "dev@example.test") {
		t.Fatal("member list", out.String(), err)
	}
	if err = command(&out, "", "member-remove", "-project", instance.Project, "-login", "dev@example.test"); err != nil {
		t.Fatal(err)
	}
	if err = command(&out, "", "member-remove", "-project", instance.Project, "-login", "owner@example.test"); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatal("last owner", err)
	}
	if err = command(&out, "", "member-assign", "-project", instance.Project, "-login", "dev@example.test", "-role", "root"); err == nil {
		t.Fatal("unknown role accepted")
	}
	out.Reset()
	if err = command(&out, "", "organization-create", "-organization-name", "Second", "-project-slug", "web", "-environment-name", "production", "-login", "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		operation string
		flags     []string
		contains  string
	}{
		{"audit-list", []string{"-organization", instance.Organization}, "instance.init"},
		{"project-export", []string{"-project", instance.Project}, ""},
		{"project-purge", []string{"-project", instance.Project, "-confirm", "mobile"}, "purged"},
	} {
		out.Reset()
		if err = command(&out, "", check.operation, check.flags...); err != nil || !strings.Contains(out.String(), check.contains) {
			t.Fatal(check.operation, out.String(), err)
		}
	}
	out.Reset()
	if err = command(&out, "", "collection-create", "-project", instance.Project, "-environment", instance.Environment, "-expires", expires); err != nil {
		t.Fatal(err)
	}
	var made struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal(out.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = command(&out, "", "collection-rotate", "-project", instance.Project, "-token-id", made.ID, "-expires", expires, "-overlap", "1h"); err != nil || !strings.Contains(out.String(), "argos_ingest_") {
		t.Fatal("rotation", out.String(), err)
	}
	for _, incomplete := range []string{"project-create", "project-list", "environment-create", "environment-list", "member-assign", "member-remove", "member-list"} {
		if err = command(&out, "", incomplete); err == nil {
			t.Fatal("missing flags accepted", incomplete)
		}
	}
}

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
