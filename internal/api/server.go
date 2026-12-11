// Package api berisi HTTP handler untuk enqueue dan inspeksi job.
package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Shasangkawimba/Job-Queue/internal/auth"
	"github.com/Shasangkawimba/Job-Queue/internal/metrics"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

// Server merangkai router HTTP di atas store.
type Server struct {
	store *store.Store
	log   *slog.Logger
	reg   *metrics.Registry
	cfg   *auth.Config
}

// NewServer membuat server API. Registry metrics boleh nil (dibuat baru),
// dan panjang antrean didaftarkan sebagai gauge dari database.
func NewServer(st *store.Store, log *slog.Logger, reg *metrics.Registry, cfg *auth.Config) *Server {
	if log == nil {
		log = slog.Default()
	}
	if reg == nil {
		reg = metrics.NewRegistry()
	}
	metrics.RegisterQueueGauges(reg, metrics.StoreQueueSource(st))
	return &Server{store: st, log: log, reg: reg, cfg: cfg}
}

// Routes mengembalikan http.Handler lengkap dengan middleware.
//
// /healthz dan /metrics sengaja di luar auth: healthcheck tidak bisa membawa
// token, dan endpoint metrics diasumsikan hanya terjangkau dari jaringan
// internal (Prometheus). Semua /v1/* wajib Bearer token bila API_KEYS di-set.
func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)

	r.Get("/healthz", s.handleHealth)

	// Metrik Prometheus: panjang antrean dibaca dari database saat scrape.
	r.Handle("/metrics", s.reg.Handler())

	r.Group(func(r chi.Router) {
		r.Use(auth.Middleware(s.cfg))

		// Stream SSE sengaja di luar middleware.Timeout: koneksi berumur panjang,
		// sedangkan endpoint lain dibatasi 15 detik.
		r.Get("/v1/stream", s.handleStream)

		r.Group(func(r chi.Router) {
			r.Use(middleware.Timeout(15 * time.Second))

			r.Route("/v1", func(r chi.Router) {
				r.Post("/jobs", s.handleEnqueue)
				r.Get("/jobs", s.handleList)
				r.Get("/jobs/{id}", s.handleGet)
				r.Get("/stats", s.handleStats)
			})
		})
	})
	return r
}

// reqLog mengembalikan logger yang membawa request_id (trace ID) dan
// identitas client, supaya satu request bisa ditelusuri lintas handler.
func (s *Server) reqLog(r *http.Request) *slog.Logger {
	log := s.log.With("request_id", middleware.GetReqID(r.Context()))
	if ident := auth.Identity(r.Context()); ident != "" {
		log = log.With("client", ident)
	}
	return log
}

type enqueueRequest struct {
	Queue       string          `json:"queue"`
	Kind        string          `json:"kind"`
	Payload     json.RawMessage `json:"payload"`
	Priority    int             `json:"priority"`
	RunAt       *time.Time      `json:"run_at"`
	MaxAttempts int             `json:"max_attempts"`
}

func (s *Server) handleEnqueue(w http.ResponseWriter, r *http.Request) {
	var req enqueueRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "body JSON tidak valid: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Kind) == "" {
		writeError(w, http.StatusBadRequest, "field kind wajib diisi")
		return
	}

	job, err := s.store.Enqueue(r.Context(), store.EnqueueInput{
		Queue:       req.Queue,
		Kind:        req.Kind,
		Payload:     req.Payload,
		Priority:    req.Priority,
		RunAt:       req.RunAt,
		MaxAttempts: req.MaxAttempts,
		TraceID:     middleware.GetReqID(r.Context()),
	})
	if err != nil {
		s.reqLog(r).Error("enqueue gagal", "err", err)
		writeError(w, http.StatusInternalServerError, "gagal menyimpan job")
		return
	}

	s.reqLog(r).Info("job di-enqueue", "job_id", job.ID, "kind", job.Kind, "queue", job.Queue)
	w.Header().Set("Location", "/v1/jobs/"+strconv.FormatInt(job.ID, 10))
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id harus angka")
		return
	}
	job, err := s.store.Get(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "job tidak ditemukan")
		return
	}
	if err != nil {
		s.reqLog(r).Error("get job gagal", "err", err, "id", id)
		writeError(w, http.StatusInternalServerError, "gagal membaca job")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	switch status {
	case "", store.StatusPending, store.StatusRunning, store.StatusDone, store.StatusDead:
	default:
		writeError(w, http.StatusBadRequest, "status tidak dikenal")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	jobs, err := s.store.List(r.Context(), status, limit)
	if err != nil {
		s.reqLog(r).Error("list job gagal", "err", err)
		writeError(w, http.StatusInternalServerError, "gagal membaca daftar job")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs, "count": len(jobs)})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.Stats(r.Context())
	if err != nil {
		s.reqLog(r).Error("stats gagal", "err", err)
		writeError(w, http.StatusInternalServerError, "gagal membaca statistik")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var one int
	if err := s.store.Pool().QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database tidak siap")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
