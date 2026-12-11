// Command api menjalankan HTTP API untuk enqueue dan inspeksi job.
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

	"github.com/Shasangkawimba/Job-Queue/internal/api"
	"github.com/Shasangkawimba/Job-Queue/internal/auth"
	"github.com/Shasangkawimba/Job-Queue/internal/config"
	"github.com/Shasangkawimba/Job-Queue/internal/metrics"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: config.LogLevel()}))
	slog.SetDefault(log)

	if err := run(log); err != nil {
		log.Error("api berhenti dengan error", "err", err)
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

	cfg := auth.ParseKeys(os.Getenv("API_KEYS"))
	if !cfg.Enabled() {
		// Dev-friendly default, tapi jangan sampai prod diam-diam terbuka.
		log.Warn("API_KEYS kosong: autentikasi /v1 nonaktif (hanya untuk development)")
	}

	srv := &http.Server{
		Addr:              config.Env("API_ADDR", ":8080"),
		Handler:           api.NewServer(st, log, metrics.NewRegistry(), cfg).Routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("api listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("shutdown api, menunggu request selesai")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	log.Info("api berhenti bersih")
	return nil
}
