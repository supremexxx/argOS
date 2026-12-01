package transport

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const trackedClients = 10000

// Limiter is a token bucket per key, held in memory by one process.
type Limiter struct {
	rate    float64
	burst   float64
	now     func() time.Time
	mu      sync.Mutex
	buckets map[string]bucket
}
type bucket struct {
	tokens float64
	seen   time.Time
}

// NewLimiter allows perSecond requests per key, with bursts up to burst.
func NewLimiter(perSecond float64, burst int) *Limiter {
	return &Limiter{rate: perSecond, burst: float64(burst), now: time.Now, buckets: map[string]bucket{}}
}

// Allow takes one token. A refusal says how long until the next one.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	current, known := l.buckets[key]
	if !known {
		l.makeRoom(now)
		current = bucket{tokens: l.burst, seen: now}
	}
	current.tokens = math.Min(l.burst, current.tokens+now.Sub(current.seen).Seconds()*l.rate)
	current.seen = now
	if current.tokens < 1 {
		l.buckets[key] = current
		return false, time.Duration((1 - current.tokens) / l.rate * float64(time.Second))
	}
	current.tokens--
	l.buckets[key] = current
	return true, 0
}

// makeRoom bounds memory. Refilled buckets carry no information; when none is
// left, arbitrary ones are dropped.
func (l *Limiter) makeRoom(now time.Time) {
	if len(l.buckets) < trackedClients {
		return
	}
	for key, b := range l.buckets {
		if b.tokens+now.Sub(b.seen).Seconds()*l.rate >= l.burst {
			delete(l.buckets, key)
		}
	}
	for key := range l.buckets {
		if len(l.buckets) < trackedClients*9/10 {
			break
		}
		delete(l.buckets, key)
	}
}

// clientAddress ignores forwarding headers, which any client can set. IPv6
// clients are grouped by /64.
func clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String()
	}
	return host
}

// RateLimit protects API routes per client address, with a second, stricter
// limit on credential checks. A nil limiter disables its limit.
func RateLimit(next http.Handler, requests, credentials *Limiter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		limiters := []*Limiter{requests}
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/api/v1/session/login", "/api/v1/session/mfa", "/api/v1/mfa/verify", "/api/v1/bootstrap",
			"/api/v1/session/passkey", "/api/v1/passkeys/options":
			limiters = append(limiters, credentials)
		}
		address := clientAddress(r)
		for _, limiter := range limiters {
			if limiter == nil {
				continue
			}
			if ok, wait := limiter.Allow(address); !ok {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				writeError(w, http.StatusTooManyRequests)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
