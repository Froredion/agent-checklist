// Static assets ignore Range requests, and Safari won't play a video that isn't served in byte ranges (206).
// Every request comes here first (run_worker_first), so agent-ping.com's pages can move to agent-checklist.com.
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

// The header's GitHub star count. Browsers asking api.github.com themselves share GitHub's 60 requests an hour per IP
// and showed a stale count once it ran out, so the Worker asks for everyone: a fresh count is kept for 5 minutes in
// this data center's cache, and the last good one for 30 days, served when nobody answers. GitHub often refuses
// Cloudflare's shared IPs too, so shields.io (which asks GitHub with its own tokens) is the second source.
const REPO = "Froredion/agent-checklist";
const FRESH = "https://agent-ping.com/__gh-stars/fresh", LAST = "https://agent-ping.com/__gh-stars/last";

async function stars(ctx) {
  const cache = caches.default;
  const answer = (n) => new Response(JSON.stringify({ stars: n }), {
    headers: { "Content-Type": "application/json", "Cache-Control": "public, max-age=60" },
  });
  const fresh = await cache.match(FRESH);
  if (fresh) return answer((await fresh.json()).stars);
  let n = null;
  try {
    const r = await fetch(`https://api.github.com/repos/${REPO}`, {
      headers: { "User-Agent": "agent-ping-web", Accept: "application/vnd.github+json" },
    });
    if (r.ok) n = (await r.json()).stargazers_count;
  } catch {}
  if (typeof n !== "number") try {
    const r = await fetch(`https://img.shields.io/github/stars/${REPO}.json`, { headers: { "User-Agent": "agent-ping-web" } });
    // "11", or "1.2k" once it's big: exact below 1,000, and the page rounds to one decimal anyway.
    const m = r.ok && /^([\d.]+)([km]?)$/i.exec((await r.json()).value || "");
    if (m) n = Math.round(Number(m[1]) * ({ k: 1e3, m: 1e6 }[m[2].toLowerCase()] || 1));
  } catch {}
  if (typeof n === "number") {
    const keep = (url, s) => cache.put(url, new Response(JSON.stringify({ stars: n }), {
      headers: { "Content-Type": "application/json", "Cache-Control": `max-age=${s}` },
    }));
    ctx.waitUntil(Promise.all([keep(FRESH, 300), keep(LAST, 30 * 86400)]));
    return answer(n);
  }
  const last = await cache.match(LAST);
  if (last) return answer((await last.json()).stars);
  return new Response(JSON.stringify({ stars: null }), {
    status: 503, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" },
  });
}

// Agent Ping became Agent Checklist (2026-12-03). agent-ping.com's pages move to agent-checklist.com for good, but what
// installed software reaches stays put: the CLI's and desktop app's downloads and updates (/dl), the install scripts in
// people's notes, the phone apps' universal links (/.well-known, /activate, /add), and links in emails already sent
// (/open, /invite, /billing, /activate). A browser keeps the #fragment across a redirect, so none of those would break,
// but a sign-in kept in one domain's storage would.
const OLD_HOST = "agent-ping.com", NEW_ORIGIN = "https://agent-checklist.com";
const STAYS = /^\/(dl\/.*|install\.(sh|ps1)|\.well-known\/.*|(activate|add|open|invite|billing)(\.html|\/)?|video\/.*|agent-ping\.apk|gh-stars|account\.js|config\.js|page\.css|favicon\.svg|app-icon\.png|og\.png|[0-9a-f]{32}\.txt)$/;

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url), path = url.pathname;
    if (url.hostname === OLD_HOST && (request.method === "GET" || request.method === "HEAD") && !STAYS.test(path))
      return Response.redirect(NEW_ORIGIN + path + url.search, 301);
    if (path === "/gh-stars") return stars(ctx);
    if (path === `/${APK}`) return apk(request, env);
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
