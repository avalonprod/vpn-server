// Package app собирает и запускает приложение.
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

	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/config"
	"github.com/spaceszone/vpn-server/internal/service"
	"github.com/spaceszone/vpn-server/internal/store"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/mongodb"
)

func Run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mongoClient, err := mongodb.Connect(ctx, mongodb.Config{
		URI:      cfg.Mongo.URI,
		Database: cfg.Mongo.Database,
		Timeout:  cfg.Mongo.Timeout,
	})
	if err != nil {
		return err
	}

	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mongoClient.Close(shutdownCtx); err != nil {
			log.Error("mongo disconnect failed", "error", err)
		}
	}()

	st := store.New(mongoClient.DB())

	indexCtx, cancelIndex := context.WithTimeout(ctx, cfg.Mongo.Timeout)
	defer cancelIndex()
	if err := st.EnsureIndexes(indexCtx); err != nil {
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
	})
	if cfg.SMTP.Host == "" {
		log.Warn("smtp is not configured, activation emails will be written to the log")
	}

	services := service.New(st, mail, service.Config{
		JWTSecret:                 cfg.JWT.Secret,
		JWTTTL:                    cfg.JWT.TTL,
		InviteTTL:                 cfg.InviteTTL,
		ActivationTTL:             cfg.ActivationTTL,
		ResendCooldown:            cfg.ResendCooldown,
		PublicURL:                 cfg.PublicURL,
		FrontendLoginURL:          cfg.FrontendLoginURL,
		FrontendCreatePasswordURL: cfg.FrontendCreatePasswordURL,
		DefaultCurrency:           cfg.DefaultCurrency,
	})

	srv := &http.Server{
		Addr:         cfg.HTTP.Addr,
		Handler:      api.New(services).Router(),
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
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

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("app: shutdown: %w", err)
	}
	return nil
}
