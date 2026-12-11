// Command migrate menerapkan migrasi SQL yang di-embed di package store.
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/config"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: config.LogLevel()}))

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	st, err := store.Open(ctx, config.DatabaseDSN(), 2)
	if err != nil {
		log.Error("gagal konek database", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	if err := store.Migrate(ctx, st.Pool()); err != nil {
		log.Error("migrasi gagal", "err", err)
		os.Exit(1)
	}
	log.Info("migrasi selesai")
}
