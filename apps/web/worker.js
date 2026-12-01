// Static assets ignore Range requests, and Safari won't play a video that isn't served in byte ranges (206).
// wrangler.toml sends only /video/* and the APK here; everything else is served by the assets as before.
const APK = "agent-ping.apk";

// The APK is over the 25 MiB limit for static assets, so it lives in R2. Upload a new one with:
// npx wrangler r2 object put agent-ping-downloads/agent-ping.apk --remote --file X.apk
async function apk(request, env) {
  if (request.method !== "GET" && request.method !== "HEAD") return new Response(null, { status: 405, headers: { Allow: "GET, HEAD" } });
  const head = await env.DOWNLOADS.head(APK);
  if (!head) return new Response("Not found", { status: 404 });
  const h = new Headers({
    "Content-Type": "application/vnd.android.package-archive",
    "Content-Disposition": 'attachment; filename="agent-ping.apk"',
    "Cache-Control": "no-cache",
    "X-Content-Type-Options": "nosniff",
    "Accept-Ranges": "bytes",
    ETag: head.httpEtag,
  });
  // A phone that loses signal partway resumes with a Range request.
  const range = /^bytes=(\d*)-(\d*)$/.exec(request.headers.get("Range") || "");
  if (range && (range[1] || range[2])) {
    const size = head.size;
    let start = range[1] === "" ? Math.max(0, size - Number(range[2])) : Number(range[1]);
    const end = range[1] === "" || range[2] === "" ? size - 1 : Math.min(Number(range[2]), size - 1);
    if (start > end || start >= size) {
      h.set("Content-Range", `bytes */${size}`);
      return new Response(null, { status: 416, headers: h });
    }
    h.set("Content-Range", `bytes ${start}-${end}/${size}`);
    h.set("Content-Length", String(end - start + 1));
    if (request.method === "HEAD") return new Response(null, { status: 206, headers: h });
    const part = await env.DOWNLOADS.get(APK, { range: { offset: start, length: end - start + 1 } });
    return new Response(part.body, { status: 206, headers: h });
  }
  h.set("Content-Length", String(head.size));
  if (request.method === "HEAD") return new Response(null, { headers: h });
  return new Response((await env.DOWNLOADS.get(APK)).body, { headers: h });
}

export default {
  async fetch(request, env) {
    if (new URL(request.url).pathname === `/${APK}`) return apk(request, env);
    const res = await env.ASSETS.fetch(request);
    const range = /^bytes=(\d*)-(\d*)$/.exec(request.headers.get("Range") || "");
    if (!res.ok || !range) {
      const h = new Headers(res.headers);
      h.set("Accept-Ranges", "bytes");
      return new Response(res.body, { status: res.status, headers: h });
    }
    const body = await res.arrayBuffer(), size = body.byteLength;
    let start = range[1] === "" ? size - Number(range[2]) : Number(range[1]);
    let end = range[1] === "" || range[2] === "" ? size - 1 : Math.min(Number(range[2]), size - 1);
    start = Math.max(0, start);
    if (start > end || start >= size)
      return new Response(null, { status: 416, headers: { "Content-Range": `bytes */${size}` } });
    const h = new Headers(res.headers);
    h.set("Accept-Ranges", "bytes");
    h.set("Content-Range", `bytes ${start}-${end}/${size}`);
    h.set("Content-Length", String(end - start + 1));
    return new Response(body.slice(start, end + 1), { status: 206, headers: h });
  },
};
