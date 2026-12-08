"use client";

import { ago, duration, shortID } from "@/lib/format";
import type { Job } from "@/lib/types";
import { StatusMark } from "@/components/status";

interface Props {
  jobs: Job[];
  selectedId: number | null;
  now: number;
  onSelect: (id: number) => void;
}

export default function JobsTable({ jobs, selectedId, now, onSelect }: Props) {
  if (jobs.length === 0) {
    return (
      <div className="empty">
        <p className="empty-line">Tidak ada job yang cocok dengan filter ini.</p>
        <p className="empty-hint">
          Kirim satu lewat <code>POST /v1/jobs</code> dengan body{" "}
          <code>{`{"kind":"echo","payload":{"message":"halo"}}`}</code>
        </p>
      </div>
    );
  }

  return (
    <table className="jobs">
      <thead>
        <tr>
          <th scope="col" className="col-id">Job</th>
          <th scope="col">Jenis</th>
          <th scope="col">Status</th>
          <th scope="col" className="col-num">Percobaan</th>
          <th scope="col" className="col-num col-prio">Prioritas</th>
          <th scope="col" className="col-num">Umur</th>
        </tr>
      </thead>
      <tbody>
        {jobs.map((job) => {
          const selected = job.id === selectedId;
          return (
            <tr
              key={job.id}
              className="job-row"
              data-status={job.status}
              data-selected={selected ? "true" : "false"}
              tabIndex={0}
              aria-selected={selected}
              onClick={() => onSelect(job.id)}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  onSelect(job.id);
                }
              }}
            >
              <td className="col-id mono">{shortID(job.id)}</td>
              <td className="col-kind">
                <span className="kind">{job.kind}</span>
                {job.status === "dead" && job.last_error ? (
                  <span className="kind-error" title={job.last_error}>
                    {job.last_error}
                  </span>
                ) : null}
              </td>
              <td>
                <StatusMark status={job.status} />
              </td>
              <td className="col-num mono">
                {job.attempts}
                <span className="muted">/{job.max_attempts}</span>
              </td>
              <td className="col-num mono col-prio">{job.priority}</td>
              <td className="col-num mono">
                {job.status === "done" || job.status === "dead"
                  ? duration(
                      job.finished_at
                        ? (new Date(job.finished_at).getTime() - new Date(job.run_at).getTime()) / 1000
                        : null
                    )
                  : ago(job.run_at, now)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
