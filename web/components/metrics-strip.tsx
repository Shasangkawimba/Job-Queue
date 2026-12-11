"use client";

import { useEffect, useState } from "react";
import { count, duration } from "@/lib/format";
import type { LiveMetrics } from "@/lib/types";

const POLL_MS = 4000;

/**
 * Ringkasan metrik proses worker: throughput, p99 durasi klaim, jumlah retry,
 * dan panjang antrean. Angka-angka ini tidak bisa dihitung dari tabel jobs,
 * jadi diambil dari endpoint /metrics worker lewat /api/metrics.
 */
export default function MetricsStrip() {
  const [live, setLive] = useState<LiveMetrics | null>(null);

  useEffect(() => {
    let stopped = false;

    async function load() {
      try {
        const res = await fetch("/api/metrics", { cache: "no-store" });
        const data = (await res.json()) as LiveMetrics;
        if (!stopped) setLive(data);
      } catch {
        if (!stopped) setLive({ available: false });
      }
    }

    void load();
    const timer = window.setInterval(load, POLL_MS);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, []);

  const on = live?.available === true;

  return (
    <section className="gauges" aria-label="Metrik worker" data-state={on ? "on" : "off"}>
      <Gauge label="throughput" value={on ? rate(live?.throughput_per_second) : "—"} />
      <Gauge label="p99 klaim" value={on ? p99(live?.claim_p99_seconds) : "—"} />
      <Gauge label="p99 job" value={on ? p99(live?.job_duration_p99_seconds) : "—"} />
      <Gauge label="retry" value={on ? total(live?.retries_total) : "—"} />
      <Gauge label="antrean" value={on ? total(live?.pending) : "—"} />
      <p className="gauges-source mono">
        {live == null ? "membaca metrics" : on ? "worker /metrics" : "metrics worker tidak terjangkau"}
      </p>
    </section>
  );
}

function Gauge({ label, value }: { label: string; value: string }) {
  return (
    <p className="gauge">
      <span className="gauge-label">{label}</span>
      <span className="gauge-value mono">{value}</span>
    </p>
  );
}

function rate(v: number | null | undefined): string {
  if (v == null) return "—";
  return `${v.toFixed(v < 10 ? 2 : 1)}/dtk`;
}

function p99(v: number | null | undefined): string {
  if (v == null) return "—";
  return duration(v);
}

function total(v: number | null | undefined): string {
  return v == null ? "—" : count(v);
}
