// Command worker menjalankan worker pool yang mengklaim dan mengeksekusi job.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/config"
	"github.com/Shasangkawimba/Job-Queue/internal/metrics"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
	"github.com/Shasangkawimba/Job-Queue/internal/worker"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLevel(config.Env("LOG_LEVEL", "info")),
	}))
	slog.SetDefault(log)

	if err := run(log); err != nil {
		log.Error("worker berhenti dengan error", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	st, err := store.Open(openCtx, config.DatabaseDSN(), int32(config.IntEnv("DB_MAX_CONNS", 10)))
	cancel()
	if err != nil {
		return err
	}
	defer st.Close()

	registry := worker.NewRegistry()

	// Handler contoh: hapus/ganti dengan job nyata. Payload berbentuk JSON
	// bebas; aturan kontrak payload ditentukan di sini.
	if err := registry.Register("echo", func(ctx context.Context, job store.Job) error {
		var payload struct {
			Message string `json:"message"`
			SleepMS int    `json:"sleep_ms"`
		}
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			// Payload rusak tidak akan membaik dengan retry.
			return worker.Permanent(fmt.Errorf("payload echo tidak valid: %w", err))
		}
		if payload.SleepMS > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(payload.SleepMS) * time.Millisecond):
			}
		}
		log.Info("echo", "job_id", job.ID, "message", payload.Message)
		return nil
	}); err != nil {
		return err
	}

	// Handler kedua sengaja selalu gagal untuk mencoba jalur retry/backoff.
	if err := registry.Register("always_fail", func(ctx context.Context, job store.Job) error {
		return fmt.Errorf("kegagalan disengaja pada attempt %d", job.Attempts)
	}); err != nil {
		return err
	}

	hostname, _ := os.Hostname()
	cfg := worker.Config{
		WorkerID:       fmt.Sprintf("%s-%d", hostname, os.Getpid()),
		Workers:        config.IntEnv("WORKERS", 4),
		BatchSize:      config.IntEnv("CLAIM_BATCH_SIZE", 5),
		Lease:          config.DurationEnv("JOB_LEASE", 30*time.Second),
		PollInterval:   config.DurationEnv("POLL_INTERVAL", 500*time.Millisecond),
		DrainTimeout:   config.DurationEnv("DRAIN_TIMEOUT", 30*time.Second),
		BaseBackoff:    config.DurationEnv("BASE_BACKOFF", 5*time.Second),
		HeartbeatEvery: config.DurationEnv("HEARTBEAT_INTERVAL", 10*time.Second),
	}

	// Metrik proses ini (klaim, retry, throughput) hanya bisa dilihat dari
	// dalam worker, jadi worker membuka port metrics sendiri.
	mw := metrics.NewWorker()
	metrics.RegisterQueueGauges(mw.Registry(), func(ctx context.Context) (metrics.QueueSnapshot, error) {
		snap, err := st.Stats(ctx)
		if err != nil {
			return metrics.QueueSnapshot{}, err
		}
		q := metrics.QueueSnapshot{
			Pending: snap.Pending,
			Running: snap.Running,
			Done:    snap.Done,
			Dead:    snap.Dead,
		}
		if snap.OldestPendingAge != nil {
			q.OldestPendingSeconds = *snap.OldestPendingAge
		}
		return q, nil
	})

	stopMetrics := startMetricsServer(log, mw.Registry())
	defer stopMetrics()

	pool := worker.New(st, registry, cfg, log, mw)
	return pool.Run(ctx)
}

// startMetricsServer membuka endpoint /metrics di METRICS_ADDR. Kegagalan
// membuka port hanya dicatat: worker tetap harus jalan walau metrics mati.
func startMetricsServer(log *slog.Logger, reg *metrics.Registry) func() {
	mux := http.NewServeMux()
	mux.Handle("/metrics", reg.Handler())

	srv := &http.Server{
		Addr:              config.Env("METRICS_ADDR", ":9091"),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Info("metrics listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server metrics berhenti", "err", err)
		}
	}()

	return func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Warn("gagal menutup server metrics", "err", err)
		}
	}
}

func parseLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
