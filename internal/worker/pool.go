// Package worker berisi worker pool, registry handler, dan loop klaim job.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

// HandlerFunc memproses satu job. Handler wajib idempoten karena sistem ini
// at-least-once: job yang sama bisa dikirim ulang setelah worker crash.
type HandlerFunc func(ctx context.Context, job store.Job) error

// PermanentError menandai error yang tidak akan berhasil walau di-retry
// (mis. payload tidak valid). Job langsung jadi 'dead' tanpa backoff.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent membungkus err sebagai PermanentError.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// Registry memetakan job kind ke handler.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]HandlerFunc
}

// NewRegistry membuat registry kosong.
func NewRegistry() *Registry {
	return &Registry{handlers: make(map[string]HandlerFunc)}
}

// Register mendaftarkan handler untuk satu kind. Mengembalikan error bila
// handler dobel atau kosong.
func (r *Registry) Register(kind string, h HandlerFunc) error {
	if kind == "" {
		return errors.New("kind wajib diisi")
	}
	if h == nil {
		return fmt.Errorf("handler untuk %q nil", kind)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.handlers[kind]; dup {
		return fmt.Errorf("handler untuk %q sudah terdaftar", kind)
	}
	r.handlers[kind] = h
	return nil
}

// Lookup mencari handler berdasarkan kind.
func (r *Registry) Lookup(kind string) (HandlerFunc, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[kind]
	return h, ok
}

// Config mengatur perilaku pool.
type Config struct {
	WorkerID       string        // identitas worker (hostname-pid), disimpan di locked_by
	Workers        int           // jumlah goroutine worker
	BatchSize      int           // jumlah job per klaim
	Lease          time.Duration // berapa lama job boleh berjalan sebelum dianggap mati
	PollInterval   time.Duration // jeda saat antrean kosong
	DrainTimeout   time.Duration // batas waktu menunggu job in-flight saat shutdown
	BaseBackoff    time.Duration // dasar exponential backoff untuk retry
	HeartbeatEvery time.Duration // interval perpanjangan lease (default Lease/3)
}

func (c *Config) withDefaults() {
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 5
	}
	if c.Lease <= 0 {
		c.Lease = 30 * time.Second
	}
	if c.PollInterval <= 0 {
		c.PollInterval = 500 * time.Millisecond
	}
	if c.DrainTimeout <= 0 {
		c.DrainTimeout = 30 * time.Second
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = 5 * time.Second
	}
	if c.HeartbeatEvery <= 0 {
		c.HeartbeatEvery = c.Lease / 3
	}
	if c.WorkerID == "" {
		c.WorkerID = "worker-unknown"
	}
}

// Observer menerima kejadian dari pool untuk dijadikan metrik. Boleh nil
// (mis. di test yang tidak peduli metrik). Implementasinya ada di package
// metrics, sehingga worker tidak bergantung pada library metrics apa pun.
type Observer interface {
	Claim(d time.Duration, count int, err error)
	Completed(d time.Duration)
	Retried(d time.Duration)
	Dead(d time.Duration)
}

// Pool menjalankan N goroutine yang mengklaim dan mengeksekusi job.
type Pool struct {
	cfg      Config
	store    *store.Store
	registry *Registry
	log      *slog.Logger
	obs      Observer
	wg       sync.WaitGroup
}

// New membuat pool baru.
func New(st *store.Store, reg *Registry, cfg Config, log *slog.Logger, obs Observer) *Pool {
	cfg.withDefaults()
	if log == nil {
		log = slog.Default()
	}
	return &Pool{cfg: cfg, store: st, registry: reg, log: log.With("component", "worker", "worker_id", cfg.WorkerID), obs: obs}
}

// Run menjalankan worker sampai ctx dibatalkan, lalu menunggu job in-flight
// selesai (graceful shutdown) maksimal DrainTimeout.
//
// Urutannya penting:
//  1. ctx dibatalkan -> tidak ada klaim job baru.
//  2. job yang sedang berjalan diberi waktu sampai DrainTimeout untuk selesai.
//  3. bila waktu habis, Run mengembalikan error; job yang belum selesai akan
//     diambil worker lain setelah lease-nya kedaluwarsa.
func (p *Pool) Run(ctx context.Context) error {
	pollCtx, stopPolling := context.WithCancel(ctx)
	defer stopPolling()

	p.log.Info("worker pool start", "workers", p.cfg.Workers, "batch", p.cfg.BatchSize,
		"lease", p.cfg.Lease, "poll", p.cfg.PollInterval)

	for i := 0; i < p.cfg.Workers; i++ {
		p.wg.Add(1)
		go func(n int) {
			defer p.wg.Done()
			p.loop(pollCtx, n)
		}(i)
	}

	<-ctx.Done()
	stopPolling()
	p.log.Info("shutdown terdeteksi, berhenti klaim job baru", "drain_timeout", p.cfg.DrainTimeout)

	drained := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(drained)
	}()

	select {
	case <-drained:
		p.log.Info("worker pool berhenti bersih")
		return nil
	case <-time.After(p.cfg.DrainTimeout):
		return fmt.Errorf("drain timeout %s: job in-flight akan di-reclaim setelah lease habis", p.cfg.DrainTimeout)
	}
}

func (p *Pool) loop(ctx context.Context, n int) {
	log := p.log.With("goroutine", n)
	for {
		if ctx.Err() != nil {
			return
		}

		claimStart := time.Now()
		jobs, err := p.store.ClaimBatch(ctx, p.cfg.WorkerID, p.cfg.BatchSize, p.cfg.Lease)
		// Error karena shutdown bukan kegagalan klaim, jadi tidak dihitung.
		if p.obs != nil && ctx.Err() == nil {
			p.obs.Claim(time.Since(claimStart), len(jobs), err)
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Error("gagal klaim job", "err", err)
			sleep(ctx, p.cfg.PollInterval)
			continue
		}

		if len(jobs) == 0 {
			sleep(ctx, p.cfg.PollInterval)
			continue
		}

		log.Debug("job diklaim", "count", len(jobs))
		for _, job := range jobs {
			if ctx.Err() != nil {
				// Job yang sudah diklaim tapi belum dijalankan tidak di-ack;
				// lease-nya habis lalu diklaim ulang. Lebih baik daripada
				// menjalankan kerja baru saat shutdown.
				return
			}
			p.execute(job, log)
		}
	}
}

// execute menjalankan satu job beserta heartbeat lease dan pencatatan hasil.
func (p *Pool) execute(job store.Job, log *slog.Logger) {
	log = log.With("job_id", job.ID, "kind", job.Kind, "attempt", job.Attempts)
	if job.TraceID != nil && *job.TraceID != "" {
		log = log.With("trace_id", *job.TraceID)
	}

	// Job in-flight tetap diberi kesempatan selesai saat shutdown (tidak ikut
	// batal bersama ctx), tapi tidak boleh hidup selamanya: batasnya lease.
	jobCtx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), p.cfg.Lease)
	defer cancel()

	stopHeartbeat := p.startHeartbeat(jobCtx, job.ID, log)
	start := time.Now()
	err := p.runHandler(jobCtx, job)
	stopHeartbeat()
	elapsed := time.Since(start)

	// Konteks untuk menulis hasil tidak boleh ikut batal, kalau tidak status
	// job tidak pernah tercatat.
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWrite()

	if err == nil {
		if err := p.store.Complete(writeCtx, job.ID); err != nil {
			log.Error("job sukses tapi gagal menandai done (akan di-reclaim)", "err", err, "durasi", elapsed)
			return
		}
		if p.obs != nil {
			p.obs.Completed(elapsed)
		}
		log.Info("job selesai", "durasi", elapsed)
		return
	}

	var perm *PermanentError
	permanent := errors.As(err, &perm)

	res, failErr := p.store.Fail(writeCtx, job, err, permanent, p.cfg.BaseBackoff)
	if failErr != nil {
		log.Error("gagal mencatat kegagalan job", "err", failErr, "cause", err)
		return
	}
	if res.Status == store.StatusDead {
		if p.obs != nil {
			p.obs.Dead(elapsed)
		}
		log.Error("job gagal permanen", "err", err, "durasi", elapsed)
		return
	}
	if p.obs != nil {
		p.obs.Retried(elapsed)
	}
	log.Warn("job gagal, akan di-retry", "err", err, "retry_at", res.RetryAt, "durasi", elapsed)
}

func (p *Pool) runHandler(ctx context.Context, job store.Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()

	h, ok := p.registry.Lookup(job.Kind)
	if !ok {
		return Permanent(fmt.Errorf("tidak ada handler terdaftar untuk kind %q", job.Kind))
	}
	return h(ctx, job)
}

// startHeartbeat memperpanjang lease selama job berjalan; fungsi yang
// dikembalikan harus dipanggil untuk menghentikannya.
func (p *Pool) startHeartbeat(ctx context.Context, jobID int64, log *slog.Logger) func() {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(p.cfg.HeartbeatEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				hbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				err := p.store.ExtendLease(hbCtx, jobID, p.cfg.Lease)
				cancel()
				if err != nil {
					log.Warn("gagal memperpanjang lease", "err", err)
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(done) })
	}
}

func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
