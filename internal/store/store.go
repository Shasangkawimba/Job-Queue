// Package store adalah satu-satunya tempat query SQL hidup.
//
// Semantik yang dipakai adalah at-least-once: job bisa dijalankan lebih dari
// sekali (mis. worker mati setelah handler sukses tapi sebelum Complete),
// jadi handler wajib idempoten.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound dikembalikan bila job dengan id tertentu tidak ada.
var ErrNotFound = errors.New("job not found")

const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusDead    = "dead"
)

// Job adalah representasi satu baris tabel jobs.
type Job struct {
	ID             int64           `json:"id"`
	Queue          string          `json:"queue"`
	Kind           string          `json:"kind"`
	Payload        json.RawMessage `json:"payload"`
	Status         string          `json:"status"`
	Priority       int             `json:"priority"`
	Attempts       int             `json:"attempts"`
	MaxAttempts    int             `json:"max_attempts"`
	LastError      *string         `json:"last_error,omitempty"`
	RunAt          time.Time       `json:"run_at"`
	LockedBy       *string         `json:"locked_by,omitempty"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
	// TraceID adalah X-Request-ID dari request yang meng-enqueue job ini.
	// Disimpan agar log API dan log worker untuk satu job bisa dihubungkan.
	TraceID *string `json:"trace_id,omitempty"`
}

// EnqueueInput adalah parameter untuk membuat job baru.
type EnqueueInput struct {
	Queue       string
	Kind        string
	Payload     json.RawMessage
	Priority    int
	RunAt       *time.Time
	MaxAttempts int
	TraceID     string
}

// Store membungkus pgx pool.
type Store struct {
	db *pgxpool.Pool
}

// Open membuat pool dan memastikan koneksi benar-benar hidup.
func Open(ctx context.Context, dsn string, maxConns int32) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = maxConns
	}
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return &Store{db: pool}, nil
}

// Close menutup semua koneksi di pool.
func (s *Store) Close() { s.db.Close() }

// Pool mengekspos pool untuk migrasi/health check.
func (s *Store) Pool() *pgxpool.Pool { return s.db }

const enqueueSQL = `
INSERT INTO jobs (queue, kind, payload, priority, run_at, max_attempts, trace_id)
VALUES ($1, $2, $3, $4, COALESCE($5::timestamptz, now()), $6, NULLIF($7, ''))
RETURNING id, queue, kind, payload, status, priority, attempts, max_attempts, run_at, created_at, updated_at, trace_id`

// Enqueue menyisipkan satu job dan mengembalikan baris hasilnya.
func (s *Store) Enqueue(ctx context.Context, in EnqueueInput) (Job, error) {
	if in.Kind == "" {
		return Job{}, errors.New("kind wajib diisi")
	}
	if in.Queue == "" {
		in.Queue = "default"
	}
	if len(in.Payload) == 0 {
		in.Payload = json.RawMessage(`{}`)
	}
	if in.MaxAttempts <= 0 {
		in.MaxAttempts = 5
	}

	var job Job
	var payload []byte
	err := s.db.QueryRow(ctx, enqueueSQL,
		in.Queue, in.Kind, in.Payload, in.Priority, in.RunAt, in.MaxAttempts, in.TraceID,
	).Scan(
		&job.ID, &job.Queue, &job.Kind, &payload, &job.Status, &job.Priority,
		&job.Attempts, &job.MaxAttempts, &job.RunAt, &job.CreatedAt, &job.UpdatedAt, &job.TraceID,
	)
	if err != nil {
		return Job{}, fmt.Errorf("enqueue: %w", err)
	}
	job.Payload = payload
	return job, nil
}

// claimSQL adalah inti dari sistem ini.
//
// Satu statement mengambil N job "siap" dan langsung mengklaimnya:
//   - FOR UPDATE SKIP LOCKED membuat worker paralel tidak saling menunggu
//     dan tidak pernah mendapat baris yang sama.
//   - Baris 'running' ikut diambil bila lease-nya sudah habis, jadi worker
//     yang mati tidak membuat job menggantung selamanya.
//   - attempts dinaikkan saat klaim, sehingga hitungan tetap benar walau
//     worker crash di tengah handler.
//
// Perhatikan bagian akhir: UPDATE ... RETURNING tidak menjamin urutan hasil,
// padahal worker mengeksekusi batch sesuai urutan slice. Karena itu hasil
// klaim diurutkan ulang di SELECT terluar.
const claimSQL = `
WITH picked AS (
    SELECT id
    FROM jobs
    WHERE run_at <= now()
      AND (status = 'pending' OR (status = 'running' AND lease_expires_at < now()))
    ORDER BY priority DESC, run_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT $1
),
claimed AS (
    UPDATE jobs AS j
    SET status           = 'running',
        attempts         = j.attempts + 1,
        locked_by        = $2,
        locked_at        = now(),
        lease_expires_at = now() + make_interval(secs => $3),
        updated_at       = now()
    FROM picked
    WHERE j.id = picked.id
    RETURNING j.id, j.queue, j.kind, j.payload, j.status, j.priority,
              j.attempts, j.max_attempts, j.run_at, j.locked_by,
              j.lease_expires_at, j.created_at, j.updated_at, j.trace_id
)
SELECT id, queue, kind, payload, status, priority, attempts, max_attempts,
       run_at, locked_by, lease_expires_at, created_at, updated_at, trace_id
FROM claimed
ORDER BY priority DESC, run_at ASC, id ASC`

// ClaimBatch mengklaim sampai limit job dan memperpanjang lease selama
// leaseDuration. Bila tidak ada job siap, hasilnya slice kosong.
func (s *Store) ClaimBatch(ctx context.Context, workerID string, limit int, leaseDuration time.Duration) ([]Job, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, claimSQL, limit, workerID, leaseDuration.Seconds())
	if err != nil {
		return nil, fmt.Errorf("claim batch: %w", err)
	}
	defer rows.Close()

	jobs := make([]Job, 0, limit)
	for rows.Next() {
		var job Job
		var payload []byte
		if err := rows.Scan(
			&job.ID, &job.Queue, &job.Kind, &payload, &job.Status, &job.Priority,
			&job.Attempts, &job.MaxAttempts, &job.RunAt, &job.LockedBy,
			&job.LeaseExpiresAt, &job.CreatedAt, &job.UpdatedAt, &job.TraceID,
		); err != nil {
			return nil, fmt.Errorf("scan claimed job: %w", err)
		}
		job.Payload = payload
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("claim batch rows: %w", err)
	}
	return jobs, nil
}

const completeSQL = `
UPDATE jobs
SET status           = 'done',
    locked_by        = NULL,
    lease_expires_at = NULL,
    last_error       = NULL,
    finished_at      = now(),
    updated_at       = now()
WHERE id = $1 AND status = 'running'`

// Complete menandai job selesai. Aman dipanggil dua kali (idempoten).
func (s *Store) Complete(ctx context.Context, id int64) error {
	if _, err := s.db.Exec(ctx, completeSQL, id); err != nil {
		return fmt.Errorf("complete job %d: %w", id, err)
	}
	return nil
}

const failSQL = `
UPDATE jobs
SET status           = $2,
    locked_by        = NULL,
    lease_expires_at = NULL,
    last_error       = $3,
    run_at           = $4,
    finished_at      = $5,
    updated_at       = now()
WHERE id = $1 AND status = 'running'`

// FailResult menjelaskan apa yang terjadi pada job setelah gagal.
type FailResult struct {
	Status  string     // pending (akan retry) atau dead
	RetryAt *time.Time // terisi bila akan retry
}

// Fail mengembalikan job ke antrean dengan backoff, atau menandainya dead
// bila attempts sudah habis / errornya permanen.
func (s *Store) Fail(ctx context.Context, job Job, cause error, permanent bool, baseBackoff time.Duration) (FailResult, error) {
	msg := "unknown error"
	if cause != nil {
		msg = cause.Error()
	}
	if len(msg) > 2000 {
		msg = msg[:2000]
	}

	res := FailResult{Status: StatusPending}
	var runAt time.Time
	var finishedAt *time.Time

	switch {
	case permanent:
		res.Status = StatusDead
		runAt = job.RunAt
		now := time.Now().UTC()
		finishedAt = &now
	case job.Attempts >= job.MaxAttempts:
		res.Status = StatusDead
		runAt = job.RunAt
		now := time.Now().UTC()
		finishedAt = &now
	default:
		retryAt := time.Now().UTC().Add(Backoff(job.Attempts, baseBackoff))
		runAt = retryAt
		res.RetryAt = &retryAt
	}

	if _, err := s.db.Exec(ctx, failSQL, job.ID, res.Status, msg, runAt, finishedAt); err != nil {
		return FailResult{}, fmt.Errorf("fail job %d: %w", job.ID, err)
	}
	return res, nil
}

const extendLeaseSQL = `
UPDATE jobs
SET lease_expires_at = now() + make_interval(secs => $2),
    updated_at       = now()
WHERE id = $1 AND status = 'running'`

// ExtendLease memperpanjang lease job yang sedang berjalan (heartbeat),
// supaya job panjang tidak direbut worker lain.
func (s *Store) ExtendLease(ctx context.Context, id int64, leaseDuration time.Duration) error {
	if _, err := s.db.Exec(ctx, extendLeaseSQL, id, leaseDuration.Seconds()); err != nil {
		return fmt.Errorf("extend lease %d: %w", id, err)
	}
	return nil
}

const jobColumns = `id, queue, kind, payload, status, priority, attempts, max_attempts,
    last_error, run_at, locked_by, lease_expires_at, created_at, updated_at, finished_at, trace_id`

func scanJob(row pgx.Row) (Job, error) {
	var job Job
	var payload []byte
	err := row.Scan(
		&job.ID, &job.Queue, &job.Kind, &payload, &job.Status, &job.Priority,
		&job.Attempts, &job.MaxAttempts, &job.LastError, &job.RunAt, &job.LockedBy,
		&job.LeaseExpiresAt, &job.CreatedAt, &job.UpdatedAt, &job.FinishedAt, &job.TraceID,
	)
	if err != nil {
		return Job{}, err
	}
	job.Payload = payload
	return job, nil
}

// Get mengambil satu job berdasarkan id.
func (s *Store) Get(ctx context.Context, id int64) (Job, error) {
	job, err := scanJob(s.db.QueryRow(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, fmt.Errorf("get job %d: %w", id, err)
	}
	return job, nil
}

// List mengambil job terbaru, opsional difilter status.
func (s *Store) List(ctx context.Context, status string, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows pgx.Rows
		err  error
	)
	if status == "" {
		rows, err = s.db.Query(ctx, `SELECT `+jobColumns+` FROM jobs ORDER BY id DESC LIMIT $1`, limit)
	} else {
		rows, err = s.db.Query(ctx, `SELECT `+jobColumns+` FROM jobs WHERE status = $1 ORDER BY id DESC LIMIT $2`, status, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]Job, 0, limit)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// StatsSnapshot adalah ringkasan isi antrean untuk dashboard.
type StatsSnapshot struct {
	Pending          int64      `json:"pending"`
	Running          int64      `json:"running"`
	Done             int64      `json:"done"`
	Dead             int64      `json:"dead"`
	OldestPendingAt  *time.Time `json:"oldest_pending_at,omitempty"`
	OldestPendingAge *float64   `json:"oldest_pending_age_seconds,omitempty"`
}

// Stats menghitung jumlah job per status dalam satu query.
//
// "Paling lama menunggu" hanya menghitung job yang sudah siap dijalankan
// (run_at <= now()). Job yang sedang backoff punya run_at di masa depan, dan
// kalau ikut dihitung hasilnya negatif.
func (s *Store) Stats(ctx context.Context) (StatsSnapshot, error) {
	const q = `
SELECT
    count(*) FILTER (WHERE status = 'pending')                                AS pending,
    count(*) FILTER (WHERE status = 'running')                                AS running,
    count(*) FILTER (WHERE status = 'done')                                   AS done,
    count(*) FILTER (WHERE status = 'dead')                                   AS dead,
    min(run_at) FILTER (WHERE status = 'pending' AND run_at <= now())          AS oldest_pending_at,
    extract(epoch FROM now() - min(run_at) FILTER (WHERE status = 'pending' AND run_at <= now()))
                                                                              AS oldest_pending_age
FROM jobs`

	var (
		st  StatsSnapshot
		age *float64
		old *time.Time
	)
	if err := s.db.QueryRow(ctx, q).Scan(&st.Pending, &st.Running, &st.Done, &st.Dead, &old, &age); err != nil {
		return StatsSnapshot{}, fmt.Errorf("stats: %w", err)
	}
	st.OldestPendingAt = old
	st.OldestPendingAge = age
	return st, nil
}

// Backoff menghitung exponential backoff dengan cap 30 menit.
func Backoff(attempts int, base time.Duration) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if attempts < 1 {
		attempts = 1
	}
	shift := min(attempts-1, 8)
	d := base * time.Duration(1<<uint(shift))
	if d > 30*time.Minute {
		d = 30 * time.Minute
	}
	return d
}
