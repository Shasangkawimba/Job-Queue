CREATE TABLE IF NOT EXISTS jobs (
    id               BIGSERIAL PRIMARY KEY,
    queue            TEXT        NOT NULL DEFAULT 'default',
    kind             TEXT        NOT NULL,
    payload          JSONB       NOT NULL DEFAULT '{}'::jsonb,
    -- pending  : menunggu dijalankan (run_at menentukan kapan)
    -- running  : sedang dikerjakan worker, dilindungi lease
    -- done     : selesai sukses
    -- dead     : gagal permanen / attempt habis
    status           TEXT        NOT NULL DEFAULT 'pending',
    priority         INTEGER     NOT NULL DEFAULT 0,
    run_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts         INTEGER     NOT NULL DEFAULT 0,
    max_attempts     INTEGER     NOT NULL DEFAULT 5,
    locked_by        TEXT,
    locked_at        TIMESTAMPTZ,
    lease_expires_at TIMESTAMPTZ,
    last_error       TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at      TIMESTAMPTZ,
    CONSTRAINT jobs_status_check CHECK (status IN ('pending', 'running', 'done', 'dead')),
    CONSTRAINT jobs_attempts_check CHECK (attempts >= 0 AND max_attempts >= 1)
);

-- Query claim mengurutkan priority DESC, run_at ASC lalu memfilter status/run_at.
-- Partial index supaya baris done/dead tidak ikut membesar di index.
CREATE INDEX IF NOT EXISTS jobs_claim_idx
    ON jobs (queue, priority DESC, run_at ASC, id ASC)
    WHERE status IN ('pending', 'running');

-- Untuk sweep lease yang kedaluwarsa dan observability.
CREATE INDEX IF NOT EXISTS jobs_lease_idx
    ON jobs (lease_expires_at)
    WHERE status = 'running';

CREATE INDEX IF NOT EXISTS jobs_status_created_idx
    ON jobs (status, created_at DESC);
