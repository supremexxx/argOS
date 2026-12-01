package transport

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
)

const (
	ingestPath        = "/api/ingest/v1/envelopes"
	configPath        = "/api/ingest/v1/config"
	ingestConcurrency = 16
)

// Origins parses the exact web origins allowed to call ingestion from a browser.
// There is no wildcard, and plain HTTP is accepted for a loopback page only.
func Origins(list string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, item := range strings.Split(list, ",") {
		origin := strings.TrimSpace(item)
		if origin == "" {
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || origin != u.Scheme+"://"+u.Host || u.Host != strings.ToLower(u.Host) {
			return nil, platform.Validation
		}
		loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
		defaultPort := map[string]string{"https": "443", "http": "80"}[u.Scheme]
		if defaultPort == "" || u.Port() == defaultPort || strings.HasSuffix(u.Host, ":") || (u.Scheme == "http" && !loopback) || len(out) >= 100 {
			return nil, platform.Validation
		}
		out[origin] = true
	}
	return out, nil
}

// IngestHandler receives envelopes authenticated by a collection key. Nil
// limiters disable their limit.
type IngestHandler struct {
	Keys     func(context.Context, string) (identity.Collector, error)
	Service  ingestion.Service
	Format   ingestion.Structure
	Origins  map[string]bool
	PerKey   *Limiter
	Rejected *Limiter
	// Observe, when set, receives the status of each acknowledged event.
	Observe func(status string)
	// Remote is the body served to each project at the configuration route. A
	// project without one gets a 404.
	Remote map[platform.Project][]byte
	slots  chan struct{}
}

func NewIngestHandler(h IngestHandler) (*IngestHandler, error) {
	if h.Keys == nil || h.Format == nil || h.Service.Access == nil || h.Service.Policy == nil || h.Service.Work == nil {
		return nil, platform.Validation
	}
	h.slots = make(chan struct{}, ingestConcurrency)
	return &h, nil
}

func ingestError(w http.ResponseWriter, status int) {
	message := "request_failed"
	if status == http.StatusUnauthorized {
		message = "unauthorized"
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func slowDown(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
	ingestError(w, http.StatusTooManyRequests)
}

func single(r *http.Request, name string) string {
	if values := r.Header.Values(name); len(values) == 1 {
		return values[0]
	}
	return ""
}

// serveConfig answers a collection key with the configuration of its project.
// It is read with the same key, limits and refusals as an envelope is sent.
func (h *IngestHandler) serveConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		ingestError(w, http.StatusMethodNotAllowed)
		return
	}
	secret, bearer := strings.CutPrefix(single(r, "Authorization"), "Bearer ")
	if !bearer {
		ingestError(w, http.StatusUnauthorized)
		return
	}
	address := clientAddress(r)
	if h.Rejected != nil {
		if wait := h.Rejected.Blocked(address); wait > 0 {
			slowDown(w, wait)
			return
		}
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		w.Header().Set("Retry-After", "2")
		ingestError(w, http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	collector, err := h.Keys(ctx, secret)
	if errors.Is(err, platform.Unauthorized) {
		if h.Rejected != nil {
			h.Rejected.Allow(address)
		}
		ingestError(w, http.StatusUnauthorized)
		return
	}
	if err != nil {
		ingestError(w, http.StatusServiceUnavailable)
		return
	}
	if h.PerKey != nil {
		if ok, wait := h.PerKey.Allow(collector.KeyID); !ok {
			slowDown(w, wait)
			return
		}
	}
	body, found := h.Remote[collector.Project]
	if !found {
		ingestError(w, http.StatusNotFound)
		return
	}
	_, _ = w.Write(body)
}

func (h *IngestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.TLS == nil {
		ingestError(w, http.StatusForbidden)
		return
	}
	if r.URL.Path == configPath && r.URL.RawQuery == "" {
		h.serveConfig(w, r)
		return
	}
	if r.URL.Path != ingestPath || r.URL.RawQuery != "" {
		ingestError(w, http.StatusNotFound)
		return
	}
	if len(h.Origins) > 0 {
		// Cookies are never allowed: the collection key stays the only credential.
		w.Header().Set("Vary", "Origin")
		if origin := single(r, "Origin"); h.Origins[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Expose-Headers", "retry-after")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") == http.MethodPost {
				w.Header().Del("Cache-Control")
				w.Header().Del("Content-Type")
				w.Header().Del("X-Content-Type-Options")
				w.Header().Set("Access-Control-Allow-Methods", "POST")
				w.Header().Set("Access-Control-Allow-Headers", "authorization, content-type, content-encoding")
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		ingestError(w, http.StatusMethodNotAllowed)
		return
	}
	secret, bearer := strings.CutPrefix(single(r, "Authorization"), "Bearer ")
	if !bearer {
		ingestError(w, http.StatusUnauthorized)
		return
	}
	address := clientAddress(r)
	// An address that keeps presenting bad keys is refused before any lookup.
	if h.Rejected != nil {
		if wait := h.Rejected.Blocked(address); wait > 0 {
			slowDown(w, wait)
			return
		}
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		w.Header().Set("Retry-After", "2")
		ingestError(w, http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	collector, err := h.Keys(ctx, secret)
	if errors.Is(err, platform.Unauthorized) {
		if h.Rejected != nil {
			h.Rejected.Allow(address)
		}
		ingestError(w, http.StatusUnauthorized)
		return
	}
	if err != nil {
		ingestError(w, http.StatusServiceUnavailable)
		return
	}
	if h.PerKey != nil {
		if ok, wait := h.PerKey.Allow(collector.KeyID); !ok {
			slowDown(w, wait)
			return
		}
	}
	encodings := r.Header.Values("Content-Encoding")
	if single(r, "Content-Type") != "application/json" || len(encodings) > 1 {
		ingestError(w, http.StatusUnsupportedMediaType)
		return
	}
	encoding := "identity"
	if len(encodings) == 1 {
		encoding = encodings[0]
	}
	envelope, err := ingestion.Decode(r.Body, encoding, h.Format)
	var refusal ingestion.Refusal
	if errors.As(err, &refusal) {
		switch refusal {
		case ingestion.RefusedEncoding:
			ingestError(w, http.StatusUnsupportedMediaType)
		case ingestion.RefusedTooLarge:
			ingestError(w, http.StatusRequestEntityTooLarge)
		default:
			ingestError(w, http.StatusBadRequest)
		}
		return
	}
	if err != nil {
		ingestError(w, http.StatusServiceUnavailable)
		return
	}
	ack, err := h.Service.Receive(ctx, collector, envelope)
	if err != nil {
		ingestError(w, http.StatusServiceUnavailable)
		return
	}
	if h.Observe != nil {
		for _, row := range ack.Results {
			h.Observe(row.Status)
		}
	}
	_ = json.NewEncoder(w).Encode(ack)
}
