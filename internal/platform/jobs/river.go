package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"
)

const (
	QueueDefault   = river.QueueDefault
	QueueReminders = "reminders"

	defaultJobTimeout  = 30 * time.Second
	defaultMaxAttempts = 5
)

type loggingErrorHandler struct {
	log *slog.Logger
}

func (h loggingErrorHandler) HandleError(_ context.Context, job *rivertype.JobRow, err error) *river.ErrorHandlerResult {
	if h.log != nil {
		h.log.Error("river job failed",
			"job_id", job.ID,
			"kind", job.Kind,
			"attempt", job.Attempt,
			"max_attempts", job.MaxAttempts,
			"error", err,
		)
	}
	return nil
}

func (h loggingErrorHandler) HandlePanic(_ context.Context, job *rivertype.JobRow, panicVal any, _ string) *river.ErrorHandlerResult {
	if h.log != nil {
		h.log.Error("river job panicked",
			"job_id", job.ID,
			"kind", job.Kind,
			"attempt", job.Attempt,
			"panic", panicVal,
		)
	}
	return nil
}

// Migrate applies River's internal PostgreSQL schema migrations.
// Requires a direct/session PostgreSQL connection (not Supavisor transaction pooling).
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return fmt.Errorf("create river migrator: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("migrate river schema: %w", err)
	}
	return nil
}

// NewInsertOnlyClient creates an insert-only River client for cmd/api to enqueue jobs transactionally.
func NewInsertOnlyClient(pool *pgxpool.Pool, log *slog.Logger) (*river.Client[pgx.Tx], error) {
	return river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:      log,
		JobTimeout:  defaultJobTimeout,
		MaxAttempts: defaultMaxAttempts,
	})
}

// NewWorkerClient creates a River client for cmd/worker that consumes queued jobs.
// Requires a direct/session PostgreSQL connection (LISTEN/NOTIFY is incompatible with transaction pooling).
func NewWorkerClient(pool *pgxpool.Pool, log *slog.Logger) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &HealthCheckWorker{Logger: log})

	return river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:       log,
		Workers:      workers,
		JobTimeout:   defaultJobTimeout,
		MaxAttempts:  defaultMaxAttempts,
		ErrorHandler: loggingErrorHandler{log: log},
		Queues: map[string]river.QueueConfig{
			QueueDefault:   {MaxWorkers: 10},
			QueueReminders: {MaxWorkers: 10},
		},
	})
}
