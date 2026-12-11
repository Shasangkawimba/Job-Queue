package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/api"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

// TestStreamSendsSnapshot memastikan /v1/stream mengirim event snapshot
// pertama langsung (tanpa menunggu tick) dan isinya sesuai isi antrean.
func TestStreamSendsSnapshot(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL tidak di-set, test integrasi dilewati")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	st, err := store.Open(ctx, dsn, 4)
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
	if _, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(api.NewServer(st, logger, nil, nil).Routes())
	defer srv.Close()

	reqCtx, cancelReq := context.WithTimeout(ctx, 5*time.Second)
	defer cancelReq()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/v1/stream?interval=200", nil)
	if err != nil {
		t.Fatalf("buat request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request stream: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, mau 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content-type = %q, mau text/event-stream", ct)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)

	var payload string
	for i := 0; i < 20 && scanner.Scan(); i++ {
		line := scanner.Text()
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			payload = data
			break
		}
	}
	if payload == "" {
		t.Fatal("tidak menerima event data dari stream")
	}

	var snap struct {
		Stats struct {
			Pending int `json:"pending"`
		} `json:"stats"`
		Jobs []struct {
			Kind string `json:"kind"`
		} `json:"jobs"`
		ServerTime string `json:"server_time"`
	}
	if err := json.Unmarshal([]byte(payload), &snap); err != nil {
		t.Fatalf("decode payload: %v (payload=%q)", err, payload)
	}
	if snap.Stats.Pending < 1 {
		t.Fatalf("pending = %d, mau >= 1", snap.Stats.Pending)
	}
	if len(snap.Jobs) == 0 || snap.Jobs[0].Kind != "echo" {
		t.Fatalf("jobs = %+v, mau job pertama kind echo", snap.Jobs)
	}
	if snap.ServerTime == "" {
		t.Fatal("server_time kosong")
	}
}
