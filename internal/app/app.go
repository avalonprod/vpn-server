package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/config"
	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/member"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/reconcile"
	"github.com/spaceszone/vpn-server/internal/usage"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/mongodb"
)

const shutdownTimeout = 15 * time.Second

type indexer interface {
	EnsureIndexes(context.Context) error
}

func Run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	log.Info("configuration loaded",
		"env", cfg.Env,
		"public_url", cfg.PublicURL,
		"frontend_url", cfg.FrontendURL,
		"cors_allowed_origins", cfg.HTTP.AllowedOrigins,
		"mongo_db", cfg.Mongo.Database,
		"smtp_host", cfg.SMTP.Host,
		"smtp_port", cfg.SMTP.Port,
		"rate_limit", cfg.HTTP.RateLimit,
		"trust_proxy", cfg.HTTP.TrustProxy,
		"expose_docs", cfg.HTTP.ExposeDocs,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mongoClient, err := mongodb.Connect(ctx, mongodb.Config{
		URI:            cfg.Mongo.URI,
		Database:       cfg.Mongo.Database,
		Timeout:        cfg.Mongo.Timeout,
		MaxPoolSize:    cfg.Mongo.MaxPoolSize,
		MinPoolSize:    cfg.Mongo.MinPoolSize,
		MaxConnIdleTTL: cfg.Mongo.MaxConnIdleTTL,
	})
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := mongoClient.Close(closeCtx); err != nil {
			log.Error("mongo disconnect failed", "error", err)
		}
	}()

	db := mongoClient.DB()
	admins := admin.NewStore(db)
	sessions := admin.NewSessionStore(db)
	organizations := organization.NewStore(db)
	locations := location.NewStore(db)
	activityLogs := activity.NewStore(db, cfg.ActivityTTL)
	members := member.NewStore(db)
	usageStore := usage.NewStore(db, cfg.Workers.UsageTTL)

	indexCtx, cancelIndex := context.WithTimeout(ctx, cfg.Mongo.Timeout)
	defer cancelIndex()
	for _, store := range []indexer{
		admins, sessions, organizations, locations, activityLogs, members, usageStore,
	} {
		if err := store.EnsureIndexes(indexCtx); err != nil {
			return err
		}
	}

	// Организации, созданные до интеграции, дозаполняются один раз при старте:
	// без нужных полей они не попали бы ни в сверку, ни в проверку мест.
	if _, err := organizations.Backfill(indexCtx, time.Now().UTC()); err != nil {
		return err
	}

	mail := mailer.New(mailer.Config{
		Host:     cfg.SMTP.Host,
		Port:     cfg.SMTP.Port,
		Username: cfg.SMTP.Username,
		Password: cfg.SMTP.Password,
		From:     cfg.SMTP.From,
		FromName: cfg.SMTP.FromName,
		Timeout:  cfg.SMTP.Timeout,
		TLS:      cfg.SMTP.TLS,
	})
	if cfg.SMTP.Host == "" {
		log.Warn("smtp is not configured, verification emails will be written to the log")
	}

	tokens, err := jwt.NewManager(cfg.JWT.Secret)
	if err != nil {
		return err
	}

	activityService := activity.NewService(activityLogs)
	adminService := admin.NewService(admins, sessions, organizations, activityService, mail, tokens, admin.Config{
		AccessTokenTTL:  cfg.JWT.AccessTokenTTL,
		RefreshTokenTTL: cfg.JWT.RefreshTTL,
		VerificationTTL: cfg.VerificationTTL,
		InviteTTL:       cfg.InviteTTL,
		ResendCooldown:  cfg.ResendCooldown,
		PublicURL:       cfg.PublicURL,
		FrontendURL:     cfg.FrontendURL,
		SupportEmail:    cfg.SupportEmail,
	})
	locationService := location.NewService(locations, cfg.DefaultCurrency)

	// Интеграция с панелью включается наличием адреса. Пока его нет,
	// приложение работает как раньше: сотрудников можно заводить, но доступ
	// не выдаётся, и воркеры не запускаются.
	var provider vpn.Provider
	if cfg.Remnawave.Enabled() {
		remnawave, err := vpn.New(vpn.Config{
			BaseURL: cfg.Remnawave.URL,
			Token:   cfg.Remnawave.Token,
			Timeout: cfg.Remnawave.Timeout,
			Retries: cfg.Remnawave.Retries,
		})
		if err != nil {
			return err
		}
		provider = remnawave
		log.Info("remnawave integration enabled", "url", cfg.Remnawave.URL)
	} else {
		log.Warn("remnawave is not configured, vpn provisioning is disabled")
	}

	memberService := member.NewService(members, organizations, locations, provider, mail, member.Config{
		InviteTTL:       cfg.MemberInviteTTL,
		FrontendURL:     cfg.FrontendURL,
		SubscriptionURL: cfg.SubscriptionURL,
		SupportEmail:    cfg.SupportEmail,
	})

	workerCtx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()

	// Пересчёт мест не зависит от панели: счётчик расходится из-за сбоев
	// на нашей стороне, а не из-за Remnawave.
	go memberService.RunSeatsRecount(workerCtx)

	if provider != nil {
		reconciler := reconcile.New(organizations, members, locations,
			reconcile.NewStateStore(db), provider, reconcile.Config{
				Interval: cfg.Workers.SyncInterval,
			})
		go reconciler.Run(workerCtx)

		collector := usage.NewCollector(members, usageStore, provider, usage.Config{
			Interval: cfg.Workers.UsageInterval,
		})
		go collector.Run(workerCtx)
	}

	handler := api.New(adminService, locationService, activityService, memberService, api.Config{
		AllowedOrigins:   cfg.HTTP.AllowedOrigins,
		RequestTimeout:   cfg.HTTP.RequestTimeout,
		MaxBodyBytes:     cfg.HTTP.MaxBodyBytes,
		RateLimitEnabled: cfg.HTTP.RateLimit,
		TrustProxy:       cfg.HTTP.TrustProxy,
		ExposeDocs:       cfg.HTTP.ExposeDocs,
	}).Router()

	srv := &http.Server{
		Addr:         cfg.HTTP.Addr,
		Handler:      handler,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server started", "addr", cfg.HTTP.Addr, "env", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("app: http server: %w", err)
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("app: shutdown: %w", err)
	}

	stopWorkers()
	adminService.WaitBackground()
	memberService.WaitBackground()
	return nil
}
