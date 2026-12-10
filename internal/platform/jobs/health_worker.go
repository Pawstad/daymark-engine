package jobs

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
)

type HealthCheckArgs struct {
	Source string `river:"source"`
}

func (HealthCheckArgs) Kind() string { return "system.health_check" }

type HealthCheckWorker struct {
	river.Worker[HealthCheckArgs]
	Logger *slog.Logger
}

func (w *HealthCheckWorker) Work(_ context.Context, job *river.Job[HealthCheckArgs]) error {
	if w.Logger != nil {
		w.Logger.Info("river health check job executed",
			"job_id", job.ID, "source", job.Args.Source)
	}
	return nil
}
