// Package api — HTTP-слой админ-панели.
package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/service"
)

// API — набор хендлеров.
type API struct {
	services *service.Service
}

// New создаёт API поверх сервисов.
func New(services *service.Service) *API {
	return &API{services: services}
}

// Router собирает маршруты.
func (a *API) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Документация API
	r.Get("/openapi.yaml", a.openAPISpec)
	r.Get("/docs", a.swaggerUI)

	r.Route("/api/v1", func(r chi.Router) {
		// Публичные маршруты.
		r.Get("/locations", a.listLocations)

		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", a.register)
			r.Get("/activate", a.activate)
			r.Post("/activation/resend", a.resendActivation)
			r.Get("/activation/{token}", a.activationInfo)
			r.Post("/set-password", a.setPassword)
			r.Post("/login", a.login)
			r.Get("/invites/{token}", a.inviteInfo)
			r.Post("/invites/{token}/accept", a.acceptInvite)
		})

		// Защищённые маршруты.
		r.Group(func(r chi.Router) {
			r.Use(a.authMiddleware)

			r.Get("/me", a.me)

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

			r.Route("/users", func(r chi.Router) {
				r.Get("/", a.listUsers)
				r.Post("/", a.createUser)
				r.Get("/{id}", a.getUser)
				r.Patch("/{id}", a.updateUser)
				r.Delete("/{id}", a.deleteUser)
			})

			r.Route("/servers", func(r chi.Router) {
				r.Get("/", a.listServers)
				r.Post("/", a.createServer)
				r.Get("/{id}", a.getServer)
				r.Patch("/{id}", a.updateServer)
				r.Delete("/{id}", a.deleteServer)
			})

			r.Get("/permissions", func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{
					"permissions": model.AllPermissions(),
					"roles":       []model.Role{model.RoleOwner, model.RoleAdmin},
				})
			})
		})
	})

	return r
}
