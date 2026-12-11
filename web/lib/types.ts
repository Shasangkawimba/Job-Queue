export type JobStatus = "pending" | "running" | "done" | "dead";

export interface Job {
  id: number;
  queue: string;
  kind: string;
  payload: unknown;
  status: JobStatus;
  priority: number;
  attempts: number;
  max_attempts: number;
  last_error?: string | null;
  run_at: string;
  locked_by?: string | null;
  lease_expires_at?: string | null;
  created_at: string;
  updated_at: string;
  finished_at?: string | null;
  trace_id?: string | null;
}

export interface Stats {
  pending: number;
  running: number;
  done: number;
  dead: number;
  oldest_pending_at?: string | null;
  oldest_pending_age_seconds?: number | null;
}

export interface Snapshot {
  stats: Stats;
  jobs: Job[];
  server_time: string;
}

export type ConnectionState = "connecting" | "live" | "reconnecting" | "offline";

/** Ringkasan /metrics worker; bernilai null bila worker tidak menjawab. */
export interface LiveMetrics {
  available: boolean;
  throughput_per_second?: number | null;
  claim_p99_seconds?: number | null;
  job_duration_p99_seconds?: number | null;
  retries_total?: number | null;
  pending?: number | null;
}
