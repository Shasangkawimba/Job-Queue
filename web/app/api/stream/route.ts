import { NextRequest } from "next/server";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

// Browser hanya bicara ke origin Next.js; route ini yang menyambung ke API Go,
// jadi tidak ada CORS dan tidak perlu membuka port 8080 ke publik.
const API_BASE = process.env.API_BASE_URL ?? "http://127.0.0.1:8080";

export async function GET(req: NextRequest) {
  const upstreamURL = new URL("/v1/stream", API_BASE);
  const interval = req.nextUrl.searchParams.get("interval");
  if (interval) upstreamURL.searchParams.set("interval", interval);

  let upstream: Response;
  try {
    upstream = await fetch(upstreamURL, {
      headers: { Accept: "text/event-stream" },
      cache: "no-store",
      signal: req.signal,
    });
  } catch {
    return Response.json({ error: "API tidak bisa dihubungi" }, { status: 502 });
  }

  if (!upstream.ok || !upstream.body) {
    return Response.json({ error: "API menolak stream" }, { status: 502 });
  }

  return new Response(upstream.body, {
    headers: {
      "Content-Type": "text/event-stream; charset=utf-8",
      "Cache-Control": "no-cache, no-transform",
      Connection: "keep-alive",
      "X-Accel-Buffering": "no",
    },
  });
}
