# jobqueue

Antrean job terdistribusi di atas Postgres, plus dashboard untuk memantau isinya.
Klaim job memakai `FOR UPDATE SKIP LOCKED`: banyak worker bisa jalan paralel tanpa
saling menunggu dan tanpa pernah mengambil job yang sama.

![Dashboard meja dispatch](docs/dashboard.png)

```
cmd/api      HTTP API + stream SSE
cmd/worker   worker pool (heartbeat lease, retry, graceful shutdown)
cmd/migrate  runner migrasi SQL (embedded)
internal/store   semua SQL: claim, complete, fail, lease, stats
internal/worker  pool, registry handler, backoff
internal/api     enqueue, inspeksi, stream, /metrics
internal/auth    API key Bearer untuk /v1 (constant-time compare)
internal/handlers handler builtin (echo, always_fail) + cara menambah kind
internal/metrics exporter Prometheus kecil (counter, histogram, rate, gauge)
internal/e2e     test end-to-end (API HTTP + worker + Postgres, DB khusus)
deploy           scrape config Prometheus
docs             architecture.md (diagram + urutan kejadian)
Dockerfile       image multi-stage untuk api, worker, dan migrate
web              dashboard Next.js (App Router) + SSE proxy
```

## Menjalankan

Seluruh backend dalam container, satu perintah:

```bash
make up                          # postgres + migrate + api + worker + prometheus
make web-install && make web-dev # dashboard :3000 (sekali install)
```

Atau api + worker di host supaya bisa diubah tanpa rebuild image:

```bash
make infra      # postgres + prometheus saja
make migrate    # migrasi lewat Go di host
make run        # api :8080 + worker :9091
```

Pilih salah satu — keduanya memakai port 8080/9091 yang sama.

### Image

`Dockerfile` dua tahap: `golang:1.23-alpine` membangun tiga binary statis
(`api`, `worker`, `migrate`), lalu `alpine` minimal berisi ketiganya dan jalan
sebagai user non-root (uid 10001). Satu image dipakai semua service, `command:`
di compose yang memilih binary. `migrate` adalah service one-shot; api dan
worker menunggu `condition: service_completed_successfully`, dan Prometheus baru
start setelah healthcheck keduanya lolos.

Kirim job (bila `API_KEYS` di-set, sertakan Bearer token — lihat Autentikasi):

```bash
curl -X POST localhost:8080/v1/jobs \
  -H "Authorization: Bearer <token>" \
  -d '{"kind":"echo","payload":{"message":"halo"},"priority":2}'
```

Handler terdaftar di `internal/handlers` (`echo`, `always_fail` sebagai contoh);
`cmd/worker` hanya merangkai registry itu ke pool.

## Autentikasi & trace ID

Semua endpoint `/v1/*` (termasuk SSE) dilindungi API key bila env `API_KEYS`
di-set, formatnya `token=identitas,token2=identitas2`:

```bash
API_KEYS="jq_prod_abc=payment-svc,jq_prod_def=notify-svc" make up
curl -H "Authorization: Bearer jq_prod_abc" localhost:8080/v1/stats
```

Tanpa header / token salah -> `401` dengan `WWW-Authenticate: Bearer`.
Token diverifikasi dengan constant-time comparison atas hash SHA-256, jadi
waktu perbandingan tidak membocorkan panjang token yang benar. `API_KEYS`
kosong berarti auth nonaktif — hanya untuk development, dan API mencetak
`WARN` keras saat start agar tidak diam-diam terbuka di production.
`/healthz` dan `/metrics` sengaja tetap publik: healthcheck tidak membawa
token, dan endpoint metrics diasumsikan hanya terjangkau dari jaringan
internal (Prometheus). Dashboard membawa tokennya di sisi server Next.js
(`API_KEY`), browser tidak pernah melihatnya.

Setiap request membawa `X-Request-ID` (dari client, atau dibuat chi bila
tidak ada). Nilai itu disimpan di kolom `jobs.trace_id` saat enqueue dan
muncul di log API (`request_id` + `client`) maupun log worker (`trace_id`),
jadi satu job bisa ditelusuri dari HTTP request sampai eksekusi terakhirnya.

## Cara kerja klaim

```sql
WITH picked AS (
    SELECT id FROM jobs
    WHERE run_at <= now()
      AND (status = 'pending' OR (status = 'running' AND lease_expires_at < now()))
    ORDER BY priority DESC, run_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT $1
), claimed AS (
    UPDATE jobs SET status='running', attempts = attempts + 1, ...
    FROM picked WHERE jobs.id = picked.id
    RETURNING ...
)
SELECT * FROM claimed ORDER BY priority DESC, run_at ASC, id ASC;
```

Keputusan yang membentuk desainnya:

- **At-least-once.** `attempts` dinaikkan saat klaim, bukan saat selesai, jadi worker
  yang mati di tengah handler tetap terhitung. Handler wajib idempoten.
- **Lease, bukan lock.** Job `running` yang lease-nya habis otomatis ikut terklaim
  worker lain. Tidak ada job menggantung saat proses mati.
- **Heartbeat.** Job panjang memperpanjang lease tiap `JOB_LEASE/3` supaya tidak
  direbut di tengah jalan.
- **Retry.** Error biasa -> pending dengan backoff eksponensial (cap 30 menit) sampai
  `max_attempts`. `worker.Permanent(err)` -> langsung `dead`, tanpa retry.
- **Graceful shutdown.** Setelah SIGTERM tidak ada klaim baru, job in-flight diberi
  waktu sampai `DRAIN_TIMEOUT`. Kalau lewat, `Run` mengembalikan error dan job
  di-reclaim lewat lease.
- **Urutan batch dijaga.** `UPDATE ... RETURNING` tidak menjamin urutan, jadi hasil
  klaim diurutkan ulang di `SELECT` terluar — worker mengeksekusi sesuai prioritas.

## Endpoint

| Method | Path            | Keterangan                                   |
| ------ | --------------- | -------------------------------------------- |
| POST   | `/v1/jobs`      | enqueue job (auth)                           |
| GET    | `/v1/jobs`      | daftar job (`?status=&limit=`) (auth)        |
| GET    | `/v1/jobs/{id}` | detail satu job (auth)                       |
| GET    | `/v1/stats`     | hitungan per status + tunggu terlama (auth)  |
| GET    | `/v1/stream`    | SSE `snapshot` tiap 1 detik (stats + job) (auth) |
| GET    | `/metrics`      | metrik Prometheus (`:8080`, panjang antrean) |
| GET    | `/healthz`      | cek koneksi database                         |

Dashboard membuka `/api/stream` di origin Next.js, yang mem-proxy ke API Go. Browser
tidak pernah bicara langsung ke port 8080, jadi tidak ada CORS dan API bisa tetap
internal.

## Metrik

Dua sumber, sesuai pembagian kerjanya:

- **API** (`:8080/metrics`) — isi tabel jobs saat scrape: `jobqueue_queue_length{status}`
  dan `jobqueue_oldest_pending_seconds`.
- **Worker** (`METRICS_ADDR`, default `:9091/metrics`) — yang hanya diketahui
  proses pekerja: `jobqueue_claim_duration_seconds` (histogram) dan
  `jobqueue_claim_duration_p99_seconds`, `jobqueue_job_duration_seconds`
  (histogram durasi eksekusi handler, bucket 10ms–60s) dan
  `jobqueue_job_duration_p99_seconds`, `jobqueue_jobs_claimed_total`,
  `jobqueue_jobs_completed_total`, `jobqueue_jobs_retries_total`,
  `jobqueue_jobs_dead_total`, `jobqueue_claim_errors_total`, serta
  `jobqueue_throughput_per_second` (rata-rata 60 detik terakhir).

```bash
curl -s localhost:9091/metrics | grep -E 'p99|retries|throughput'
```

Prometheus ikut naik lewat `make up` dan sudah dikonfigurasi di
`deploy/prometheus.yml`: scrape tiap 5 detik ke service compose `api:8080` dan
`worker:9091`. Buka <http://localhost:9090>, lalu cek **Status → Targets**:
keduanya harus `UP`. Kalau api/worker dijalankan di host (`make run`), ubah
target ke `host.docker.internal:8080` dan `:9091` plus `extra_hosts:
["host.docker.internal:host-gateway"]` di service Prometheus.

Query yang langsung berguna:

```promql
rate(jobqueue_jobs_completed_total[1m])                    # job selesai per detik
histogram_quantile(0.99, rate(jobqueue_claim_duration_seconds_bucket[5m]))
histogram_quantile(0.99, rate(jobqueue_job_duration_seconds_bucket[5m]))
rate(jobqueue_jobs_retries_total[5m])                      # retry per detik
jobqueue_queue_length{status="pending"}                    # panjang antrean
```

Dashboard menampilkan lima angka ini di strip bawah penghitung (throughput,
p99 klaim, p99 durasi job, retry, panjang antrean). Angkanya dibaca lewat `/api/metrics` di
Next.js — proxy ke `METRICS_BASE_URL` — jadi browser tidak perlu tahu port worker.
Kalau worker tidak jalan, strip menampilkan `—` dan sisa dashboard tetap hidup.

p99 dihitung dari bucket histogram dengan interpolasi linear, karena Prometheus
sendiri baru menghitung kuantil saat query. Untuk angka yang presisi, pakai
`histogram_quantile(0.99, rate(jobqueue_claim_duration_seconds_bucket[5m]))`.

## Konfigurasi

Lihat `.env.example`. Yang paling berpengaruh: `API_KEYS`, `WORKERS`, `CLAIM_BATCH_SIZE`,
`JOB_LEASE`, `DRAIN_TIMEOUT`, `BASE_BACKOFF`, `HEARTBEAT_INTERVAL`, `METRICS_ADDR`.
Dashboard memakai `API_BASE_URL` (`:8080`), `API_KEY` untuk token ke API Go saat auth aktif,
dan `METRICS_BASE_URL` (`:9091`), semuanya dibaca di sisi server Next.js.

## Menambah handler baru

Handler terdaftar secara **compile-time** (bukan plugin/config), supaya tipe
dan kontrak payload terperiksa compiler:

1. Tulis `HandlerFunc` di `internal/handlers` (atau package sendiri). Handler
   wajib idempoten — sistem menjamin at-least-once.
2. Kembalikan `worker.Permanent(err)` untuk error yang tidak akan membaik
   dengan retry (mis. payload tidak valid); error biasa akan di-retry dengan backoff.
3. Daftarkan di `RegisterBuiltins` dengan kind yang sesuai, enqueue dengan kind itu.

## Test

```bash
export TEST_DATABASE_URL=postgres://jobs:jobs@localhost:5432/jobs_test?sslmode=disable
make test-race
```

Test integrasi memakai database sungguhan dan melewati (skip) dirinya sendiri bila
`TEST_DATABASE_URL` kosong. Yang dicakup: 60 job diklaim 6 worker paralel tanpa
duplikat, reclaim setelah lease habis, retry sampai `dead`, permanent error, urutan
prioritas, perpanjangan lease, migrasi idempoten, isi event SSE, dan end-to-end
(`internal/e2e`: HTTP asli + auth 401 + trace ID tersimpan + worker menyelesaikan
job + `always_fail` berakhir `dead`, memakai database `<test>_e2e` terpisah).

`make test` / `make test-race` menjalankan package secara sekuensial (`-p 1`):
package store dan api berbagi `TEST_DATABASE_URL` yang sama dan saling
`TRUNCATE`, jadi binary antar-package tidak boleh berjalan paralel.

CI menjalankan `gofmt`, `go vet`, `go build`, `go test -race -p 1` (dengan service
Postgres), `tsc` dan `next build` untuk dashboard, smoke test seluruh stack
compose (api/worker sehat, Prometheus scrape UP, satu job diproses), lalu —
hanya di luar pull request — push image ke GitHub Container Registry
(`ghcr.io/<owner>/<repo>:latest`, tag git, dan `sha-<commit>`).

## Catatan

- Module path: `github.com/Shasangkawimba/Job-Queue` (sesuai lokasi repo).
- Skema: `internal/store/migrations/0001_jobs.sql`, lalu `0002_jobs_trace_id.sql`,
  ditambahkan lewat file baru berurutan (`0003_...`), bukan mengedit migrasi lama.
- Arsitektur dan urutan kejadian klaim/complete/fail: `docs/architecture.md`.

## Catatan produksi / HA

- **Database:** desainnya mengasumsikan satu Postgres terkelola (Cloud SQL, RDS,
  Neon, dll) dengan failover bawaan provider. Untuk banyak instance
  api/worker, tambahkan PgBouncer (mode transaction pooling) di depan Postgres
  dan naikkan `DB_MAX_CONNS` per instance sesuai jatah koneksi.
- **API:** set `API_KEYS` dari secret manager dan rotasi berkala; jangan
  jalankan production dengan `API_KEYS` kosong. `/metrics` dan `/healthz`
  diasumsikan hanya terjangkau dari jaringan internal — jangan expose ke publik.
- **Worker:** bisa diskalakan horizontal (tambah replica); klaim atomik dan
  lease membuat banyak worker aman tanpa leader election.
- **Image:** ambil dari GHCR yang di-push CI, atau build sendiri dengan
  `docker build -t jobqueue:local .` — image yang sama untuk api, worker, migrate.
