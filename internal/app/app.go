package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/config"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/leadnotify"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/reconcile"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/telegram"
	"github.com/spaceszone/vpn-server/internal/usage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/mongodb"
)

const shutdownTimeout = 15 * time.Second

func emailProvider(enabled bool) string {
	if enabled {
		return "resend"
	}
	return "none"
}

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
		"email_from", cfg.Email.From,
		"email_provider", emailProvider(cfg.Email.Enabled()),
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
	users := user.NewStore(db)
	sessions := user.NewSessionStore(db)
	organizations := organization.NewStore(db)
	servers := server.NewStore(db)
	activityLogs := activity.NewStore(db, cfg.ActivityTTL)
	billingStore := billing.NewStore(db)
	usageStore := usage.NewStore(db, cfg.Workers.UsageTTL)

	indexCtx, cancelIndex := context.WithTimeout(ctx, cfg.Mongo.Timeout)
	defer cancelIndex()
	for _, store := range []indexer{
		users, sessions, organizations, servers, activityLogs, usageStore, billingStore,
	} {
		if err := store.EnsureIndexes(indexCtx); err != nil {
			return err
		}
	}

	var adminAuth *admin.Auth
	var adminData *admin.Store
	var notificationRecipients []int64
	if cfg.Telegram.Enabled() {
		adminAuth = admin.NewAuth(db, cfg.Telegram.BotToken, cfg.Telegram.AdminIDs)
		adminData = admin.NewStore(db, 3*cfg.Workers.HealthInterval)
		for _, store := range []indexer{adminAuth, adminData} {
			indexCtx, cancel := context.WithTimeout(ctx, cfg.Mongo.Timeout)
			err := store.EnsureIndexes(indexCtx)
			cancel()
			if err != nil {
				return err
			}
		}
		if cfg.Telegram.LeadNotifications {
			indexCtx, cancel := context.WithTimeout(ctx, cfg.Mongo.Timeout)
			err := organizations.EnsureLeadNoticeIndex(indexCtx)
			if err == nil {
				err = billingStore.EnsurePlanRequestNoticeIndex(indexCtx)
			}
			cancel()
			if err != nil {
				return err
			}
			notificationRecipients = cfg.Telegram.AdminIDs
		}
	}

	mail := mailer.New(mailer.Config{
		APIKey:   cfg.Email.APIKey,
		From:     cfg.Email.From,
		FromName: cfg.Email.FromName,
		Timeout:  cfg.Email.Timeout,
	})
	if !cfg.Email.Enabled() {
		log.Warn("resend is not configured, no email will be sent: " +
			"registrations stay unconfirmed and employees never get their access link")
	}

	tokens, err := jwt.NewManager(cfg.JWT.Secret)
	if err != nil {
		return err
	}

	activityService := activity.NewService(activityLogs)
	serverService := server.NewService(servers)

	var crypto cryptopay.Provider
	if cfg.NowPayments.Enabled() {
		nowpayments, err := cryptopay.New(cryptopay.Config{
			BaseURL:   cfg.NowPayments.URL,
			APIKey:    cfg.NowPayments.APIKey,
			IPNSecret: cfg.NowPayments.IPNSecret,
			Timeout:   cfg.NowPayments.Timeout,
			Retries:   cfg.NowPayments.Retries,
		})
		if err != nil {
			return err
		}
		crypto = nowpayments
		log.Info("crypto payments enabled", "url", cfg.NowPayments.URL,
			"currency", cryptopay.Currency, "callback", cfg.PublicURL+api.CallbackPath)
	} else {
		log.Warn("crypto payments are disabled: invoices can be issued but not paid, " +
			"set NOWPAYMENTS_API_KEY and NOWPAYMENTS_IPN_SECRET")
	}

	var cards cardpay.Provider
	var vault *cardpay.Vault
	if cfg.CloudPayments.Enabled() {
		cloudpayments, err := cardpay.New(cardpay.Config{
			BaseURL:  cfg.CloudPayments.URL,
			PublicID: cfg.CloudPayments.PublicID,
			Secret:   cfg.CloudPayments.Secret,
			Timeout:  cfg.CloudPayments.Timeout,
			Retries:  cfg.CloudPayments.Retries,
		})
		if err != nil {
			return err
		}
		vault, err = cardpay.NewVault(cfg.CloudPayments.TokenSecret)
		if err != nil {
			return err
		}
		cards = cloudpayments
		log.Info("card payments enabled", "url", cfg.CloudPayments.URL,
			"currency", cfg.CloudPayments.Currency,
			"notifications", cfg.PublicURL+api.CardCallbackPath+"/{check|pay|fail|refund}",
			"3ds_return", cfg.PublicURL+api.ThreeDSPath)
	} else {
		log.Warn("card payments are disabled: set CLOUDPAYMENTS_PUBLIC_ID, " +
			"CLOUDPAYMENTS_API_SECRET and CARD_TOKEN_SECRET")
	}

	billingService := billing.NewService(billingStore, organizations, activityService,
		crypto, cards, vault, mail, billing.Config{
			Trial:                         cfg.Billing.Trial,
			CallbackURL:                   cfg.PublicURL + api.CallbackPath,
			ThreeDSURL:                    cfg.PublicURL + api.ThreeDSPath,
			ThreeDSReturnSecret:           cfg.JWT.Secret,
			CardCurrency:                  cfg.CloudPayments.Currency,
			CardPublicID:                  cfg.CloudPayments.PublicID,
			CardVerifyCents:               int64(cfg.CloudPayments.VerifyCents),
			PlanRequestTo:                 cfg.PlanRequestTo,
			PlanRequestTelegramRecipients: notificationRecipients,
		})

	catalogCtx, cancelCatalog := context.WithTimeout(ctx, cfg.Mongo.Timeout)
	defer cancelCatalog()
	if err := billingService.CheckCatalog(catalogCtx); err != nil {
		return err
	}
	if crypto == nil && cards == nil {
		log.Error("no payment method is connected: nobody can pay the first invoice, " +
			"so nobody can enter the panel at all")
	}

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

	userService := user.NewService(users, sessions, organizations,
		activityService, provider, mail, tokens, user.Config{
			LeadRecipients:   notificationRecipients,
			AccessTokenTTL:   cfg.JWT.AccessTokenTTL,
			RefreshTokenTTL:  cfg.JWT.RefreshTTL,
			VerificationTTL:  cfg.VerificationTTL,
			InviteTTL:        cfg.InviteTTL,
			PasswordResetTTL: cfg.PasswordResetTTL,
			ResendCooldown:   cfg.ResendCooldown,
			FrontendURL:      cfg.FrontendURL,
			SupportEmail:     cfg.SupportEmail,
			SubscriptionURL:  cfg.SubscriptionURL,
			PublicURL:        cfg.PublicURL,
			MailConcurrency:  cfg.Email.MaxConcurrent,
			Squad:            cfg.Remnawave.Squad,
		})

	workerCtx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()

	var workers sync.WaitGroup
	start := func(name string, run func(context.Context)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			run(workerCtx)
		}()
		log.Info("worker started", "worker", name)
	}

	if cfg.Telegram.LeadNotifications {
		telegramClient := telegram.NewClient(cfg.Telegram.BotToken, nil)
		leadNotifier := leadnotify.New(organizations, adminData, telegramClient, cfg.Telegram.AdminIDs)
		planRequestNotifier := leadnotify.NewPlanRequestWorker(billingStore, telegramClient, cfg.Telegram.AdminIDs)
		start("telegram-leads", leadNotifier.Run)
		start("telegram-plan-requests", planRequestNotifier.Run)
	}
	start("seats-recount", userService.RunSeatsRecount)
	start("billing", func(ctx context.Context) { billingService.Run(ctx, cfg.Billing.Interval) })

	if crypto != nil {
		start("crypto-payments", func(ctx context.Context) {
			billingService.RunCharges(ctx, cfg.NowPayments.PollInterval)
		})
	}

	if cards != nil {
		start("card-payments", func(ctx context.Context) {
			billingService.RunCardCharges(ctx, cfg.CloudPayments.PollInterval)
		})
	}

	if provider != nil {
		reconciler := reconcile.New(organizations, users,
			reconcile.NewStateStore(db), provider, userService, reconcile.Config{
				Interval: cfg.Workers.SyncInterval,
				Squad:    cfg.Remnawave.Squad,
			})
		start("reconciler", reconciler.Run)

		collector := usage.NewCollector(users, usageStore, provider, usage.Config{
			Interval: cfg.Workers.UsageInterval,
		})
		start("usage-collector", collector.Run)

		checker := server.NewChecker(servers, provider, server.Config{
			Interval: cfg.Workers.HealthInterval,
			ProbeTTL: cfg.Workers.ProbeTTL,
		})
		start("health-checker", checker.Run)
	}

	handler := api.New(userService, serverService, billingService, api.Config{
		AdminAuth:        adminAuth,
		AdminData:        adminData,
		AllowedOrigins:   cfg.HTTP.AllowedOrigins,
		FrontendURL:      cfg.FrontendURL,
		RequestTimeout:   cfg.HTTP.RequestTimeout,
		MaxBodyBytes:     cfg.HTTP.MaxBodyBytes,
		RateLimitEnabled: cfg.HTTP.RateLimit,
		TrustProxy:       cfg.HTTP.TrustProxy,
		TrustedProxies:   cfg.HTTP.TrustedProxies,
		ExposeDocs:       cfg.HTTP.ExposeDocs,
		ProbeToken:       cfg.ProbeToken,
	}).Router()

	srv := &http.Server{
		Addr:         cfg.HTTP.Addr,
		Handler:      handler,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}

	defer func() {
		stopWorkers()
		workers.Wait()
		waitFor(userService.WaitBackground, shutdownTimeout)
		waitFor(billingService.WaitBackground, shutdownTimeout)
	}()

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
	return nil
}

func waitFor(wait func(), timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-done:
	case <-timer.C:
		slog.Warn("background email sending did not finish in time", "timeout", timeout)
	}
}
