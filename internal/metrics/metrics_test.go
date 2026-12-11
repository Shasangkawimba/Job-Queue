package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRegistryTextFormat(t *testing.T) {
	reg := NewRegistry()
	done := reg.Counter("jobqueue_jobs_completed_total", "Job selesai.")
	done.Inc()
	done.Add(2)

	hist := reg.Histogram("jobqueue_claim_duration_seconds", "Durasi klaim.", []float64{0.01, 0.1})
	hist.Observe(0.004)
	hist.Observe(0.05)

	reg.GaugeFunc("jobqueue_queue_length", "Panjang antrean.", map[string]string{"status": "pending"}, func() float64 { return 7 })

	text := reg.Text()

	for _, want := range []string{
		"# HELP jobqueue_jobs_completed_total Job selesai.\n",
		"# TYPE jobqueue_jobs_completed_total counter\n",
		"jobqueue_jobs_completed_total 3\n",
		"# TYPE jobqueue_claim_duration_seconds histogram\n",
		`jobqueue_claim_duration_seconds_bucket{le="0.01"} 1`,
		`jobqueue_claim_duration_seconds_bucket{le="0.1"} 2`,
		`jobqueue_claim_duration_seconds_bucket{le="+Inf"} 2`,
		"jobqueue_claim_duration_seconds_count 2\n",
		"jobqueue_claim_duration_seconds_sum 0.054",
		`jobqueue_queue_length{status="pending"} 7`,
		"# TYPE jobqueue_queue_length gauge\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output tidak memuat %q\n---\n%s", want, text)
		}
	}
}

func TestHistogramQuantile(t *testing.T) {
	h := NewRegistry().Histogram("latency", "uji", []float64{0.01, 0.02, 0.05, 0.1})
	if got := h.Quantile(0.99); got != 0 {
		t.Fatalf("histogram kosong harus 0, dapat %v", got)
	}

	// 99 observasi di 1 ms, 1 di 50 ms: p99 harus mendekati 10 ms (bukan 50 ms).
	for i := 0; i < 99; i++ {
		h.Observe(0.001)
	}
	h.Observe(0.05)

	p99 := h.Quantile(0.99)
	if p99 < 0.001 || p99 > 0.02 {
		t.Fatalf("p99 harus di antara 1 dan 20 ms, dapat %v", p99)
	}
	if p100 := h.Quantile(1); p100 < 0.05 {
		t.Fatalf("p100 harus minimal 50 ms, dapat %v", p100)
	}
}

func TestCounterAndGaugeDedup(t *testing.T) {
	reg := NewRegistry()
	first := reg.Counter("same_total", "x")
	second := reg.Counter("same_total", "x")
	if first != second {
		t.Fatal("registrasi nama sama harus mengembalikan metrik yang sama")
	}
}

func TestRateWindow(t *testing.T) {
	r := NewRate(60 * time.Second)
	for i := 0; i < 60; i++ {
		r.Add(1)
	}
	if got := r.PerSecond(); got < 0.99 || got > 1.01 {
		t.Fatalf("60 kejadian dalam 60 detik harus ~1/detik, dapat %v", got)
	}

	// Slot yang keluar dari window harus dikosongkan.
	r.mu.Lock()
	r.last -= int64(len(r.slots))
	r.mu.Unlock()
	if got := r.PerSecond(); got != 0 {
		t.Fatalf("setelah window lewat laju harus 0, dapat %v", got)
	}
}

func TestRegisterQueueGaugesCachesAndReportsErrors(t *testing.T) {
	reg := NewRegistry()
	calls := 0
	var fail bool
	RegisterQueueGauges(reg, func(context.Context) (QueueSnapshot, error) {
		calls++
		if fail {
			return QueueSnapshot{}, errors.New("database mati")
		}
		return QueueSnapshot{Pending: 4, Running: 1, Done: 10, Dead: 2, OldestPendingSeconds: 3.5}, nil
	})

	text := reg.Text()
	for _, want := range []string{
		`jobqueue_queue_length{status="pending"} 4`,
		`jobqueue_queue_length{status="done"} 10`,
		"jobqueue_oldest_pending_seconds 3.5",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output tidak memuat %q\n---\n%s", want, text)
		}
	}

	// Lima gauge, satu query: scrape berikutnya dalam 1 detik harus memakai cache.
	_ = reg.Text()
	if calls != 1 {
		t.Fatalf("sumber antrean harus dipanggil sekali per cache window, dipanggil %d kali", calls)
	}

	// Query yang gagal tidak boleh menjatuhkan gauge ke nol, tapi harus terlihat
	// di counter error.
	fail = true
	time.Sleep(1100 * time.Millisecond)
	_ = reg.Text() // scrape gagal: nilai lama tetap dipakai
	text = reg.Text()
	if !strings.Contains(text, `jobqueue_queue_length{status="pending"} 4`) {
		t.Fatalf("nilai terakhir harus dipertahankan saat query gagal\n---\n%s", text)
	}
	if !strings.Contains(text, "jobqueue_queue_scrape_errors_total 1") {
		t.Fatalf("kegagalan scrape harus tercatat sekali, bukan sekali per gauge\n---\n%s", text)
	}
}

// TestWorkerJobDurationHistogram memastikan durasi eksekusi dari Completed,
// Retried, dan Dead masuk ke histogram yang sama, plus gauge p99-nya terdaftar.
func TestWorkerJobDurationHistogram(t *testing.T) {
	w := NewWorker()
	w.Completed(1500 * time.Millisecond)
	w.Retried(250 * time.Millisecond)
	w.Dead(2 * time.Second)

	text := w.Registry().Text()
	for _, want := range []string{
		"# TYPE jobqueue_job_duration_seconds histogram",
		`jobqueue_job_duration_seconds_bucket{le="+Inf"} 3`,
		"jobqueue_job_duration_seconds_count 3",
		"jobqueue_job_duration_seconds_sum 3.75",
		"jobqueue_job_duration_p99_seconds",
		"jobqueue_jobs_completed_total 1",
		"jobqueue_jobs_retries_total 1",
		"jobqueue_jobs_dead_total 1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output worker tidak memuat %q\n---\n%s", want, text)
		}
	}
}
