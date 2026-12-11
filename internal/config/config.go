// Package config membaca konfigurasi dari environment variable.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"
)

// DatabaseDSN mengembalikan DSN Postgres. DATABASE_URL menang bila ada.
func DatabaseDSN() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable",
		Env("POSTGRES_USER", "jobs"),
		Env("POSTGRES_PASSWORD", "jobs"),
		Env("POSTGRES_HOST", "localhost"),
		Env("POSTGRES_PORT", "5432"),
		Env("POSTGRES_DB", "jobs"),
	)
}

// Env mengambil env string dengan nilai default.
func Env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// IntEnv mengambil env integer. Nilai kosong atau tidak valid jatuh ke default.
func IntEnv(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// DurationEnv mengambil env durasi (format time.ParseDuration).
// Nilai kosong atau tidak valid jatuh ke default.
func DurationEnv(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

// LogLevel membaca env LOG_LEVEL (debug|info|warn|error) menjadi slog.Level.
// Nilai kosong atau tidak dikenal jatuh ke LevelInfo, supaya typo konfigurasi
// tidak mematikan proses maupun menyalakan log debug secara diam-diam.
// Dipakai bersama oleh ketiga binary (api, worker, migrate).
func LogLevel() slog.Level {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(Env("LOG_LEVEL", "info"))); err != nil {
		return slog.LevelInfo
	}
	return lvl
}
