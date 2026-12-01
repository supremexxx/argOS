package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretsFromFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"ARGOS_MFA_KEY_FILE": path, "OTHER": "plain"}
	lookup := func(name string) string { return env[name] }
	resolved, err := ResolveSecrets(lookup)
	if err != nil || resolved("ARGOS_MFA_KEY") != "value" || resolved("OTHER") != "plain" {
		t.Fatal(err)
	}
	env["ARGOS_MFA_KEY"] = "twice"
	if _, err = ResolveSecrets(lookup); err != Validation {
		t.Fatal("ambiguous secret", err)
	}
	delete(env, "ARGOS_MFA_KEY")
	for content, want := range map[string]Code{"\n": Validation, strings.Repeat("x", 4097): Validation} {
		if err = os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err = ResolveSecrets(lookup); err != want {
			t.Fatal("invalid file", err)
		}
	}
	env["ARGOS_MFA_KEY_FILE"] = path + ".missing"
	if _, err = ResolveSecrets(lookup); err != Unavailable {
		t.Fatal("missing file", err)
	}
}
