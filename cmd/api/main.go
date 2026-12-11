package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/platform/cache"
	"github.com/Pawstad/daymark-engine/internal/platform/database"
	"github.com/Pawstad/daymark-engine/internal/platform/httpserver"
	"github.com/Pawstad/daymark-engine/internal/platform/jobs"
	"github.com/Pawstad/daymark-engine/internal/platform/logger"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	log := logger.New(cfg.Log.Level, cfg.App.Env)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbPool, err := database.NewPool(ctx, cfg.Database)
	if err != nil {
		log.Error("failed to connect to postgres", "error", err)
		os.Exit(1)
	}
	defer dbPool.Close()

	redisClient, err := cache.New(ctx, cfg.Redis)
	if err != nil {
		log.Error("failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer redisClient.Close()

	// Insert-only River client ready for Phase 2+ modules to enqueue jobs transactionally.
	_, err = jobs.NewInsertOnlyClient(dbPool, log)
	if err != nil {
		log.Error("failed to initialize river client", "error", err)
		os.Exit(1)
	}

	router, err := httpserver.NewRouter(httpserver.RouterDeps{
		Config:         cfg,
		Logger:         log,
		DB:             dbPool,
		Redis:          redisClient,
		RateLimitStore: redisClient,
	})
	if err != nil {
		log.Error("failed to build http router", "error", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              cfg.App.Addr(),
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Info("starting api server", "addr", cfg.App.Addr(), "env", cfg.App.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("api server exited unexpectedly", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Info("shutting down api server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	log.Info("api server stopped")
}
