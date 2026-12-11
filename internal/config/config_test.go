package config_test

import (
	"log/slog"
	"testing"

	"github.com/Shasangkawimba/Job-Queue/internal/config"
)

func TestLogLevel(t *testing.T) {
	tests := []struct {
		name string
		env  string // kosong = LOG_LEVEL di-unset lewat Setenv ke ""
		want slog.Level
	}{
		{name: "debug", env: "debug", want: slog.LevelDebug},
		{name: "info", env: "info", want: slog.LevelInfo},
		{name: "warn", env: "warn", want: slog.LevelWarn},
		{name: "error", env: "error", want: slog.LevelError},
		{name: "tidak dikenal jatuh ke info", env: "verbose", want: slog.LevelInfo},
		{name: "kosong jatuh ke info", env: "", want: slog.LevelInfo},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tt.env)
			if got := config.LogLevel(); got != tt.want {
				t.Fatalf("LogLevel() = %v, mau %v", got, tt.want)
			}
		})
	}
}
