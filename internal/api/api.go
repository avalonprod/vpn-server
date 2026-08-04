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
)

type Config struct {
	AllowedOrigins []string
	RequestTimeout time.Duration
	MaxBodyBytes   int64
}

type API struct {
	admins    *admin.Service
	locations *location.Service
	activity  *activity.Service
	cfg       Config
}

func New(admins *admin.Service, locations *location.Service, activityLog *activity.Service, cfg Config) *API {
	if len(cfg.AllowedOrigins) == 0 {
		cfg.AllowedOrigins = []string{"*"}
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 20 * time.Second
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	return &API{admins: admins, locations: locations, activity: activityLog, cfg: cfg}
}

func (a *API) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   a.cfg.AllowedOrigins,
		AllowedMethods:   []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete, http.MethodOptions},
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
	r.Get("/openapi.yaml", a.openAPISpec)
	r.Get("/docs", a.swaggerUI)

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/locations", a.listLocations)

		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", a.register)
			r.Get("/verify", a.verifyEmail)
			r.Post("/verify/resend", a.resendVerification)
			r.Post("/login", a.login)
			r.Post("/refresh", a.refresh)
			r.Post("/logout", a.logout)
			r.Get("/invites/{token}", a.inviteInfo)
			r.Post("/invites/accept", a.acceptInvite)
		})

		r.Group(func(r chi.Router) {
			r.Use(a.authenticate)
			r.Get("/me", a.me)
			r.Patch("/me", a.updateProfile)
			r.Post("/me/password", a.updatePassword)
			r.Patch("/organization", a.updateOrganization)
			r.Get("/activity", a.listActivity)
			r.Get("/permissions", a.listPermissions)

			r.Route("/admins", func(r chi.Router) {
				r.Get("/", a.listAdmins)
				r.Patch("/{id}", a.updateAdminPermissions)
				r.Delete("/{id}", a.deleteAdmin)

				r.Route("/invites", func(r chi.Router) {
					r.Get("/", a.listInvites)
					r.Post("/", a.createInvite)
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
