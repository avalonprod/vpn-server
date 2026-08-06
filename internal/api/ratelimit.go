package api

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// limiter — «дырявое ведро» на каждый ключ: сколько запросов можно сделать
// подряд (burst) и как быстро восстанавливается право на следующий (rate).
// Держится в памяти процесса: для одного инстанса этого достаточно, а тащить
// ради счётчиков Redis в проект пока незачем.
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    time.Duration
	burst   float64
	now     func() time.Time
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
		now:     time.Now,
	}
}

// allow списывает попытку и возвращает, сколько ждать до следующей.
func (l *limiter) allow(key string) (bool, time.Duration) {
	now := l.now()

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

const maxTrackedKeys = 50000

// evict убирает записи, которые уже полностью восстановились: они ничего не
// ограничивают, но занимают память.
func (l *limiter) evict(now time.Time) {
	full := time.Duration(l.burst * float64(l.rate))
	for key, b := range l.buckets {
		if now.Sub(b.lastSeen) > full {
			delete(l.buckets, key)
		}
	}

	// Всплеск уникальных ключей (перебор адресов с разных IP) не должен
	// разрастить карту без предела.
	if len(l.buckets) >= maxTrackedKeys {
		clear(l.buckets)
	}
}

type rateLimit struct {
	burst int
	per   time.Duration
}

// limit ограничивает частоту по IP клиента. Ключ дополняется именем правила,
// чтобы лимиты разных ручек не съедали друг друга.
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

// limitKey ограничивает частоту по произвольному ключу — например по адресу
// почты, чтобы подбор пароля к конкретному аккаунту не обходился сменой IP.
func (a *API) limitKey(l *limiter, key string) (bool, time.Duration) {
	if !a.cfg.RateLimitEnabled {
		return true, 0
	}
	return l.allow(key)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
