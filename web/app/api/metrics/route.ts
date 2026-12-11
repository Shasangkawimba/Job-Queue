import { NextResponse } from "next/server";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

// Metrik klaim, retry, dan throughput hanya ada di proses worker, jadi dashboard
// membacanya lewat server Next. Bila worker tidak jalan, route ini tetap menjawab
// 200 dengan available:false supaya halaman tidak error.
const METRICS_BASE = process.env.METRICS_BASE_URL ?? "http://127.0.0.1:9091";

const headers = { "Cache-Control": "no-store" };

export async function GET() {
  try {
    const res = await fetch(`${METRICS_BASE}/metrics`, {
      cache: "no-store",
      signal: AbortSignal.timeout(1500),
    });
    if (!res.ok) return NextResponse.json({ available: false }, { headers });

    const values = parse(await res.text());
    return NextResponse.json(
      {
        available: true,
        throughput_per_second: read(values, "jobqueue_throughput_per_second"),
        claim_p99_seconds: read(values, "jobqueue_claim_duration_p99_seconds"),
        job_duration_p99_seconds: read(values, "jobqueue_job_duration_p99_seconds"),
        retries_total: read(values, "jobqueue_jobs_retries_total"),
        pending: read(values, 'jobqueue_queue_length{status="pending"}'),
      },
      { headers },
    );
  } catch {
    return NextResponse.json({ available: false }, { headers });
  }
}

/**
 * Membaca exposition Prometheus menjadi peta nama -> nilai. Label ikut masuk ke
 * kunci (mis. `jobqueue_queue_length{status="pending"}`), jadi beberapa seri
 * dengan nama sama tidak saling menimpa.
 */
function parse(text: string): Map<string, number> {
  const values = new Map<string, number>();
  for (const line of text.split("\n")) {
    if (line === "" || line.startsWith("#")) continue;
    const cut = line.lastIndexOf(" ");
    if (cut <= 0) continue;
    const key = line.slice(0, cut).trim();
    const value = Number(line.slice(cut + 1));
    if (!Number.isFinite(value)) continue;
    values.set(key, value);
  }
  return values;
}

function read(values: Map<string, number>, key: string): number | null {
  return values.get(key) ?? null;
}
