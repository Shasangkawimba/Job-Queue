// Package e2e menguji jalur lengkap: HTTP API -> Postgres -> worker pool ->
// status akhir job, termasuk penolakan request tanpa token dan retry sampai dead.
//
// Test dilewati bila TEST_DATABASE_URL kosong, sama seperti test integrasi di
// package store, supaya `go test ./...` tetap hijau tanpa Postgres.
package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/api"
	"github.com/Shasangkawimba/Job-Queue/internal/auth"
	"github.com/Shasangkawimba/Job-Queue/internal/handlers"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
	"github.com/Shasangkawimba/Job-Queue/internal/worker"
)

const e2eToken = "e2e-secret-token"

func TestEndToEnd(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL tidak di-set, test e2e dilewati")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Package lain (store, api) memakai TEST_DATABASE_URL langsung dan saling
	// TRUNCATE; e2e memakai database sendiri supaya tidak ikut terpotong atau
	// ikut terhitung job-nya saat test binary berjalan paralel.
	dsn = dedicatedDatabase(t, ctx, dsn)

	st, err := store.Open(ctx, dsn, 8)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)

	if err := store.Migrate(ctx, st.Pool()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := st.Pool().Exec(ctx, "TRUNCATE jobs RESTART IDENTITY"); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := auth.ParseKeys(e2eToken + "=e2e")
	srv := httptest.NewServer(api.NewServer(st, logger, nil, cfg).Routes())
	t.Cleanup(srv.Close)

	// Worker pool sungguhan dengan backoff kecil supaya retry cepat teruji.
	reg := worker.NewRegistry()
	if err := handlers.RegisterBuiltins(reg); err != nil {
		t.Fatalf("register handler: %v", err)
	}
	poolCtx, stopPool := context.WithCancel(context.Background())
	pool := worker.New(st, reg, worker.Config{
		WorkerID:       "e2e-worker",
		Workers:        2,
		BatchSize:      5,
		Lease:          5 * time.Second,
		PollInterval:   50 * time.Millisecond,
		DrainTimeout:   2 * time.Second,
		BaseBackoff:    100 * time.Millisecond,
		HeartbeatEvery: time.Second,
	}, logger, nil)
	go func() { _ = pool.Run(poolCtx) }()
	// Cleanup LIFO: stopPool terdaftar setelah st.Close, jadi pool berhenti
	// dan drain dulu sebelum koneksi database ditutup.
	t.Cleanup(stopPool)

	// 1. Tanpa token dan dengan token salah harus ditolak 401.
	for _, tc := range []struct{ name, header string }{
		{"tanpa header", ""},
		{"token salah", "Bearer token-salah"},
	} {
		code := postRaw(t, srv.URL+"/v1/jobs", tc.header, `{"kind":"echo"}`)
		if code != http.StatusUnauthorized {
			t.Fatalf("%s: status enqueue = %d, mau 401", tc.name, code)
		}
	}

	// 2. Enqueue dengan token valid; X-Request-ID diteruskan HTTP -> DB -> respons.
	job := postJob(t, srv.URL, "trace-e2e-1", `{"kind":"echo","payload":{"message":"halo e2e"}}`)
	if job.TraceID == nil || *job.TraceID != "trace-e2e-1" {
		t.Fatalf("trace_id job = %v, mau trace-e2e-1 (korelasi request_id)", job.TraceID)
	}

	// 3. Worker mengklaim dan menyelesaikan job.
	done := pollStatus(t, srv.URL, job.ID, store.StatusDone, 10*time.Second)
	if done.Attempts != 1 {
		t.Fatalf("attempts job selesai = %d, mau 1", done.Attempts)
	}

	// 4. Job yang selalu gagal di-retry sampai attempts habis, lalu dead.
	failing := postJob(t, srv.URL, "trace-e2e-2", `{"kind":"always_fail","max_attempts":2}`)
	dead := pollStatus(t, srv.URL, failing.ID, store.StatusDead, 15*time.Second)
	if dead.Attempts != 2 {
		t.Fatalf("attempts job dead = %d, mau 2", dead.Attempts)
	}
	if dead.LastError == nil || *dead.LastError == "" {
		t.Fatal("job dead harus punya last_error")
	}

	// 5. /healthz tetap publik (tanpa token) untuk healthcheck.
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz tanpa token = %d, mau 200", resp.StatusCode)
	}
}

func postRaw(t *testing.T, url, authHeader, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("buat request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func postJob(t *testing.T, baseURL, traceID, body string) store.Job {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/jobs", strings.NewReader(body))
	if err != nil {
		t.Fatalf("buat request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e2eToken)
	req.Header.Set("X-Request-ID", traceID)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("enqueue status = %d, mau 201 (body: %s)", resp.StatusCode, b)
	}
	var job store.Job
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	return job
}

func pollStatus(t *testing.T, baseURL string, id int64, want string, timeout time.Duration) store.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/jobs/%d", baseURL, id), nil)
		if err != nil {
			t.Fatalf("buat request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+e2eToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET job: %v", err)
		}
		var job store.Job
		decodeErr := json.NewDecoder(resp.Body).Decode(&job)
		resp.Body.Close()
		if decodeErr == nil && resp.StatusCode == http.StatusOK && job.Status == want {
			return job
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("job %d tidak mencapai status %q dalam %s", id, want, timeout)
	return store.Job{}
}

var dbNameRe = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)

// dedicatedDatabase membuat (bila belum ada) database "<base>_e2e" lewat
// koneksi admin ke TEST_DATABASE_URL, lalu mengembalikan DSN yang menunjuk ke
// database itu. Nama divalidasi ketat karena disisipkan sebagai identifier.
func dedicatedDatabase(t *testing.T, ctx context.Context, baseDSN string) string {
	t.Helper()

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	base := strings.TrimPrefix(u.Path, "/")
	if !dbNameRe.MatchString(base) {
		t.Fatalf("nama database test tidak aman: %q", base)
	}
	name := base + "_e2e"

	admin, err := store.Open(ctx, baseDSN, 2)
	if err != nil {
		t.Fatalf("konek admin untuk buat database e2e: %v", err)
	}
	defer admin.Close()

	var exists bool
	if err := admin.Pool().QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name,
	).Scan(&exists); err != nil {
		t.Fatalf("cek database e2e: %v", err)
	}
	if !exists {
		if _, err := admin.Pool().Exec(ctx, fmt.Sprintf(`CREATE DATABASE "%s"`, name)); err != nil {
			t.Fatalf("create database e2e: %v", err)
		}
	}

	u.Path = "/" + name
	return u.String()
}
