package transport

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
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

// Blocked reports how long a key must wait, without taking a token.
func (l *Limiter) Blocked(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	current, known := l.buckets[key]
	if !known {
		return 0
	}
	tokens := math.Min(l.burst, current.tokens+l.now().Sub(current.seen).Seconds()*l.rate)
	if tokens >= 1 {
		return 0
	}
	return time.Duration((1 - tokens) / l.rate * float64(time.Second))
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

// Proxies are the networks whose X-Forwarded-For entries are believed.
type Proxies []*net.IPNet

// ParseProxies reads comma-separated addresses or networks.
func ParseProxies(list string) (Proxies, error) {
	var out Proxies
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if ip := net.ParseIP(item); ip != nil {
			bits := 128
			if ip.To4() != nil {
				ip, bits = ip.To4(), 32
			}
			out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, network, err := net.ParseCIDR(item)
		// Believing every client would let any of them choose its own address.
		if ones, _ := networkSize(network, err); err != nil || ones == 0 {
			return nil, platform.Validation
		}
		out = append(out, network)
	}
	if len(out) > 100 {
		return nil, platform.Validation
	}
	return out, nil
}

func networkSize(network *net.IPNet, err error) (int, int) {
	if err != nil {
		return 0, 0
	}
	return network.Mask.Size()
}

func (p Proxies) contains(ip net.IP) bool {
	for _, network := range p {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// Resolve rewrites the remote address of a request relayed by a trusted proxy
// to the last forwarded address that is not itself a trusted proxy. Without
// trusted proxies, forwarding headers are ignored: any client can set them.
func (p Proxies) Resolve(next http.Handler) http.Handler {
	if len(p) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, err := net.SplitHostPort(r.RemoteAddr)
		if peer := net.ParseIP(host); err == nil && peer != nil && p.contains(peer) {
			forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			for i := len(forwarded) - 1; i >= 0; i-- {
				ip := net.ParseIP(strings.TrimSpace(forwarded[i]))
				if ip == nil {
					break
				}
				if !p.contains(ip) {
					clone := r.Clone(r.Context())
					clone.RemoteAddr = net.JoinHostPort(ip.String(), port)
					r = clone
					break
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// IdentifyClient records the resolved client address for the handlers below.
func IdentifyClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(identity.WithClient(r.Context(), clientAddress(r))))
	})
}

// clientAddress groups IPv6 clients by /64.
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

// Allower takes one attempt for a key, or says how long to wait.
type Allower interface {
	Allow(string) (bool, time.Duration)
}

// RateLimit protects API routes per client address, with a second, stricter
// limit on credential checks, which shared limiters may extend across replicas.
// A nil limiter disables its limit.
func RateLimit(next http.Handler, requests, credentials *Limiter, shared ...Allower) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		var limiters []Allower
		if requests != nil {
			limiters = append(limiters, requests)
		}
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/api/v1/session/login", "/api/v1/session/mfa", "/api/v1/mfa/verify", "/api/v1/bootstrap",
			"/api/v1/session/passkey/options", "/api/v1/session/passkey", "/api/v1/passkeys/options":
			// The in-memory limit comes first and protects the database.
			if credentials != nil {
				limiters = append(limiters, credentials)
			}
			limiters = append(limiters, shared...)
		}
		address := clientAddress(r)
		for _, limiter := range limiters {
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
