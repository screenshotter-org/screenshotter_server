package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/screenshotter-org/screenshotter_server/internal/auth"
	"github.com/screenshotter-org/screenshotter_server/internal/config"
	"github.com/screenshotter-org/screenshotter_server/internal/db"
	"github.com/screenshotter-org/screenshotter_server/internal/handlers"
	"github.com/screenshotter-org/screenshotter_server/internal/server"
	"github.com/screenshotter-org/screenshotter_server/internal/storage"
	"github.com/screenshotter-org/screenshotter_server/internal/tmpl"
)

func main() {
	configPath := flag.String("config", "", "path to TOML config file (default: $SCREENSHOTTER_CONFIG or config.toml)")
	flag.Parse()

	if *configPath == "" {
		if env := os.Getenv("SCREENSHOTTER_CONFIG"); env != "" {
			*configPath = env
		} else {
			*configPath = "config.toml"
		}
	}

	if err := run(*configPath); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)
	for _, warning := range cfg.Warnings {
		logger.Warn(warning, "config", configPath)
	}

	tmpls, err := tmpl.Parse()
	if err != nil {
		return fmt.Errorf("parse templates: %w", err)
	}

	database, err := db.Open(cfg.DB.Driver, cfg.DB.DSN)
	if err != nil {
		return err
	}
	defer database.Close()

	stor, err := storage.New(cfg.Server.StoragePath)
	if err != nil {
		return err
	}

	h := handlers.New(cfg, database, stor, tmpls, tmpl.FontTTF)

	var oidcHandler *auth.OIDCHandler
	if cfg.OIDC.Enabled {
		initCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		oidcHandler, err = auth.NewOIDCHandler(initCtx, cfg, database)
		cancel()
		if err != nil {
			return err
		}
	}

	httpHandler := server.New(cfg, h, oidcHandler, logger)

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: httpHandler,
		// ReadHeaderTimeout bounds how long a client may take to send the
		// request headers, protecting against slowloris. ReadTimeout bounds the
		// whole request, body included, counted from the start of the request;
		// a deadline that fires mid-body is reported by the upload handlers as
		// "408 upload timed out". server.max_upload_mb caps the size separately.
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout.Duration,
		ReadTimeout:       cfg.HTTP.ReadTimeout.Duration,
		WriteTimeout:      cfg.HTTP.WriteTimeout.Duration,
		IdleTimeout:       cfg.HTTP.IdleTimeout.Duration,
	}

	logger.Info("starting server",
		"addr", cfg.ListenAddr,
		"canonical_address", cfg.CanonicalAddress,
		"oidc_enabled", cfg.OIDC.Enabled,
		"tailscale_enabled", cfg.Tailscale.Enabled,
		"proxy_auth_enabled", cfg.ProxyAuth.Enabled,
		"anonymous_enabled", cfg.Anonymous.Enabled,
	)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-quit:
		logger.Info("shutting down")
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer shutdownCancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
	}
	return nil
}

// newLogger returns a structured logger configured at the given level.
func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}
