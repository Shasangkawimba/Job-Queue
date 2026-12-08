package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// streamSnapshot adalah payload satu event SSE.
type streamSnapshot struct {
	Stats      any    `json:"stats"`
	Jobs       any    `json:"jobs"`
	ServerTime string `json:"server_time"`
}

// handleStream mengirim snapshot stats + job terbaru lewat Server-Sent Events.
// Dashboard cukup membuka satu koneksi dan mendapat update tiap detik, jadi
// tidak ada polling dari browser.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "SSE tidak didukung")
		return
	}

	interval := time.Second
	if v := r.URL.Query().Get("interval"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms < 200 || ms > 10000 {
			writeError(w, http.StatusBadRequest, "interval harus 200-10000 ms")
			return
		}
		interval = time.Duration(ms) * time.Millisecond
	}

	limit := 60
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ctx := r.Context()

	send := func() error {
		stats, err := s.store.Stats(ctx)
		if err != nil {
			return fmt.Errorf("stats: %w", err)
		}
		jobs, err := s.store.List(ctx, "", limit)
		if err != nil {
			return fmt.Errorf("list: %w", err)
		}
		payload, err := json.Marshal(streamSnapshot{
			Stats:      stats,
			Jobs:       jobs,
			ServerTime: time.Now().UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			return fmt.Errorf("marshal: %w", err)
		}
		if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	// Snapshot pertama langsung dikirim supaya tabel tidak kosong saat load.
	if err := send(); err != nil {
		s.log.Warn("stream gagal kirim snapshot awal", "err", err)
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			// Komentar SSE menjaga koneksi tetap hidup di balik proxy.
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if err := send(); err != nil {
				if strings.Contains(err.Error(), "closed") || ctx.Err() != nil {
					return
				}
				s.log.Error("stream gagal kirim snapshot", "err", err)
				return
			}
		}
	}
}
