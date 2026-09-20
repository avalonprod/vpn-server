package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/user"
)

type Config struct {
	AdminAuth        *admin.Auth
	AdminData        *admin.Store
	AllowedOrigins   []string
	FrontendURL      string
	RequestTimeout   time.Duration
	MaxBodyBytes     int64
	RateLimitEnabled bool
	TrustProxy       bool
	TrustedProxies   []string
	ExposeDocs       bool
	ProbeToken       string
}

var (
	limitLogin        = rateLimit{burst: 10, per: 20 * time.Second}
	limitRegister     = rateLimit{burst: 5, per: 2 * time.Minute}
	limitResend       = rateLimit{burst: 5, per: time.Minute}
	limitForgot       = rateLimit{burst: 5, per: 2 * time.Minute}
	limitReset        = rateLimit{burst: 10, per: time.Minute}
	limitVerify       = rateLimit{burst: 10, per: time.Minute}
	limitInvite       = rateLimit{burst: 20, per: 30 * time.Second}
	limitAccept       = rateLimit{burst: 10, per: time.Minute}
	limitSubscription = rateLimit{burst: 60, per: 10 * time.Second}
	limitProbe        = rateLimit{burst: 60, per: 10 * time.Second}
	limitImport       = rateLimit{burst: 5, per: time.Minute}
	limitBilling      = rateLimit{burst: 10, per: time.Minute}
	limitCallback     = rateLimit{burst: 240, per: time.Minute}
	limitThreeDS      = rateLimit{burst: 30, per: time.Minute}
)

type API struct {
	users         *user.Service
	servers       *server.Service
	billing       *billing.Service
	cfg           Config
	loginByEmail  *limiter
	forgotByEmail *limiter
}

func New(users *user.Service, servers *server.Service,
	billingService *billing.Service, cfg Config) *API {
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
		users:         users,
		servers:       servers,
		billing:       billingService,
		cfg:           cfg,
		loginByEmail:  newLimiter(10, 30*time.Second),
		forgotByEmail: newLimiter(3, 2*time.Minute),
	}
}

func (a *API) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	if a.cfg.TrustProxy {
		r.Use(middleware.ClientIPFromXFF(a.cfg.TrustedProxies...))
	}
	r.Use(requestLogger)
	r.Use(recoverPanics)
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

	r.Get(healthPath, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	if a.cfg.ExposeDocs {
		r.Get("/openapi.yaml", a.openAPISpec)
		r.Get("/docs", a.swaggerUI)
	}

	r.Get("/s/{token}", a.limit("subscription", limitSubscription, a.subscription))
	r.Get("/connect/{token}", a.limit("connect-page", limitSubscription, a.connectPage))

	r.Route("/api/v1", func(r chi.Router) {
		a.adminRoutes(r)
		r.Get("/connection/{token}", a.limit("connection", limitSubscription, a.connection))

		r.Post("/webhooks/nowpayments", a.limit("callback", limitCallback, a.nowpaymentsCallback))
		r.Post("/webhooks/cloudpayments/{event}",
			a.limit("card-callback", limitCallback, a.cloudpaymentsNotification))
		r.Post("/billing/3ds/{id}", a.limit("three-ds", limitThreeDS, a.complete3DS))

		r.Route("/probes", func(r chi.Router) {
			r.Get("/targets", a.limit("probe-targets", limitProbe, a.probeTargets))
			r.Post("/report", a.limit("probe-report", limitProbe, a.probeReport))
		})

		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", a.limit("register", limitRegister, a.register))
			r.Post("/verify", a.limit("verify", limitVerify, a.verifyEmail))
			r.Post("/verify/resend", a.limit("resend", limitResend, a.resendVerification))
			r.Post("/password/forgot", a.limit("password-forgot", limitForgot, a.forgotPassword))
			r.Get("/password/reset/{token}",
				a.limit("password-reset-info", limitReset, a.passwordResetInfo))
			r.Post("/password/reset", a.limit("password-reset", limitReset, a.resetPassword))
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
			r.Get("/plans", a.listPlans)

			r.Route("/billing", func(r chi.Router) {
				r.Get("/", a.getBilling)
				r.Get("/invoices", a.listBillingInvoices)
				r.Get("/invoices/{id}/payment", a.getInvoicePayment)
				r.Post("/invoices/{id}/payment",
					a.limit("billing-payment", limitBilling, a.createInvoicePayment))
				r.Post("/subscription", a.limit("billing", limitBilling, a.createSubscription))
				r.Post("/plan-request", a.limit("billing", limitBilling, a.requestPlan))
				r.Put("/plan", a.limit("billing", limitBilling, a.changePlan))
				r.Post("/cancel", a.limit("billing", limitBilling, a.cancelSubscription))
				r.Post("/resume", a.limit("billing", limitBilling, a.resumeSubscription))
				r.Put("/auto-renew", a.limit("billing", limitBilling, a.setAutoRenew))
				r.Get("/cards", a.listCards)
				r.Post("/cards", a.limit("billing-card", limitBilling, a.attachCard))
				r.Delete("/cards/{id}", a.limit("billing-card", limitBilling, a.deleteCard))
				r.Put("/cards/{id}/default", a.limit("billing-card", limitBilling, a.makeCardDefault))
			})

			r.Group(func(r chi.Router) {
				r.Use(a.requireActivated)

				r.Get("/me/connection", a.myConnection)
				r.Patch("/organization", a.updateOrganization)
				r.Get("/servers", a.listServers)
				r.Get("/vpn/status", a.vpnStatus)

				r.Route("/users", func(r chi.Router) {
					r.Get("/", a.listUsers)
					r.Post("/", a.limit("user-create", limitInvite, a.createUser))
					r.Post("/import", a.limit("user-import", limitImport, a.importUsers))
					r.Get("/{id}", a.getUser)
					r.Patch("/{id}", a.updateUser)
					r.Put("/{id}/role", a.limit("user-role", limitInvite, a.changeUserRole))
					r.Delete("/{id}", a.deleteUser)
					r.Post("/{id}/invite", a.limit("user-invite", limitInvite, a.resendUserInvite))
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
