package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPriorityAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argos.json")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"version":1,"engine":"sqlite3","sqlite_path":"/data/file.db","tls_cert":"c","tls_key":"k","workers":4,"error_days":10,"ingest_rate":7}`)
	env := map[string]string{"ARGOS_CONFIG": path, "ARGOS_SQLITE_PATH": "/data/env.db", "ARGOS_WORKERS": "5"}
	getenv := func(name string) string { return env[name] }
	s, err := Load([]string{"-workers", "6", "-ingest-listen", ""}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if s.Workers != 6 || s.SQLitePath != "/data/env.db" || s.ErrorDays != 10 || s.IngestRate != 7 || s.EventDays != 30 || s.IngestListen != "" || s.ManagementListen != "127.0.0.1:8443" {
		t.Fatalf("priority: %+v", s)
	}
	for content, want := range map[string]string{
		`{"engine":"sqlite3"}`:                  "version",
		`{"version":2}`:                         "version",
		`{"version":1,"database_url":"secret"}`: "unknown configuration key",
		`{"version":1,"workers":true}`:          "string or an integer",
		`{"version":1} {}`:                      "one JSON object",
		`[]`:                                    "one JSON object",
	} {
		write(content)
		if _, err = Load(nil, getenv); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(content, err)
		}
	}
	for _, args := range [][]string{{"-workers", "17"}, {"-engine", "mysql"}, {"-retention-interval", "1s"}, {"-event-days", "0"}, {"extra"}} {
		if _, err = Load(append([]string{"-engine", "sqlite3", "-sqlite-path", "/x", "-tls-cert", "c", "-tls-key", "k"}, args...), func(string) string { return "" }); err == nil {
			t.Error(args)
		}
	}
	if _, err = Load([]string{"-engine", "sqlite3", "-sqlite-path", "/x"}, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "tls-cert") {
		t.Error("listener without TLS", err)
	}
}
