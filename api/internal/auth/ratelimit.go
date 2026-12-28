package auth

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// TokenBucket is a minimal per-key rate limiter: each key has a bucket
// that refills at `rate` tokens per second up to `burst`. Every call to
// Allow drains one token; denied calls return false without touching
// the bucket.
//
// The in-memory map holds at most maxBuckets keys. A new key arriving at the
// cap evicts the least recently used bucket, so a flood of distinct keys (a
// botnet, or many usernames) costs bounded memory. An evicted key starts with a
// full bucket when it returns, so the cap is set far above what a real install
// uses: eviction only happens under a flood, and then hits the keys that have
// been quiet the longest.
//
// Sized for the login path, where legitimate traffic is tiny but
// attackers will fire as fast as the argon2 cost allows. Keeping this
// in-process handles SQLite. PostgreSQL requests use the same budget names,
// rates and bursts through the shared store.
type TokenBucket struct {
	name  string
	rate  float64 // tokens per second
	burst float64

	mu         sync.Mutex
	buckets    map[string]*bucket
	maxBuckets int
	// newest and oldest are the ends of the recency list over buckets: Allow
	// moves a key it touches to newest, and eviction takes oldest.
	newest, oldest *bucket
	lastGC         time.Time

	population prometheus.Gauge
	evictions  prometheus.Counter
}

type bucket struct {
	tokens     float64
	lastUpdate time.Time

	key          string
	newer, older *bucket
}

// defaultMaxBuckets is the per-budget cap on in-memory buckets. A bucket costs
// roughly 250 bytes (a 64-character key digest, the bucket and the map entry),
// so a full budget holds about 25 MB.
const defaultMaxBuckets = 100_000

var (
	// Instances that share a budget name (one fleet-read limiter per router)
	// add to the same series, so the gauge moves by deltas, never by Set.
	bucketPopulation = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gameplane_api_ratelimit_buckets",
		Help: "In-memory rate-limiter buckets currently held, by budget.",
	}, []string{"budget"})
	bucketEvictions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gameplane_api_ratelimit_bucket_evictions_total",
		Help: "Rate-limiter buckets evicted because the budget reached its bucket cap, by budget.",
	}, []string{"budget"})
)

func newTokenBucket(rate, burst float64) *TokenBucket {
	return namedBucket("", rate, burst)
}

func namedBucket(name string, rate, burst float64) *TokenBucket {
	label := name
	if label == "" {
		label = "unnamed"
	}
	return &TokenBucket{
		name:       name,
		rate:       rate,
		burst:      burst,
		buckets:    map[string]*bucket{},
		maxBuckets: defaultMaxBuckets,
		lastGC:     time.Now(),
		population: bucketPopulation.WithLabelValues(label),
		evictions:  bucketEvictions.WithLabelValues(label),
	}
}

// unlink removes b from the recency list. The caller holds t.mu.
func (t *TokenBucket) unlink(b *bucket) {
	if b.newer != nil {
		b.newer.older = b.older
	} else {
		t.newest = b.older
	}
	if b.older != nil {
		b.older.newer = b.newer
	} else {
		t.oldest = b.newer
	}
	b.newer, b.older = nil, nil
}

// pushNewest puts b at the newest end of the recency list. The caller holds t.mu.
func (t *TokenBucket) pushNewest(b *bucket) {
	b.older = t.newest
	b.newer = nil
	if t.newest != nil {
		t.newest.newer = b
	}
	t.newest = b
	if t.oldest == nil {
		t.oldest = b
	}
}

// remove drops b from the map and the recency list. The caller holds t.mu.
func (t *TokenBucket) remove(b *bucket) {
	t.unlink(b)
	delete(t.buckets, b.key)
	t.population.Dec()
}

// Allow returns true if the key has tokens available and reserves one, false otherwise.
func (t *TokenBucket) Allow(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()

	// Opportunistic GC — buckets untouched for >5 min are dropped.
	if now.Sub(t.lastGC) > 5*time.Minute {
		for _, b := range t.buckets {
			if now.Sub(b.lastUpdate) > 5*time.Minute {
				t.remove(b)
			}
		}
		t.lastGC = now
	}

	b, ok := t.buckets[key]
	if ok {
		t.unlink(b)
	} else {
		// At the cap, the least recently used buckets make room for the new key.
		for len(t.buckets) >= t.maxBuckets && t.oldest != nil {
			t.remove(t.oldest)
			t.evictions.Inc()
		}
		b = &bucket{tokens: t.burst, lastUpdate: now, key: key}
		t.buckets[key] = b
		t.population.Inc()
	}
	t.pushNewest(b)
	elapsed := now.Sub(b.lastUpdate).Seconds()
	b.tokens += elapsed * t.rate
	if b.tokens > t.burst {
		b.tokens = t.burst
	}
	b.lastUpdate = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Middleware enforces the bucket against the client IP. The client IP must
// be set in the request context via chi's ClientIPFromXFF or similar middleware.
func (t *TokenBucket) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Read the client IP from context set by the ClientIPFromXFF middleware.
		// If not set, fall back to the host portion of RemoteAddr for graceful
		// degradation (e.g., in unit tests that don't run the middleware chain).
		clientIP := middleware.GetClientIP(req.Context())
		if clientIP == "" {
			// Fallback: extract host from RemoteAddr if the middleware wasn't applied.
			// net.SplitHostPort handles both IPv4:port and [IPv6]:port forms correctly;
			// for bare addresses (no port), it returns an error and we use the original.
			host, _, err := net.SplitHostPort(req.RemoteAddr)
			if err != nil {
				// No port separator found, use the whole RemoteAddr as the client IP.
				clientIP = req.RemoteAddr
			} else {
				clientIP = host
			}
		}
		if !t.requestBudget(w, req, LimiterSourceKey(clientIP)) {
			return
		}
		next.ServeHTTP(w, req)
	})
}

// LoginLimiter caps login attempts per client IP. 5/min with a burst of
// 10 tolerates accidental retries but starves a brute-forcer of argon2
// cycles quickly.
var LoginLimiter = namedBucket("login_ip", 5.0/60.0, 10)

// LoginUserLimiter caps login attempts per *username*, layered on top of
// LoginLimiter. Without it, an attacker spread across a botnet would
// still burn through usernames at full speed because each IP has its
// own bucket. 3/min with a burst of 6 blunts that without tripping on
// a user fat-fingering their password.
var LoginUserLimiter = namedBucket("login_user", 3.0/60.0, 6)

// OIDCCallbackLimiter guards /auth/oidc/callback. Each redirect back
// from the IdP triggers a token exchange + DB writes; flooding it can
// overwhelm the IdP and the local DB. Tight burst; generous refill.
var OIDCCallbackLimiter = namedBucket("oidc", 10.0/60.0, 10)

// JWTLimiter guards /auth/jwt. Each hit verifies a signature and, for a valid
// token, writes a session. The budget is wide because everyone behind the
// proxy shares its address unless TRUSTED_PROXY_CIDRS names it.
var JWTLimiter = namedBucket("jwt", 1.0, 30)

// NotifyTestLimiter guards the notification test-send endpoint. Each hit
// dials an admin-configured external endpoint synchronously, so it gets a
// far tighter budget than ordinary mutations: enough to poke every sink
// while setting things up, not enough to use the API as a POST cannon.
var NotifyTestLimiter = namedBucket("notify_test", 12.0/60.0, 3)

// MCPTokenFailLimiter caps failed MCP bearer-token lookups per client IP.
// It is checked only after a failed lookup, so valid tokens are never throttled by it.
var MCPTokenFailLimiter = namedBucket("mcp_token_fail_ip", 5.0/60.0, 10)

// MCPTokenReadLimiter caps requests per MCP token, keyed by token ID. It is
// checked on every token-authenticated request.
var MCPTokenReadLimiter = namedBucket("mcp_token_read", 5.0, 50)

// MutationLimiter caps authenticated writes per IP. The login bucket is
// narrow (argon2 is expensive); this one is broad — 60/min with 60
// burst — and only exists to keep a single client from pegging the
// database on a mass create/delete loop.
var MutationLimiter = namedBucket("mutation", 1.0, 60) // 60/min refill, 60 burst

// NewFleetReadLimiter creates a budget shared by all fleet reads on one router:
// 60/min sustained, burst 10. It is independent of login and mutation budgets.
func NewFleetReadLimiter() *TokenBucket { return namedBucket("fleet_read", 1.0, 10) }

// UserMiddleware enforces a bucket keyed by the authenticated account rather
// than IP or session, so separate users behind one proxy do not share a budget.
func (t *TokenBucket) UserMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		u := UserFromContext(req.Context())
		if u == nil {
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		allowed, err := t.check(req, strconv.FormatInt(u.ID, 10))
		if err != nil {
			httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", "1")
			httperr.WriteMessage(w, req, messages.New("server.common.too_many_requests", nil))
			return
		}
		next.ServeHTTP(w, req)
	})
}

// ShareLimiter guards public (unauthenticated) share link endpoints.
// Share links are token-guessable, so we need a tighter budget than general
// mutations but higher than login attempts. 20/min with burst of 20 allows
// legitimate players to retry connection attempts while keeping brute-force
// costs reasonable.
var ShareLimiter = namedBucket("public_share", 20.0/60.0, 20)

// AllowUser is a helper for rate-limit checks keyed on something other
// than the IP (e.g. username). It uses the same hashed bucket key as check
// (the request-budget path), so it drains the bucket a login request consults,
// and lets callers produce custom 429 responses.
func (t *TokenBucket) AllowUser(key string) bool { return t.Allow(bucketKey(key)) }

// LimiterSourceKey maps a client address to its per-IP limiter key: IPv4
// addresses are used as is, IPv6 addresses collapse to their /64 so one
// allocation cannot mint a fresh bucket per address. Only limiter keys use
// it; audit records keep the full address.
func LimiterSourceKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Is4() || a.Is4In6() {
		return ip
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}
