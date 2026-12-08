import type { JobStatus } from "@/lib/types";

const labels: Record<JobStatus, string> = {
  pending: "menunggu",
  running: "jalan",
  done: "selesai",
  dead: "gagal",
};

export function statusLabel(status: JobStatus | "all"): string {
  return status === "all" ? "semua" : labels[status];
}

export function StatusMark({ status }: { status: JobStatus }) {
  return (
    <span className="status" data-status={status}>
      <span className="status-dot" aria-hidden="true" />
      {labels[status]}
    </span>
  );
}
