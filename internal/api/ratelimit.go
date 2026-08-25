package api

import (
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/spaceszone/vpn-server/internal/user"
)

type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    time.Duration
	burst   float64
}

type bucket struct {
	tokens   float64
	lastSeen time.Time
}

func newLimiter(burst int, per time.Duration) *limiter {
	if burst < 1 {
		burst = 1
	}
	return &limiter{
		buckets: make(map[string]*bucket),
		rate:    per,
		burst:   float64(burst),
	}
}

func (l *limiter) allow(key string) (bool, time.Duration) {
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxTrackedKeys {
			l.evict(now)
		}
		b = &bucket{tokens: l.burst}
		l.buckets[key] = b
	} else {
		b.tokens += float64(now.Sub(b.lastSeen)) / float64(l.rate)
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
	}
	b.lastSeen = now

	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) * float64(l.rate))
	}
	b.tokens--
	return true, 0
}

const (
	maxTrackedKeys = 50000
	maxKeyLength   = 254
)

func limiterKey(raw string) string {
	key := user.NormalizeEmail(raw)
	if len(key) > maxKeyLength {
		key = key[:maxKeyLength]
	}
	return key
}

func (l *limiter) evict(now time.Time) {
	full := time.Duration(l.burst * float64(l.rate))
	for key, b := range l.buckets {
		if now.Sub(b.lastSeen) > full {
			delete(l.buckets, key)
		}
	}

	if len(l.buckets) < maxTrackedKeys {
		return
	}

	oldest, oldestKey := now, ""
	for key, b := range l.buckets {
		if oldestKey == "" || b.lastSeen.Before(oldest) {
			oldest, oldestKey = b.lastSeen, key
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

type rateLimit struct {
	burst int
	per   time.Duration
}

func (a *API) limit(name string, cfg rateLimit, next http.HandlerFunc) http.HandlerFunc {
	if !a.cfg.RateLimitEnabled {
		return next
	}

	l := newLimiter(cfg.burst, cfg.per)

	return func(w http.ResponseWriter, r *http.Request) {
		ok, retryAfter := l.allow(name + "|" + clientIP(r))
		if !ok {
			writeTooManyRequests(w, retryAfter)
			return
		}
		next(w, r)
	}
}

func (a *API) limitKey(l *limiter, key string) (bool, time.Duration) {
	if !a.cfg.RateLimitEnabled {
		return true, 0
	}
	return l.allow(key)
}

func clientIP(r *http.Request) string {
	if ip := middleware.GetClientIP(r.Context()); ip != "" {
		return ip
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
