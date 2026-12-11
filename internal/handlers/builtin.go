// Package handlers menyediakan handler builtin untuk job queue.
// Handler-wawasan ini dapat didaftarkan ke worker.Registry melalui
// Register(kind, handler). Semua handler harus idempoten karena sistem
// menjamin at-least-once delivery.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/store"
	"github.com/Shasangkawimba/Job-Queue/internal/worker"
)

// EchoPayload adalah struktur payload untuk handler echo.
type EchoPayload struct {
	Message string `json:"message"`
	SleepMS int    `json:"sleep_ms"`
}

// EchoHandler memproses job dengan membaca payload JSON dan mencetak pesan.
// Handler ini sengaja sederhana untuk contoh dan pengujian.
// Bila SleepMS > 0, handler menunggu sehingga kita dapat menguji lease dan heartbeat.
func EchoHandler(ctx context.Context, job store.Job) error {
	var p EchoPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		// Payload rusak tidak akan membaik dengan retry -> tandai permanen.
		return worker.Permanent(fmt.Errorf("payload echo tidak valid: %w", err))
	}
	if p.SleepMS > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(p.SleepMS) * time.Millisecond):
		}
	}
	slog.Info("echo", "job_id", job.ID, "message", p.Message)
	return nil
}

// AlwaysFailHandler selalu mengembalikan error, berguna untuk menguji jalur
// retry/backoff hingga job menjadi dead.
func AlwaysFailHandler(ctx context.Context, job store.Job) error {
	return errors.New("kegagalan disengaja pada attempt " + fmt.Sprint(job.Attempts))
}

// RegisterBuiltins mendaftarkan semua handler builtin ke registry worker.
// Handler yang sama tidak boleh didaftarkan dua kali.
func RegisterBuiltins(reg *worker.Registry) error {
	if err := reg.Register("echo", EchoHandler); err != nil {
		return err
	}
	if err := reg.Register("always_fail", AlwaysFailHandler); err != nil {
		return err
	}
	return nil
}
