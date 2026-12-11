package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

// newStore membuka store ke TEST_DATABASE_URL dan mengosongkan tabel jobs.
// Test dilewati bila env tidak di-set supaya `go test ./...` tetap jalan
// tanpa Postgres.
func newStore(t *testing.T) *store.Store {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL tidak di-set, test integrasi dilewati")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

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
	return st
}

func TestEnqueueAndClaimOnce(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	job, err := st.Enqueue(ctx, store.EnqueueInput{
		Kind:    "echo",
		Payload: json.RawMessage(`{"message":"halo"}`),
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if job.Status != store.StatusPending {
		t.Fatalf("status awal = %q, mau pending", job.Status)
	}
	if job.MaxAttempts != 5 {
		t.Fatalf("max_attempts default = %d, mau 5", job.MaxAttempts)
	}

	claimed, err := st.ClaimBatch(ctx, "worker-a", 10, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("job diklaim = %d, mau 1", len(claimed))
	}
	if claimed[0].ID != job.ID {
		t.Fatalf("id diklaim = %d, mau %d", claimed[0].ID, job.ID)
	}
	if claimed[0].Attempts != 1 {
		t.Fatalf("attempts = %d, mau 1", claimed[0].Attempts)
	}
	if claimed[0].LockedBy == nil || *claimed[0].LockedBy != "worker-a" {
		t.Fatalf("locked_by = %v, mau worker-a", claimed[0].LockedBy)
	}

	// Klaim kedua tidak boleh mendapat job yang sama (lease masih aktif).
	again, err := st.ClaimBatch(ctx, "worker-b", 10, time.Minute)
	if err != nil {
		t.Fatalf("claim kedua: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("klaim kedua dapat %d job, mau 0 (SKIP LOCKED / lease)", len(again))
	}

	if err := st.Complete(ctx, job.ID); err != nil {
		t.Fatalf("complete: %v", err)
	}
	got, err := st.Get(ctx, job.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != store.StatusDone {
		t.Fatalf("status akhir = %q, mau done", got.Status)
	}
	if got.FinishedAt == nil {
		t.Fatal("finished_at kosong untuk job done")
	}
}

// TestConcurrentClaimNoDuplicates adalah test inti SKIP LOCKED: banyak worker
// mengklaim bersamaan dan setiap job harus dipegang tepat satu worker.
func TestConcurrentClaimNoDuplicates(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	const total = 60
	for i := 0; i < total; i++ {
		if _, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo"}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	var (
		mu     sync.Mutex
		seen   = make(map[int64]int)
		claims []int
		wg     sync.WaitGroup
	)

	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			workerID := fmt.Sprintf("worker-%d", w)
			for {
				jobs, err := st.ClaimBatch(ctx, workerID, 7, time.Minute)
				if err != nil {
					t.Errorf("claim worker %d: %v", w, err)
					return
				}
				if len(jobs) == 0 {
					return
				}
				mu.Lock()
				for _, j := range jobs {
					seen[j.ID]++
				}
				claims = append(claims, len(jobs))
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()

	if len(seen) != total {
		t.Fatalf("job unik diklaim = %d, mau %d", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("job %d diklaim %d kali, mau 1", id, n)
		}
	}

	var running int
	if err := st.Pool().QueryRow(ctx, "SELECT count(*) FROM jobs WHERE status = 'running'").Scan(&running); err != nil {
		t.Fatalf("hitung running: %v", err)
	}
	if running != total {
		t.Fatalf("job running = %d, mau %d", running, total)
	}
}

// TestLeaseReclaim memastikan worker yang mati tidak membuat job menggantung:
// setelah lease habis, job diambil worker lain dan attempts bertambah.
func TestLeaseReclaim(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	job, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	first, err := st.ClaimBatch(ctx, "worker-mati", 1, 150*time.Millisecond)
	if err != nil || len(first) != 1 {
		t.Fatalf("claim pertama: %v (n=%d)", err, len(first))
	}
	// Worker "mati" tanpa Complete/Fail.
	time.Sleep(400 * time.Millisecond)

	second, err := st.ClaimBatch(ctx, "worker-hidup", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim kedua: %v", err)
	}
	if len(second) != 1 {
		t.Fatalf("job hasil reclaim = %d, mau 1", len(second))
	}
	if second[0].ID != job.ID {
		t.Fatalf("reclaim dapat id %d, mau %d", second[0].ID, job.ID)
	}
	if second[0].Attempts != 2 {
		t.Fatalf("attempts setelah reclaim = %d, mau 2", second[0].Attempts)
	}
	if second[0].LockedBy == nil || *second[0].LockedBy != "worker-hidup" {
		t.Fatalf("locked_by = %v, mau worker-hidup", second[0].LockedBy)
	}
}

func TestFailRetryThenDead(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	job, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", MaxAttempts: 2})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// Attempt 1: gagal -> pending dengan run_at di masa depan (backoff).
	claimed, err := st.ClaimBatch(ctx, "worker-a", 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim 1: %v (n=%d)", err, len(claimed))
	}
	res, err := st.Fail(ctx, claimed[0], errors.New("boom"), false, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("fail 1: %v", err)
	}
	if res.Status != store.StatusPending || res.RetryAt == nil {
		t.Fatalf("hasil fail 1 = %+v, mau pending dengan retry_at", res)
	}

	// Job belum siap karena backoff.
	if got, err := st.ClaimBatch(ctx, "worker-a", 1, time.Minute); err != nil || len(got) != 0 {
		t.Fatalf("klaim saat backoff = %d job (err %v), mau 0", len(got), err)
	}

	time.Sleep(30 * time.Millisecond)

	// Attempt 2: max_attempts tercapai -> dead.
	claimed, err = st.ClaimBatch(ctx, "worker-a", 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim 2: %v (n=%d)", err, len(claimed))
	}
	if claimed[0].Attempts != 2 {
		t.Fatalf("attempts = %d, mau 2", claimed[0].Attempts)
	}
	res, err = st.Fail(ctx, claimed[0], errors.New("boom lagi"), false, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("fail 2: %v", err)
	}
	if res.Status != store.StatusDead {
		t.Fatalf("status percobaan terakhir = %q, mau dead", res.Status)
	}

	got, err := st.Get(ctx, job.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != store.StatusDead || got.FinishedAt == nil || got.LastError == nil {
		t.Fatalf("job akhir = %+v, mau dead + finished_at + last_error", got)
	}
}

func TestFailPermanentGoesStraightToDead(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	job, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", MaxAttempts: 5})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimBatch(ctx, "worker-a", 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v (n=%d)", err, len(claimed))
	}

	res, err := st.Fail(ctx, claimed[0], errors.New("payload rusak"), true, time.Second)
	if err != nil {
		t.Fatalf("fail permanent: %v", err)
	}
	if res.Status != store.StatusDead {
		t.Fatalf("status = %q, mau dead walau attempts belum habis", res.Status)
	}

	got, err := st.Get(ctx, job.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != store.StatusDead {
		t.Fatalf("status tersimpan = %q, mau dead", got.Status)
	}
}

func TestPriorityAndRunAtOrdering(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	low, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", Priority: 1})
	if err != nil {
		t.Fatalf("enqueue low: %v", err)
	}
	high, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", Priority: 10})
	if err != nil {
		t.Fatalf("enqueue high: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if _, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", Priority: 100, RunAt: &future}); err != nil {
		t.Fatalf("enqueue future: %v", err)
	}

	claimed, err := st.ClaimBatch(ctx, "worker-a", 10, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(claimed) != 2 {
		t.Fatalf("job siap = %d, mau 2 (job run_at masa depan belum boleh diambil)", len(claimed))
	}
	if claimed[0].ID != high.ID || claimed[1].ID != low.ID {
		t.Fatalf("urutan klaim = [%d %d], mau [%d %d] (priority tinggi dulu)",
			claimed[0].ID, claimed[1].ID, high.ID, low.ID)
	}
}

func TestExtendLeaseKeepsJob(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	job, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := st.ClaimBatch(ctx, "worker-a", 1, 100*time.Millisecond); err != nil {
		t.Fatalf("claim: %v", err)
	}

	time.Sleep(60 * time.Millisecond)
	if err := st.ExtendLease(ctx, job.ID, time.Minute); err != nil {
		t.Fatalf("extend lease: %v", err)
	}
	time.Sleep(150 * time.Millisecond) // melewati lease awal

	got, err := st.ClaimBatch(ctx, "worker-b", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim kedua: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("job direbut walau lease diperpanjang (n=%d)", len(got))
	}
}

// TestMigrateIdempotent memastikan migrasi aman dijalankan berulang.
func TestMigrateIdempotent(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	if err := store.Migrate(ctx, st.Pool()); err != nil {
		t.Fatalf("migrasi kedua: %v", err)
	}

	var count int
	if err := st.Pool().QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("hitung schema_migrations: %v", err)
	}
	if count != 2 {
		t.Fatalf("versi migrasi tercatat = %d, mau 2 (0001 + 0002)", count)
	}

	// Pastikan tabel jobs masih utuh setelah migrasi dijalankan dua kali.
	var exists bool
	if err := st.Pool().QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = 'jobs')",
	).Scan(&exists); err != nil {
		t.Fatalf("cek tabel jobs: %v", err)
	}
	if !exists {
		t.Fatal("tabel jobs tidak ada")
	}
}
