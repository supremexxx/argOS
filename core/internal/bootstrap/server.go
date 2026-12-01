package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/supremexxx/argOS/core/internal/config"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/sdkconfig"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
	"github.com/supremexxx/argOS/core/internal/telemetry"
	"github.com/supremexxx/argOS/core/internal/transport"
)

const (
	ingestionConnections  = 128
	managementConnections = 256
)

// TLSServer bounds both directions of every exchange and speaks HTTP/1.1 only:
// an HTTP/2 client can hold many streams and a connection slot open by refusing
// to receive its answers.
func TLSServer(handler http.Handler, read, idle time.Duration) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Server{Handler: handler, Protocols: protocols, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: read, WriteTimeout: 2 * read, IdleTimeout: idle, MaxHeaderBytes: 16384, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
}

// Prepared holds everything a server start needs besides its database, so that
// a configuration can be checked without opening it.
type Prepared struct {
	Settings          config.Settings
	mfaKey, cursorKey []byte
	previousKeys      [][]byte
	catalogs          map[platform.Project]privacy.Catalog
	remote            map[platform.Project][]byte
	proxies           transport.Proxies
}

// Prepare loads and validates the files and secrets named by the settings.
// Errors name the setting, never its secret value.
func Prepare(settings config.Settings, getenv func(string) string) (Prepared, error) {
	p := Prepared{Settings: settings}
	var err error
	key := func(name string) ([]byte, error) {
		encoded := getenv(name)
		if encoded == "" {
			return nil, nil
		}
		decoded, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(decoded) != 32 {
			return nil, errors.New("invalid " + name)
		}
		return decoded, nil
	}
	if p.mfaKey, err = key("ARGOS_MFA_KEY"); err != nil {
		return p, err
	}
	if p.cursorKey, err = key("ARGOS_CURSOR_KEY"); err != nil {
		return p, err
	}
	previous, err := key("ARGOS_CURSOR_KEY_PREVIOUS")
	if err != nil {
		return p, err
	}
	if previous != nil {
		if p.cursorKey == nil {
			return p, errors.New("ARGOS_CURSOR_KEY_PREVIOUS needs ARGOS_CURSOR_KEY")
		}
		p.previousKeys = [][]byte{previous}
	}
	if settings.Engine == "postgres" && getenv("ARGOS_DATABASE_URL") == "" {
		return p, errors.New("ARGOS_DATABASE_URL is required for PostgreSQL")
	}
	if settings.ManagementListen != "" || settings.IngestListen != "" {
		if _, err = tls.LoadX509KeyPair(settings.TLSCert, settings.TLSKey); err != nil {
			return p, errors.New("invalid TLS certificate or key")
		}
	}
	if settings.ManagementOrigin != "" && !validOriginSetting(settings.ManagementOrigin) {
		return p, errors.New("management-origin must be an exact https origin")
	}
	if settings.Dashboard != "" {
		if _, err = os.Stat(filepath.Join(settings.Dashboard, "index.html")); err != nil {
			return p, errors.New("dashboard directory must hold a built index.html")
		}
	}
	if settings.PrivacyCatalog != "" {
		data, err := os.ReadFile(settings.PrivacyCatalog)
		if err != nil {
			return p, errors.New("privacy catalog unreadable")
		}
		if p.catalogs, err = privacy.Catalogs(data); err != nil {
			return p, errors.New("invalid privacy catalog: expected known field paths, per lowercase project UUID, with at most 100 values of 128 bytes")
		}
	}
	if settings.SDKConfig != "" {
		data, err := os.ReadFile(settings.SDKConfig)
		if err != nil {
			return p, errors.New("sdk config unreadable")
		}
		if p.remote, err = sdkconfig.Parse(data); err != nil {
			return p, errors.New("invalid sdk config: expected a document per lowercase project UUID, with a version and only modules switched off, a trace sample rate from 0 to 1 and from 1 to 6,000 network events a minute")
		}
	}
	if _, err = transport.Origins(settings.IngestOrigins); err != nil {
		return p, errors.New("ingest-origins must list exact https origins, or loopback http ones")
	}
	if p.proxies, err = transport.ParseProxies(settings.TrustedProxies); err != nil {
		return p, errors.New("trusted-proxies must list addresses or networks smaller than everything")
	}
	if settings.MetricsListen != "" && !loopback(settings.MetricsListen) {
		return p, errors.New("metrics-listen must be a loopback address")
	}
	return p, nil
}

func loopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// limited accepts a bounded number of simultaneous connections.
type limited struct {
	net.Listener
	slots chan struct{}
	done  chan struct{}
	once  sync.Once
}

type limitedConn struct {
	net.Conn
	release func()
}

func limit(listener net.Listener, count int) net.Listener {
	return &limited{Listener: listener, slots: make(chan struct{}, count), done: make(chan struct{})}
}

func (l *limited) Accept() (net.Conn, error) {
	select {
	case l.slots <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	return &limitedConn{Conn: conn, release: sync.OnceFunc(func() { <-l.slots })}, nil
}
func (l *limited) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}
func (c *limitedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

// Addresses are the listening addresses of a started server.
type Addresses struct {
	Management string `json:"management,omitempty"`
	Ingestion  string `json:"ingestion,omitempty"`
	Metrics    string `json:"metrics,omitempty"`
}

type listening struct {
	server   *http.Server
	listener net.Listener
	secure   bool
}

// Serve runs the configured listeners, event processors and retention until the
// context ends or a listener fails. The schema must already be installed. ready
// is called once every listener is open. Diagnostics are fixed categories.
func Serve(ctx context.Context, db *sql.DB, p Prepared, diagnostics io.Writer, ready func(Addresses)) error {
	s := p.Settings
	metrics := telemetry.New()
	var addresses Addresses
	var servers []listening
	closeAll := func() {
		for _, l := range servers {
			l.listener.Close()
		}
	}
	listen := func(address string, server *http.Server, secure bool, connections int) (string, error) {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			closeAll()
			return "", errors.New("listener unavailable")
		}
		bound := listener.Addr().String()
		if connections > 0 {
			listener = limit(listener, connections)
		}
		servers = append(servers, listening{server, listener, secure})
		return bound, nil
	}
	observed := func(surface string, next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(recorder, r)
			metrics.Add("argos_http_requests_total", 1, "surface", surface, "status", fmt.Sprintf("%dxx", recorder.status/100))
		})
	}

	var err error
	if s.ManagementListen != "" {
		handler, err := ManagementHandlerWithCursorKey(db, s.Engine, p.mfaKey, s.ManagementOrigin, p.cursorKey, p.previousKeys...)
		if err != nil {
			return err
		}
		if s.Dashboard != "" {
			if handler, err = transport.NewDashboard(os.DirFS(s.Dashboard), handler); err != nil {
				return errors.New("dashboard directory must hold a built index.html")
			}
		}
		var requests, signins *transport.Limiter
		var shared []transport.Allower
		if s.RequestsPerSecond > 0 {
			requests = transport.NewLimiter(float64(s.RequestsPerSecond), 5*s.RequestsPerSecond)
		}
		if s.SigninsPerMinute > 0 {
			signins = transport.NewLimiter(float64(s.SigninsPerMinute)/60, s.SigninsPerMinute)
			limiter, err := sqlstore.NewSharedLimiter(db, s.SigninsPerMinute)
			if err != nil {
				return err
			}
			shared = []transport.Allower{limiter}
		}
		handler = p.proxies.Resolve(observed("management", transport.RateLimit(handler, requests, signins, shared...)))
		if addresses.Management, err = listen(s.ManagementListen, TLSServer(handler, 30*time.Second, time.Minute), true, managementConnections); err != nil {
			return err
		}
	}
	if s.IngestListen != "" {
		handler, err := IngestionHandler(db, IngestionOptions{Catalogs: p.catalogs, Remote: p.remote, Origins: s.IngestOrigins, KeyRate: s.IngestRate, Observe: func(status string) {
			metrics.Add("argos_ingested_events_total", 1, "status", status)
		}})
		if err != nil {
			closeAll()
			return err
		}
		handler = p.proxies.Resolve(observed("ingestion", handler))
		if addresses.Ingestion, err = listen(s.IngestListen, TLSServer(handler, 15*time.Second, 5*time.Second), true, ingestionConnections); err != nil {
			return err
		}
	}
	if s.MetricsListen != "" {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/metrics" || r.Method != http.MethodGet {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			depth, err := sqlstore.QueueDepth(r.Context(), db)
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			for state, count := range depth {
				metrics.Set("argos_jobs", float64(count), "state", state)
			}
			w.Header().Set("Content-Type", "text/plain; version=0.0.4")
			_ = metrics.Write(w)
		})
		server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
		if addresses.Metrics, err = listen(s.MetricsListen, server, false, 16); err != nil {
			return err
		}
	}
	var random [8]byte
	if _, err = rand.Read(random[:]); err != nil {
		closeAll()
		return platform.Unavailable
	}
	var diagnosticsLock sync.Mutex
	report := func(what string, err error) {
		metrics.Add("argos_background_failures_total", 1, "task", what)
		diagnosticsLock.Lock()
		defer diagnosticsLock.Unlock()
		fmt.Fprintf(diagnostics, "%s_failure %s\n", what, platform.Public(err))
	}
	running, cancel := context.WithCancel(ctx)
	defer cancel()
	var group sync.WaitGroup
	failed := make(chan error, len(servers))
	for _, l := range servers {
		group.Add(1)
		go func() {
			defer group.Done()
			var err error
			if l.secure {
				err = l.server.ServeTLS(l.listener, s.TLSCert, s.TLSKey)
			} else {
				err = l.server.Serve(l.listener)
			}
			if !errors.Is(err, http.ErrServerClosed) {
				failed <- errors.New("server failed")
			}
		}()
	}
	for i := range s.Workers {
		owner := fmt.Sprintf("server:%s:%d", hex.EncodeToString(random[:]), i)
		group.Add(1)
		go func() {
			defer group.Done()
			process(running, db, s.Engine, owner, metrics, report)
		}()
	}
	if s.RetentionInterval > 0 {
		group.Add(1)
		go func() {
			defer group.Done()
			retain(running, db, s, "server:"+hex.EncodeToString(random[:]), metrics, report)
		}()
	}
	if ready != nil {
		ready(addresses)
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-failed:
	}
	cancel()
	shutdown, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	for _, l := range servers {
		if err := l.server.Shutdown(shutdown); err != nil {
			l.server.Close()
			if result == nil {
				result = errors.New("shutdown failed")
			}
		}
	}
	group.Wait()
	return result
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap keeps the response controls of the underlying writer available.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func pause(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// process takes one job at a time from each project in turn.
func process(ctx context.Context, db *sql.DB, engine, owner string, metrics *telemetry.Registry, report func(string, error)) {
	store, err := sqlstore.NewEventJobStore(db, engine, processing.Types()...)
	if err != nil {
		report("worker", err)
		return
	}
	for ctx.Err() == nil {
		projects, err := sqlstore.AllProjects(ctx, db)
		if err != nil && ctx.Err() == nil {
			report("worker", err)
		}
		worked := false
		for _, project := range projects {
			w := worker.Worker{Store: store, Project: project, Kind: "process_event", Owner: owner, LeaseDuration: time.Minute, RenewInterval: 15 * time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 100, Random: jobs.RandomJitter, Handle: processing.Event}
			took, err := w.RunOnce(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				report("worker", err)
				continue
			}
			if took {
				worked = true
				metrics.Add("argos_job_attempts_total", 1)
			}
		}
		if !worked {
			pause(ctx, time.Second)
		}
	}
}

// retain drains the expired data of every project, then waits.
func retain(ctx context.Context, db *sql.DB, s config.Settings, actor string, metrics *telemetry.Registry, report func(string, error)) {
	retention, err := sqlstore.NewRetention(db, platform.SystemClock{})
	if err != nil {
		report("retention", err)
		return
	}
	day := 24 * time.Hour
	policy := sqlstore.RetentionPolicy{Errors: time.Duration(s.ErrorDays) * day, Telemetry: time.Duration(s.TelemetryDays) * day, Events: time.Duration(s.EventDays) * day}
	for ctx.Err() == nil {
		projects, err := sqlstore.AllProjects(ctx, db)
		if err != nil && ctx.Err() == nil {
			report("retention", err)
		}
		for _, project := range projects {
			for ctx.Err() == nil {
				purged, err := retention.Purge(ctx, project, actor, policy, 500)
				if err != nil {
					if ctx.Err() == nil {
						report("retention", err)
					}
					break
				}
				if purged == (sqlstore.Purged{}) {
					break
				}
				for kind, count := range map[string]int64{"events": purged.Events, "jobs": purged.Jobs, "receipts": purged.Receipts, "metric_samples": purged.Samples, "metric_windows": purged.Windows} {
					metrics.Add("argos_purged_rows_total", float64(count), "kind", kind)
				}
			}
		}
		pause(ctx, s.RetentionInterval)
	}
}
