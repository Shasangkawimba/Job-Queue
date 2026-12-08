package metrics

import (
	"context"
	"sync"
	"time"
)

// QueueSnapshot adalah isi antrean pada satu waktu.
type QueueSnapshot struct {
	Pending              int64
	Running              int64
	Done                 int64
	Dead                 int64
	OldestPendingSeconds float64
}

// QueueSource membaca isi antrean; dipanggil saat scrape /metrics.
type QueueSource func(ctx context.Context) (QueueSnapshot, error)

// RegisterQueueGauges mendaftarkan panjang antrean per status sebagai gauge.
//
// Satu scrape menyentuh lima gauge, jadi hasil query di-cache satu detik supaya
// Prometheus yang menembak tiap 15 detik tidak menambah beban database. Kalau
// query gagal, nilai terakhir tetap dipakai dan kegagalannya terlihat di
// jobqueue_queue_scrape_errors_total.
func RegisterQueueGauges(reg *Registry, src QueueSource) {
	cache := &queueCache{src: src, ttl: time.Second}
	errs := reg.Counter("jobqueue_queue_scrape_errors_total", "Jumlah scrape yang gagal membaca isi antrean dari database.")

	gauge := func(status string, pick func(QueueSnapshot) int64) {
		reg.GaugeFunc("jobqueue_queue_length", "Jumlah job per status.", map[string]string{"status": status},
			func() float64 { return float64(pick(cache.get(errs))) })
	}
	gauge("pending", func(q QueueSnapshot) int64 { return q.Pending })
	gauge("running", func(q QueueSnapshot) int64 { return q.Running })
	gauge("done", func(q QueueSnapshot) int64 { return q.Done })
	gauge("dead", func(q QueueSnapshot) int64 { return q.Dead })

	reg.GaugeFunc("jobqueue_oldest_pending_seconds",
		"Umur job paling lama yang sudah siap dijalankan (detik).", nil,
		func() float64 { return cache.get(errs).OldestPendingSeconds })
}

type queueCache struct {
	mu   sync.Mutex
	src  QueueSource
	ttl  time.Duration
	at   time.Time
	snap QueueSnapshot
}

func (c *queueCache) get(errs *Counter) QueueSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.at.IsZero() && time.Since(c.at) < c.ttl {
		return c.snap
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	snap, err := c.src(ctx)
	// Kegagalan tetap dicache selama ttl supaya satu scrape yang gagal tidak
	// dihitung lima kali (satu per gauge).
	c.at = time.Now()
	if err != nil {
		errs.Inc()
		return c.snap
	}
	c.snap = snap
	return snap
}
