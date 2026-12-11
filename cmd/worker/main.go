package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/platform/database"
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

	if err := jobs.Migrate(ctx, dbPool); err != nil {
		log.Error("failed to migrate river schema", "error", err)
		os.Exit(1)
	}

	riverClient, err := jobs.NewWorkerClient(dbPool, log)
	if err != nil {
		log.Error("failed to create river worker client", "error", err)
		os.Exit(1)
	}

	if err := riverClient.Start(ctx); err != nil {
		log.Error("failed to start river worker", "error", err)
		os.Exit(1)
	}
	log.Info("river worker started", "env", cfg.App.Env)

	<-ctx.Done()
	log.Info("shutting down river worker")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := riverClient.Stop(shutdownCtx); err != nil {
		log.Error("river worker stop failed", "error", err)
		os.Exit(1)
	}
	log.Info("river worker stopped")
}
