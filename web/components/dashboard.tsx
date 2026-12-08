"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import JobDetail from "@/components/job-detail";
import JobsTable from "@/components/jobs-table";
import MetricsStrip from "@/components/metrics-strip";
import Throughput, { type Bin } from "@/components/throughput";
import { statusLabel } from "@/components/status";
import { clock, count, duration } from "@/lib/format";
import type { ConnectionState, Job, JobStatus, Snapshot, Stats } from "@/lib/types";

const BINS = 60;
const FILTERS: Array<"all" | JobStatus> = ["all", "pending", "running", "done", "dead"];

const connCopy: Record<ConnectionState, string> = {
  connecting: "menyambung",
  live: "langsung",
  reconnecting: "menyambung ulang",
  offline: "terputus",
};

const emptyBins: Bin[] = Array.from({ length: BINS }, () => ({ done: 0, dead: 0 }));

export default function Dashboard() {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [conn, setConn] = useState<ConnectionState>("connecting");
  const [bins, setBins] = useState<Bin[]>(emptyBins);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [selectedJob, setSelectedJob] = useState<Job | null>(null);
  const [filter, setFilter] = useState<"all" | JobStatus>("all");
  const [query, setQuery] = useState("");
  const [now, setNow] = useState(() => Date.now());

  const previousStats = useRef<Stats | null>(null);
  const failures = useRef(0);
  const searchRef = useRef<HTMLInputElement>(null);

  // Satu koneksi SSE untuk seluruh halaman.
  useEffect(() => {
    const source = new EventSource("/api/stream?interval=1000");

    source.addEventListener("open", () => {
      failures.current = 0;
      setConn("live");
    });

    source.addEventListener("snapshot", (event) => {
      failures.current = 0;
      setConn("live");

      const next = JSON.parse((event as MessageEvent<string>).data) as Snapshot;
      setSnapshot(next);

      const prev = previousStats.current;
      if (prev) {
        setBins((current) => [
          ...current.slice(1),
          {
            done: Math.max(0, next.stats.done - prev.done),
            dead: Math.max(0, next.stats.dead - prev.dead),
          },
        ]);
      }
      previousStats.current = next.stats;
    });

    source.addEventListener("error", () => {
      failures.current += 1;
      setConn(failures.current > 4 ? "offline" : "reconnecting");
    });

    return () => source.close();
  }, []);

  // Jam lokal untuk umur job, tetap jalan walau stream putus.
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  // Simpan job terakhir yang dipilih supaya detail tidak berkedip saat
  // snapshot berikutnya belum memuat baris itu lagi.
  useEffect(() => {
    if (selectedId == null) {
      setSelectedJob(null);
      return;
    }
    const found = snapshot?.jobs.find((job) => job.id === selectedId);
    if (found) setSelectedJob(found);
  }, [snapshot, selectedId]);

  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      const target = event.target as HTMLElement | null;
      const typing = target?.tagName === "INPUT" || target?.tagName === "TEXTAREA";
      if (event.key === "/" && !typing) {
        event.preventDefault();
        searchRef.current?.focus();
      }
      if (event.key === "Escape") {
        if (typing) (target as HTMLInputElement).blur();
        setSelectedId(null);
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const jobs = snapshot?.jobs ?? [];

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return jobs.filter((job) => {
      if (filter !== "all" && job.status !== filter) return false;
      if (!q) return true;
      return (
        job.kind.toLowerCase().includes(q) ||
        String(job.id).includes(q) ||
        job.queue.toLowerCase().includes(q) ||
        (job.last_error ?? "").toLowerCase().includes(q)
      );
    });
  }, [jobs, filter, query]);

  const stats = snapshot?.stats;
  const oldest = stats?.oldest_pending_age_seconds ?? null;

  return (
    <main className="app">
      <header className="topbar">
        <div className="brand">
          <h1 className="brand-name">Meja dispatch</h1>
          <p className="brand-sub">Antrean job, satu layar.</p>
        </div>

        <p className="live" data-state={conn} aria-live="polite">
          <span className="live-dot" aria-hidden="true" />
          <span className="live-word">{connCopy[conn]}</span>
          <span className="live-meta mono">
            {snapshot ? `update ${clock(snapshot.server_time)}` : "menunggu data"}
          </span>
        </p>
      </header>

      {conn === "offline" ? (
        <p className="offline">
          Stream terputus. Yang tampil adalah data terakhir
          {snapshot ? ` pukul ${clock(snapshot.server_time)}` : ""}. Mencoba menyambung lagi.
        </p>
      ) : null}

      <section className="counters" aria-label="Ringkasan antrean">
        <Cell label="menunggu" value={stats?.pending} tone="pending" />
        <Cell label="sedang jalan" value={stats?.running} tone="running" />
        <Cell label="selesai" value={stats?.done} tone="done" />
        <Cell label="gagal permanen" value={stats?.dead} tone="dead" />
        <div className="counter-wait">
          <span className="counter-label">paling lama menunggu</span>
          <span className="counter-wait-value mono">
            {oldest == null ? "tidak ada" : duration(oldest)}
          </span>
        </div>
      </section>

      <MetricsStrip />

      <Throughput bins={bins} />

      <div className="toolbar">
        <div className="filters" role="tablist" aria-label="Filter status">
          {FILTERS.map((status) => (
            <button
              key={status}
              type="button"
              role="tab"
              aria-selected={filter === status}
              className="filter"
              data-active={filter === status ? "true" : "false"}
              onClick={() => setFilter(status)}
            >
              {statusLabel(status)}
              <span className="filter-count mono">{countFor(status, stats)}</span>
            </button>
          ))}
        </div>

        <div className="search">
          <input
            ref={searchRef}
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="Cari jenis, id, atau error"
            aria-label="Cari job"
            className="search-input"
          />
          <kbd className="search-key">/</kbd>
        </div>
      </div>

      <div className="board">
        <section className="table-wrap" aria-label="Daftar job">
          <div className="table-head">
            <h2 className="table-title">Job terbaru</h2>
            <p className="table-meta mono">
              {filtered.length} dari {jobs.length} baris
            </p>
          </div>
          <JobsTable jobs={filtered} selectedId={selectedId} now={now} onSelect={setSelectedId} />
        </section>

        <JobDetail job={selectedJob} onClose={() => setSelectedId(null)} />
      </div>
    </main>
  );
}

function Cell({
  label,
  value,
  tone,
}: {
  label: string;
  value: number | undefined;
  tone: "pending" | "running" | "done" | "dead";
}) {
  return (
    <div className="counter" data-tone={tone}>
      <span className="counter-label">{label}</span>
      <span className="counter-value mono">{value == null ? "—" : count(value)}</span>
    </div>
  );
}

function countFor(status: "all" | JobStatus, stats: Stats | undefined): number {
  if (!stats) return 0;
  if (status === "all") return stats.pending + stats.running + stats.done + stats.dead;
  return stats[status];
}
