-- trace_id = X-Request-ID dari request enqueue, untuk korelasi log API <-> worker.
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS trace_id TEXT;

CREATE INDEX IF NOT EXISTS jobs_trace_idx
    ON jobs (trace_id)
    WHERE trace_id IS NOT NULL;
