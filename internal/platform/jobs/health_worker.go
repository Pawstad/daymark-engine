package jobs

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
)

// HealthCheckArgs is a baseline smoke-test job to verify River worker wiring.
type HealthCheckArgs struct {
	Source string `json:"source"`
}

func (HealthCheckArgs) Kind() string { return "system.health_check" }

type HealthCheckWorker struct {
	river.WorkerDefaults[HealthCheckArgs]
	Logger *slog.Logger
}

func (w *HealthCheckWorker) Work(_ context.Context, job *river.Job[HealthCheckArgs]) error {
	if w.Logger != nil {
		w.Logger.Info("river health check job executed",
			"job_id", job.ID,
			"source", job.Args.Source,
		)
	}
	return nil
}
