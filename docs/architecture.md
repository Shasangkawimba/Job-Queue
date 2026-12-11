# Arsitektur

jobqueue adalah antrean job di atas satu tabel Postgres (`jobs`). Tidak ada
message broker dan tidak ada leader election: database adalah satu-satunya
koordinator, dan `FOR UPDATE SKIP LOCKED` membuat banyak worker aman berjalan
paralel.

## Komponen

```mermaid
flowchart LR
    Client["Client<br/>(Bearer API key)"] -->|"POST /v1/jobs"| API["API<br/>cmd/api :8080"]
    Client -->|"GET /v1/jobs, /stats, SSE"| API
    API -->|"INSERT jobs (pending, trace_id)"| PG[("Postgres<br/>jobs")]
    W1["Worker 1<br/>cmd/worker :9091/metrics"] -->|"claim batch<br/>SKIP LOCKED"| PG
    W2["Worker N"] -->|"claim batch"| PG
    W1 -->|"heartbeat: perpanjang lease"| PG
    W1 -->|"complete / fail+backoff"| PG
    API -->|"queue gauges saat scrape"| PG
    Prom["Prometheus"] -->|"scrape /metrics"| API
    Prom -->|"scrape /metrics"| W1
    Dash["Dashboard Next.js :3000<br/>(browser)"] -->|"SSE + metrics<br/>same-origin"| Next["Next.js server<br/>route handlers<br/>(API_KEY di sini)"]
    Next -->|"proxy /v1/stream"| API
    Next -->|"proxy /metrics"| W1
```

Pembagian tanggung jawab sengaja mengikuti siapa yang mengetahui apa:

- **API** hanya tahu isi tabel. Gauge panjang antrean dihitung dari database
  saat Prometheus scrape, bukan dari counter dalam memori — jadi tetap benar
  walau API restart atau ada banyak replica.
- **Worker** mengekspor metrik yang hanya diketahui proses pekerja: durasi
  klaim, durasi eksekusi job (histogram), completed/retry/dead, throughput.
  Karena itu worker membuka port metrics-nya sendiri (`METRICS_ADDR`).
- **Store** adalah satu-satunya package yang berisi SQL. API dan worker tidak
  menulis query sendiri.

## Urutan kejadian sebuah job

```mermaid
sequenceDiagram
    participant C as Client
    participant API as API
    participant DB as Postgres
    participant W as Worker

    C->>API: POST /v1/jobs (Bearer, X-Request-ID)
    API->>DB: INSERT status=pending, trace_id=request_id
    API-->>C: 201 + job (trace_id ikut)
    loop polling tiap POLL_INTERVAL
        W->>DB: ClaimBatch (CTE, SKIP LOCKED)
        DB-->>W: N job (status=running, attempts+1, lease)
    end
    W->>W: jalankan handler (idempoten)
    par heartbeat tiap LEASE/3
        W->>DB: ExtendLease
    end
    alt sukses
        W->>DB: Complete (status=done)
    else error biasa & attempts < max
        W->>DB: Fail -> pending, run_at = now + backoff eksponensial
    else error permanen / attempts habis
        W->>DB: Fail -> dead
    end
```

Keputusan yang membentuk urutan itu:

- **`attempts` naik saat klaim**, bukan saat selesai, jadi worker yang mati di
  tengah handler tetap terhitung percobaannya.
- **Lease, bukan lock.** Job `running` yang lease-nya habis ikut terpilih
  klaim berikutnya — tidak ada job menggantung setelah proses mati.
- **At-least-once.** Worker bisa crash setelah handler sukses tapi sebelum
  `Complete`, maka job yang sama bisa dikirim ulang. Handler wajib idempoten.
- **Korelasi log.** `X-Request-ID` request enqueue disimpan sebagai
  `jobs.trace_id`, lalu muncul di log API (`request_id`, `client`) dan di
  setiap log eksekusi worker (`trace_id` + `job_id` + `attempt`).

## Autentikasi

`/v1/*` dilindungi API key Bearer (`API_KEYS` = `token=identitas,...`),
diverifikasi constant-time atas hash SHA-256. `/healthz` dan `/metrics`
publik dengan asumsi jaringan internal. Token dashboard hanya hidup di
server Next.js (`API_KEY`); browser tidak pernah memegangnya.

## Skalabilitas & HA

Worker bisa ditambah horizontal tanpa koordinasi tambahan — klaim atomik dan
lease yang menangani keamanan. Titik tunggalnya adalah Postgres itu sendiri:
di production gunakan Postgres terkelola dengan failover, dan PgBouncer bila
jumlah replica membuat koneksi (`DB_MAX_CONNS` per proses) membengkak.
