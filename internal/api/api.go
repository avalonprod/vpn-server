package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/member"
)

type Config struct {
	AllowedOrigins   []string
	RequestTimeout   time.Duration
	MaxBodyBytes     int64
	RateLimitEnabled bool
	TrustProxy       bool
	ExposeDocs       bool
}

// Частота запросов к чувствительным ручкам: burst — сколько можно подряд,
// per — как быстро восстанавливается право на следующую попытку.
var (
	limitLogin    = rateLimit{burst: 10, per: 20 * time.Second}
	limitRegister = rateLimit{burst: 5, per: 2 * time.Minute}
	limitResend   = rateLimit{burst: 5, per: time.Minute}
	limitInvite   = rateLimit{burst: 20, per: 30 * time.Second}
	limitAccept   = rateLimit{burst: 10, per: time.Minute}
	limitJoin     = rateLimit{burst: 10, per: time.Minute}
	// Подписку клиент дёргает сам при каждом обновлении, поэтому лимит выше:
	// он защищает от перебора токенов, а не от нормальной работы.
	limitSubscription = rateLimit{burst: 60, per: 10 * time.Second}
)

type API struct {
	admins       *admin.Service
	locations    *location.Service
	activity     *activity.Service
	members      *member.Service
	cfg          Config
	loginByEmail *limiter
}

func New(admins *admin.Service, locations *location.Service, activityLog *activity.Service,
	members *member.Service, cfg Config) *API {
	if len(cfg.AllowedOrigins) == 0 {
		cfg.AllowedOrigins = []string{"*"}
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 20 * time.Second
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}

	return &API{
		admins:       admins,
		locations:    locations,
		activity:     activityLog,
		members:      members,
		cfg:          cfg,
		loginByEmail: newLimiter(10, 30*time.Second),
	}
}

func (a *API) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	// Заголовкам X-Forwarded-For можно верить только за своим обратным прокси:
	// иначе клиент подделает адрес и обойдёт ограничение частоты.
	if a.cfg.TrustProxy {
		r.Use(middleware.RealIP)
	}
	r.Use(requestLogger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: a.cfg.AllowedOrigins,
		AllowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut,
			http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		ExposedHeaders:   []string{"Retry-After"},
		AllowCredentials: false,
		MaxAge:           300,
	}))
	r.Use(a.limitBody)
	r.Use(middleware.Timeout(a.cfg.RequestTimeout))

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	if a.cfg.ExposeDocs {
		r.Get("/openapi.yaml", a.openAPISpec)
		r.Get("/docs", a.swaggerUI)
	}

	// Публичные маршруты сотрудника. Вне /api/v1: по ним ходят не клиенты
	// нашего API, а человек из письма и приложение VPN.
	if a.members != nil {
		r.Get("/join/{token}", a.limit("join", limitJoin, a.joinMember))
		r.Get("/s/{token}", a.limit("subscription", limitSubscription, a.subscription))
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/locations", a.listLocations)

		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", a.limit("register", limitRegister, a.register))
			r.Get("/verify", a.verifyEmail)
			r.Post("/verify/resend", a.limit("resend", limitResend, a.resendVerification))
			r.Post("/login", a.limit("login", limitLogin, a.login))
			r.Post("/refresh", a.limit("refresh", limitLogin, a.refresh))
			r.Post("/logout", a.logout)
			r.Get("/invites/{token}", a.limit("invite-info", limitAccept, a.inviteInfo))
			r.Post("/invites/accept", a.limit("invite-accept", limitAccept, a.acceptInvite))
		})

		r.Group(func(r chi.Router) {
			r.Use(a.authenticate)
			r.Get("/me", a.me)
			r.Patch("/me", a.updateProfile)
			r.Post("/me/password", a.updatePassword)
			r.Get("/me/sessions", a.listSessions)
			r.Delete("/me/sessions", a.revokeSessions)
			r.Patch("/organization", a.updateOrganization)
			r.Get("/activity", a.listActivity)
			r.Get("/permissions", a.listPermissions)

			if a.members != nil {
				r.Route("/vpn", func(r chi.Router) {
					r.Get("/status", a.vpnStatus)
					r.Get("/inbounds", a.listInbounds)
					r.Get("/locations", a.listAllLocations)
					r.Put("/locations", a.upsertLocation)
					r.Delete("/locations/{code}", a.deleteLocation)
				})
				r.Put("/organization/locations", a.setOrganizationLocations)

				r.Route("/members", func(r chi.Router) {
					r.Get("/", a.listMembers)
					r.Post("/", a.limit("member-create", limitInvite, a.createMember))
					r.Get("/{id}", a.getMember)
					r.Patch("/{id}", a.updateMember)
					r.Delete("/{id}", a.deleteMember)
					r.Post("/{id}/invite", a.limit("member-invite", limitInvite, a.resendMemberInvite))
					r.Post("/{id}/subscription/rotate", a.rotateMemberSubscription)
				})
			}

			r.Route("/admins", func(r chi.Router) {
				r.Get("/", a.listAdmins)
				r.Patch("/{id}", a.updateAdminPermissions)
				r.Delete("/{id}", a.deleteAdmin)

				r.Route("/invites", func(r chi.Router) {
					r.Get("/", a.listInvites)
					r.Post("/", a.limit("invite-create", limitInvite, a.createInvite))
					r.Delete("/{id}", a.revokeInvite)
				})
			})
		})
	})

	return r
}

func (a *API) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}
