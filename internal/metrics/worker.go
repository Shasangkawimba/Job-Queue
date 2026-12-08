package metrics

import "time"

// Worker mengumpulkan metrik proses worker: klaim, hasil eksekusi, retry, dan
// throughput. Semua metrik ini hidup di proses worker karena di situlah kerja
// terjadi; API hanya mengekspor panjang antrean dari database.
//
// Worker memenuhi interface worker.Observer tanpa perlu import package worker.
type Worker struct {
	reg *Registry

	claimedTotal     *Counter
	completedTotal   *Counter
	retriesTotal     *Counter
	deadTotal        *Counter
	claimErrorsTotal *Counter
	claimDuration    *Histogram

	rate *Rate
}

// NewWorker membuat metrik worker beserta registry-nya.
func NewWorker() *Worker {
	reg := NewRegistry()
	w := &Worker{
		reg:              reg,
		claimedTotal:     reg.Counter("jobqueue_jobs_claimed_total", "Jumlah job yang berhasil diklaim worker."),
		completedTotal:   reg.Counter("jobqueue_jobs_completed_total", "Jumlah job yang selesai sukses."),
		retriesTotal:     reg.Counter("jobqueue_jobs_retries_total", "Jumlah job yang dikembalikan ke antrean untuk retry."),
		deadTotal:        reg.Counter("jobqueue_jobs_dead_total", "Jumlah job yang gagal permanen."),
		claimErrorsTotal: reg.Counter("jobqueue_claim_errors_total", "Jumlah query klaim yang gagal."),
		claimDuration:    reg.Histogram("jobqueue_claim_duration_seconds", "Durasi query klaim job (detik).", nil),
		rate:             NewRate(60 * time.Second),
	}

	reg.GaugeFunc("jobqueue_claim_duration_p99_seconds",
		"Perkiraan p99 durasi klaim, dihitung dari bucket histogram.", nil,
		func() float64 { return w.claimDuration.Quantile(0.99) })

	reg.GaugeFunc("jobqueue_throughput_per_second",
		"Job selesai per detik, rata-rata 60 detik terakhir.", nil,
		w.rate.PerSecond)

	return w
}

// Registry mengembalikan registry untuk endpoint /metrics.
func (w *Worker) Registry() *Registry { return w.reg }

// Claim mencatat satu putaran klaim. Error saat shutdown tidak dicatat pemanggil.
func (w *Worker) Claim(d time.Duration, count int, err error) {
	if err != nil {
		w.claimErrorsTotal.Inc()
		return
	}
	w.claimDuration.Observe(d.Seconds())
	w.claimedTotal.Add(float64(count))
}

// Completed mencatat job yang selesai sukses.
func (w *Worker) Completed() {
	w.completedTotal.Inc()
	w.rate.Add(1)
}

// Retried mencatat job yang dikembalikan ke antrean.
func (w *Worker) Retried() { w.retriesTotal.Inc() }

// Dead mencatat job yang gagal permanen.
func (w *Worker) Dead() { w.deadTotal.Inc() }
