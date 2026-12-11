package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

func TestHealthCheckWorker_ImplementsDefaultsAndJSONContract(t *testing.T) {
	args := HealthCheckArgs{Source: "smoke"}
	if args.Kind() != "system.health_check" {
		t.Fatalf("unexpected kind: %q", args.Kind())
	}

	b, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if string(b) != `{"source":"smoke"}` {
		t.Fatalf("expected lowercase json field 'source', got: %s", string(b))
	}

	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	w := &HealthCheckWorker{Logger: log}

	// Registering and invoking all river.Worker methods must never nil-panic.
	workers := river.NewWorkers()
	river.AddWorker(workers, w)

	job := &river.Job[HealthCheckArgs]{
		JobRow: &rivertype.JobRow{ID: 42, Kind: args.Kind()},
		Args:   args,
	}

	_ = w.Timeout(job)
	_ = w.NextRetry(job)
	_ = w.Middleware(job.JobRow)

	if err := w.Work(context.Background(), job); err != nil {
		t.Fatalf("Work returned error: %v", err)
	}
	if !strings.Contains(buf.String(), `"source":"smoke"`) {
		t.Fatalf("expected structured log entry, got: %s", buf.String())
	}
}

func TestLoggingErrorHandler_LogsErrorsAndPanics(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	h := loggingErrorHandler{log: log}
	row := &rivertype.JobRow{ID: 7, Kind: "system.health_check", Attempt: 1, MaxAttempts: 5}

	h.HandleError(context.Background(), row, errors.New("temporary failure"))
	h.HandlePanic(context.Background(), row, "boom", "stack")

	out := buf.String()
	if !strings.Contains(out, "river job failed") || !strings.Contains(out, "river job panicked") {
		t.Fatalf("expected error and panic logs, got: %s", out)
	}
}
