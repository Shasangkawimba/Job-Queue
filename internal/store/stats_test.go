package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

// TestStatsOldestPendingIgnoresScheduled memastikan job yang masih backoff
// (run_at di masa depan) tidak membuat "paling lama menunggu" jadi negatif.
func TestStatsOldestPendingIgnoresScheduled(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	future := time.Now().Add(2 * time.Minute)
	if _, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", RunAt: &future}); err != nil {
		t.Fatalf("enqueue terjadwal: %v", err)
	}

	got, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if got.Pending != 1 {
		t.Fatalf("pending = %d, mau 1", got.Pending)
	}
	if got.OldestPendingAge != nil || got.OldestPendingAt != nil {
		t.Fatalf("oldest pending = %v/%v, mau kosong karena belum ada yang siap",
			got.OldestPendingAt, got.OldestPendingAge)
	}

	// Job yang sudah siap harus terhitung dan tidak negatif.
	ready := time.Now().Add(-3 * time.Second)
	if _, err := st.Enqueue(ctx, store.EnqueueInput{Kind: "echo", RunAt: &ready}); err != nil {
		t.Fatalf("enqueue siap: %v", err)
	}
	got, err = st.Stats(ctx)
	if err != nil {
		t.Fatalf("stats kedua: %v", err)
	}
	if got.OldestPendingAge == nil {
		t.Fatal("oldest_pending_age kosong padahal ada job siap")
	}
	if *got.OldestPendingAge < 0 {
		t.Fatalf("oldest_pending_age = %v, mau >= 0", *got.OldestPendingAge)
	}
	if *got.OldestPendingAge < 2.5 || *got.OldestPendingAge > 10 {
		t.Fatalf("oldest_pending_age = %v, mau sekitar 3 detik", *got.OldestPendingAge)
	}
}
