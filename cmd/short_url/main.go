package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"short_url/internal/config"
	"short_url/internal/http-server/router"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogpretty"
	"short_url/internal/lib/logger/sslog"
	"short_url/internal/storage/postgresql"
)

const (
	envLocal = "local"
	envDev   = "dev"
	envProd  = "prod"
)

func main() {
	cfg := config.MustLoad()

	log := setupLogger(cfg.Env)
	log.Info("start short_url", slog.String("env", cfg.Env), slog.String("version", "3"))

	// Строка подключения содержит пароль, поэтому в журнал не пишется.
	storage, err := postgresql.New(cfg.Storage.DSN())
	if err != nil {
		log.Error("fail init storage", sslog.Err(err))
		os.Exit(1)
	}
	defer func() { _ = storage.Close() }()

	tokens, err := auth.NewTokenManager(cfg.JWTSecret, cfg.TokenTTL)
	if err != nil {
		log.Error("fail init auth", sslog.Err(err))
		os.Exit(1)
	}

	// Остановка по Ctrl+C или SIGTERM: сервер дожидается текущих запросов.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go cleanupIdempotencyKeys(ctx, log, storage, cfg.KeyTTL, cfg.CleanupInterval)

	handler := router.New(log, storage, tokens, router.Options{
		AccessLog:     true,
		LoginMaxFails: cfg.LoginMaxFails,
		LoginWindow:   cfg.LoginWindow,
	})

	srv := &http.Server{
		Addr:         cfg.Address,
		Handler:      handler,
		ReadTimeout:  cfg.HTTPserver.Timeout,
		WriteTimeout: cfg.HTTPserver.Timeout,
		IdleTimeout:  cfg.HTTPserver.IdleTimeout,
	}

	go func() {
		<-ctx.Done()
		log.Info("stopping server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Error("shutdown", sslog.Err(err))
		}
	}()

	log.Info("start server", slog.String("address", cfg.Address))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("fail start server", sslog.Err(err))
		stop()
		_ = storage.Close()
		os.Exit(1)
	}
	log.Info("server stopped")
}

// cleanupIdempotencyKeys раз в every удаляет ключи защиты от повторов старше ttl (ЛР3, A.5).
func cleanupIdempotencyKeys(ctx context.Context, log *slog.Logger, st *postgresql.Storage, ttl, every time.Duration) {
	if ttl <= 0 || every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := st.DeleteExpiredIdempotencyKeys(ttl)
			if err != nil {
				log.Error("cleanup idempotency keys", sslog.Err(err))
				continue
			}
			if n > 0 {
				log.Info("idempotency keys cleaned", slog.Int64("deleted", n))
			}
		}
	}
}

func setupLogger(env string) *slog.Logger {
	switch env {
	case envLocal:
		return setupPrettySlog()
	case envDev:
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
	case envProd:
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	default: // неизвестное значение env не должно оставлять сервер без журнала
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
}

func setupPrettySlog() *slog.Logger {
	opts := slogpretty.PrettyHandlerOptions{
		SlogOpts: &slog.HandlerOptions{
			Level: slog.LevelDebug,
		},
	}

	handler := opts.NewPrettyHandler(os.Stdout)

	return slog.New(handler)
}
