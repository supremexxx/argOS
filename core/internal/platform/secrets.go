package platform

import (
	"io"
	"os"
	"strings"
)

// SecretNames are the settings that may come from a file instead of the
// environment, by setting the same name suffixed with _FILE.
var SecretNames = []string{"ARGOS_DATABASE_URL", "ARGOS_MFA_KEY", "ARGOS_MFA_KEY_NEW", "ARGOS_CURSOR_KEY", "ARGOS_CURSOR_KEY_PREVIOUS"}

// ResolveSecrets returns a lookup that reads the file variants. It fails when a
// setting is given twice or its file cannot be read.
func ResolveSecrets(getenv func(string) string) (func(string) string, error) {
	loaded := map[string]string{}
	for _, name := range SecretNames {
		path := getenv(name + "_FILE")
		if path == "" {
			continue
		}
		if getenv(name) != "" {
			return nil, Validation
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, Unavailable
		}
		data, err := io.ReadAll(io.LimitReader(file, 4097))
		file.Close()
		if err != nil {
			return nil, Unavailable
		}
		value := strings.TrimRight(string(data), "\r\n")
		if value == "" || len(data) > 4096 {
			return nil, Validation
		}
		loaded[name] = value
	}
	return func(name string) string {
		if value, ok := loaded[name]; ok {
			return value
		}
		return getenv(name)
	}, nil
}
