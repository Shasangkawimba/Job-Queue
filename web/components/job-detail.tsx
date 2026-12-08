"use client";

import { clock, duration, prettyPayload, shortID } from "@/lib/format";
import type { Job } from "@/lib/types";
import { StatusMark } from "@/components/status";

interface Props {
  job: Job | null;
  onClose: () => void;
}

export default function JobDetail({ job, onClose }: Props) {
  if (!job) {
    return (
      <aside className="detail" aria-label="Detail job">
        <p className="detail-idle">
          Pilih satu baris untuk melihat payload, percobaan, dan error terakhirnya.
        </p>
      </aside>
    );
  }

  const runSeconds =
    job.finished_at != null
      ? (new Date(job.finished_at).getTime() - new Date(job.run_at).getTime()) / 1000
      : null;

  return (
    <aside className="detail" aria-label={`Detail job ${job.id}`}>
      <header className="detail-head">
        <div>
          <h2 className="detail-title mono">{shortID(job.id)}</h2>
          <p className="detail-kind">{job.kind}</p>
        </div>
        <button type="button" className="detail-close" onClick={onClose} aria-label="Tutup detail">
          Tutup
        </button>
      </header>

      <div className="detail-status">
        <StatusMark status={job.status} />
        <span className="muted mono">
          {job.attempts}/{job.max_attempts} percobaan
        </span>
      </div>

      <dl className="facts">
        <div>
          <dt>Antrean</dt>
          <dd className="mono">{job.queue}</dd>
        </div>
        <div>
          <dt>Prioritas</dt>
          <dd className="mono">{job.priority}</dd>
        </div>
        <div>
          <dt>Dibuat</dt>
          <dd className="mono">{clock(job.created_at)}</dd>
        </div>
        <div>
          <dt>Dijadwalkan</dt>
          <dd className="mono">{clock(job.run_at)}</dd>
        </div>
        <div>
          <dt>Diproses oleh</dt>
          <dd className="mono">{job.locked_by ?? "—"}</dd>
        </div>
        <div>
          <dt>Durasi</dt>
          <dd className="mono">{duration(runSeconds)}</dd>
        </div>
      </dl>

      {job.last_error ? (
        <section className="detail-block">
          <h3 className="block-title">Error terakhir</h3>
          <p className="error-text">{job.last_error}</p>
        </section>
      ) : null}

      <section className="detail-block">
        <h3 className="block-title">Payload</h3>
        <pre className="payload mono">{prettyPayload(job.payload)}</pre>
      </section>
    </aside>
  );
}
