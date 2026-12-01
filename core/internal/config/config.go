// Package config resolves server settings. A flag wins over the environment,
// which wins over the configuration file, which wins over the default.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Version of the configuration file format.
const Version = 1

// Option describes one setting. Its flag is Name; its environment variable is
// Env; its key in the file is Name with underscores.
type Option struct {
	Name, Env, Default, Usage string
}

// Options lists every non-secret setting. Secrets come only from the
// environment or from files, never from the configuration file.
var Options = []Option{
	{"engine", "ARGOS_ENGINE", "", "sqlite3 or postgres"},
	{"sqlite-path", "ARGOS_SQLITE_PATH", "", "SQLite database path"},
	{"tls-cert", "ARGOS_TLS_CERT", "", "TLS certificate path"},
	{"tls-key", "ARGOS_TLS_KEY", "", "TLS private key path"},
	{"management-listen", "ARGOS_MANAGEMENT_LISTEN", "127.0.0.1:8443", "management API address, empty to disable"},
	{"management-origin", "ARGOS_MANAGEMENT_ORIGIN", "", "exact HTTPS origin of the dashboard, for browser sign-in"},
	{"dashboard", "ARGOS_DASHBOARD", "", "directory of a built dashboard to serve"},
	{"requests-per-second", "ARGOS_REQUESTS_PER_SECOND", "20", "management requests per second for one address, 0 to disable"},
	{"signins-per-minute", "ARGOS_SIGNINS_PER_MINUTE", "10", "sign-in attempts per minute for one address, 0 to disable"},
	{"ingest-listen", "ARGOS_INGEST_LISTEN", "127.0.0.1:8444", "ingestion address, empty to disable"},
	{"ingest-origins", "ARGOS_INGEST_ORIGINS", "", "comma-separated web origins allowed to send telemetry"},
	{"ingest-rate", "ARGOS_INGEST_RATE", "50", "ingestion requests per second for one key, 0 to disable"},
	{"privacy-catalog", "ARGOS_PRIVACY_CATALOG", "", "JSON file of the values each project may keep"},
	{"sdk-config", "ARGOS_SDK_CONFIG", "", "JSON file of the remote configuration each project gives its SDKs"},
	{"trusted-proxies", "ARGOS_TRUSTED_PROXIES", "", "comma-separated networks whose X-Forwarded-For is believed"},
	{"workers", "ARGOS_WORKERS", "2", "concurrent event processors, 0 to disable"},
	{"retention-interval", "ARGOS_RETENTION_INTERVAL", "1h", "delay between retention passes, 0 to disable"},
	{"error-days", "ARGOS_ERROR_DAYS", "90", "days to keep error and crash events"},
	{"telemetry-days", "ARGOS_TELEMETRY_DAYS", "14", "days to keep log, network and trace events"},
	{"event-days", "ARGOS_EVENT_DAYS", "30", "days to keep other events"},
	{"metrics-listen", "ARGOS_METRICS_LISTEN", "", "loopback address serving internal metrics, empty to disable"},
}

// Settings are validated values.
type Settings struct {
	Engine, SQLitePath, TLSCert, TLSKey string
	ManagementListen, ManagementOrigin  string
	Dashboard                           string
	RequestsPerSecond, SigninsPerMinute int
	IngestListen, IngestOrigins         string
	IngestRate                          int
	PrivacyCatalog, SDKConfig           string
	TrustedProxies                      string
	Workers                             int
	RetentionInterval                   time.Duration
	ErrorDays, TelemetryDays, EventDays int
	MetricsListen                       string
	Check                               bool
}

func key(name string) string { return strings.ReplaceAll(name, "-", "_") }

// file reads {"version":1, "<key>": value} with strings or integers only.
func file(path string) (map[string]string, error) {
	handle, err := os.Open(path)
	if err != nil {
		return nil, errors.New("configuration file unreadable")
	}
	defer handle.Close()
	data, err := io.ReadAll(io.LimitReader(handle, 65537))
	if err != nil || len(data) > 65536 {
		return nil, errors.New("configuration file unreadable or larger than 64 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var values map[string]any
	if decoder.Decode(&values) != nil || values == nil {
		return nil, errors.New("configuration file must hold one JSON object")
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, errors.New("configuration file must hold one JSON object")
	}
	if values["version"] != json.Number(strconv.Itoa(Version)) {
		return nil, fmt.Errorf("configuration file needs \"version\": %d", Version)
	}
	delete(values, "version")
	known := map[string]string{}
	for _, option := range Options {
		known[key(option.Name)] = option.Name
	}
	out := map[string]string{}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		option, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("unknown configuration key %q", name)
		}
		switch value := values[name].(type) {
		case string:
			out[option] = value
		case json.Number:
			out[option] = value.String()
		default:
			return nil, fmt.Errorf("configuration key %q must be a string or an integer", name)
		}
	}
	return out, nil
}

// Load resolves and validates the settings of one start.
func Load(args []string, getenv func(string) string) (Settings, error) {
	var s Settings
	flags := flag.NewFlagSet("argos-server", flag.ContinueOnError)
	given := map[string]*string{}
	for _, option := range Options {
		given[option.Name] = flags.String(option.Name, "", option.Usage+" ("+option.Env+")")
	}
	path := flags.String("config", "", "JSON configuration file (ARGOS_CONFIG)")
	flags.BoolVar(&s.Check, "check", false, "validate the configuration and exit")
	if err := flags.Parse(args); err != nil {
		return s, err
	}
	if flags.NArg() != 0 {
		return s, errors.New("unexpected argument")
	}
	explicit := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if !explicit["config"] {
		*path = getenv("ARGOS_CONFIG")
	}
	values := map[string]string{}
	for _, option := range Options {
		values[option.Name] = option.Default
	}
	if *path != "" {
		read, err := file(*path)
		if err != nil {
			return s, err
		}
		for name, value := range read {
			values[name] = value
		}
	}
	for _, option := range Options {
		if value := getenv(option.Env); value != "" {
			values[option.Name] = value
		}
		// An explicit empty flag disables an optional listener.
		if explicit[option.Name] {
			values[option.Name] = *given[option.Name]
		}
	}
	var invalid []string
	number := func(name string, low, high int) int {
		n, err := strconv.Atoi(values[name])
		if err != nil || n < low || n > high {
			invalid = append(invalid, fmt.Sprintf("%s must be between %d and %d", name, low, high))
		}
		return n
	}
	s.Engine, s.SQLitePath, s.TLSCert, s.TLSKey = values["engine"], values["sqlite-path"], values["tls-cert"], values["tls-key"]
	s.ManagementListen, s.ManagementOrigin, s.Dashboard = values["management-listen"], values["management-origin"], values["dashboard"]
	s.IngestListen, s.IngestOrigins = values["ingest-listen"], values["ingest-origins"]
	s.PrivacyCatalog, s.TrustedProxies, s.MetricsListen = values["privacy-catalog"], values["trusted-proxies"], values["metrics-listen"]
	s.SDKConfig = values["sdk-config"]
	s.RequestsPerSecond = number("requests-per-second", 0, 100000)
	s.SigninsPerMinute = number("signins-per-minute", 0, 100000)
	s.IngestRate = number("ingest-rate", 0, 100000)
	s.Workers = number("workers", 0, 16)
	s.ErrorDays = number("error-days", 1, 3650)
	s.TelemetryDays = number("telemetry-days", 1, 3650)
	s.EventDays = number("event-days", 1, 3650)
	interval, err := time.ParseDuration(values["retention-interval"])
	if err != nil || (interval != 0 && interval < time.Minute) {
		invalid = append(invalid, "retention-interval must be 0 or at least 1m")
	}
	s.RetentionInterval = interval
	switch s.Engine {
	case "sqlite3":
		if s.SQLitePath == "" || s.SQLitePath == ":memory:" {
			invalid = append(invalid, "a persistent sqlite-path is required")
		}
	case "postgres":
		if s.SQLitePath != "" {
			invalid = append(invalid, "sqlite-path does not apply to postgres")
		}
	default:
		invalid = append(invalid, "engine must be sqlite3 or postgres")
	}
	if (s.ManagementListen != "" || s.IngestListen != "") && (s.TLSCert == "" || s.TLSKey == "") {
		invalid = append(invalid, "tls-cert and tls-key are required to listen")
	}
	if s.ManagementListen == "" && s.IngestListen == "" && s.Workers == 0 && s.RetentionInterval == 0 {
		invalid = append(invalid, "nothing to run")
	}
	if len(invalid) > 0 {
		return s, errors.New(strings.Join(invalid, "; "))
	}
	return s, nil
}
