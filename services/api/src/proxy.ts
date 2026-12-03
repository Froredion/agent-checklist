// The apps reach Supabase only through here (docs/PLAN.md §9, "Supabase behind the Worker"). Before, the phone app, the
// desktop app and the agent-ping.com pages called Supabase directly with a publishable key that shipped inside them:
// RLS kept the data safe, but anyone could lift the key and send requests without limit, and every one counts toward
// Supabase's log and egress quotas. Now the key the app's requests need is one only the Worker holds, each account and
// each IP has a rate limit, and once the old key is switched off nobody can reach the database without going through it.
//
// Nothing about what a request may do changes. /rest/v1 goes with a publishable key, so PostgREST runs as `anon` or as
// the signed-in user, under the same RLS and RPC checks as before. /auth/v1 goes with the secret key, the only key
// Supabase Auth takes `Sb-Forwarded-For` from: without the person's own IP, everyone would share the Worker's addresses
// in Auth's per-IP limits (code checks, token refreshes). The secret key would open Auth's admin API, so only the few
// paths the apps use are passed.

import { json } from "./util";
import { siteOrigin } from "./billing";

export interface ProxyEnv {
  SUPABASE_URL?: string;
  SUPABASE_SECRET_KEY?: string;
  SUPABASE_APP_KEY?: string;                     // a publishable key that never leaves the Worker
  APP_URL: string;
  SITE_ORIGINS?: string;
  PROXY_USER_LIMIT?: RateLimit;                  // requests per minute per signed-in account
  PROXY_IP_LIMIT?: RateLimit;                    // per IP, for requests without a valid sign-in
}

export const PROXY_PREFIX = "/sb/";
const MAX_BODY = 64 * 1024;

// Auth paths the apps use: send a code, check it, refresh the session (and App Review's password sign-in), sign out.
const AUTH_PATHS: Record<string, string[]> = {
  "otp": ["POST"],
  "verify": ["POST"],
  "token": ["POST"],
  "logout": ["POST"],
  "user": ["GET"],
};
const TOKEN_GRANTS = new Set(["refresh_token", "password"]);

// What the client may send on, besides the key, which the Worker sets.
const FORWARD = ["authorization", "content-type", "prefer", "range", "range-unit", "accept", "accept-profile",
  "content-profile", "x-client-info", "x-supabase-api-version"];
// What comes back.
const RETURN = ["content-type", "content-range", "preference-applied", "range-unit", "retry-after"];

export function isProxyPath(pathname: string): boolean {
  return pathname.startsWith(PROXY_PREFIX);
}

export async function handleProxy(req: Request, env: ProxyEnv): Promise<Response> {
  if (req.method === "OPTIONS") return withCors(req, env, new Response(null, { status: 204 }));
  return withCors(req, env, await proxy(req, env));
}

async function proxy(req: Request, env: ProxyEnv): Promise<Response> {
  if (!env.SUPABASE_URL || !env.SUPABASE_SECRET_KEY || !env.SUPABASE_APP_KEY) {
    return json({ error: "not_configured" }, 503);
  }
  // A secret (or legacy service_role) key here would run every request as service_role, past RLS: anyone could read
  // everyone's data. That happened once (2026-11-28, a secret key set by mistake), so only a publishable key is taken.
  if (!env.SUPABASE_APP_KEY.startsWith("sb_publishable_")) {
    console.error("proxy: SUPABASE_APP_KEY isn't a publishable key (sb_publishable_…); refusing to serve");
    return json({ error: "not_configured" }, 503);
  }
  const url = new URL(req.url);
  const rest = url.pathname.slice(PROXY_PREFIX.length);             // "rest/v1/…" or "auth/v1/…"
  const auth = rest.startsWith("auth/v1/");
  if (!auth && !rest.startsWith("rest/v1/")) return json({ error: "not_found" }, 404);
  if (rest.includes("..") || rest.includes("//")) return json({ error: "not_found" }, 404);
  if (auth) {
    const path = rest.slice("auth/v1/".length);
    if (!AUTH_PATHS[path]?.includes(req.method)) return json({ error: "not_found" }, 404);
    if (path === "token" && !TOKEN_GRANTS.has(url.searchParams.get("grant_type") ?? "")) {
      return json({ error: "not_found" }, 404);
    }
  }

  // Who is asking, for the rate limits: a signed-in account when the token checks out, else the address.
  const ip = req.headers.get("cf-connecting-ip") ?? "";
  const bearer = (req.headers.get("authorization") ?? "").replace(/^Bearer /, "");
  const user = isJwt(bearer) ? await verifiedUser(env, bearer) : null;
  const limiter = user ? env.PROXY_USER_LIMIT : env.PROXY_IP_LIMIT;
  if (limiter && !(await limiter.limit({ key: user ? `u:${user}` : `ip:${ip}` })).success) {
    return new Response(JSON.stringify({ message: "Too many requests. Try again in a minute.", code: "rate_limited" }),
      { status: 429, headers: { "content-type": "application/json", "retry-after": "60" } });
  }

  let body: ArrayBuffer | undefined;
  if (req.method !== "GET" && req.method !== "HEAD") {
    if (Number(req.headers.get("content-length") ?? 0) > MAX_BODY) return json({ error: "too_large" }, 413);
    body = await req.arrayBuffer();
    if (body.byteLength > MAX_BODY) return json({ error: "too_large" }, 413);
  }

  const headers = new Headers();
  for (const h of FORWARD) {
    const v = req.headers.get(h);
    if (v) headers.set(h, v);
  }
  // supabase-js sends its own key as a bearer when nobody is signed in, and the pages used to send theirs: only a
  // user's token goes on, so the request runs as `anon` with the Worker's key otherwise.
  if (!isJwt(bearer)) headers.delete("authorization");
  if (auth) {
    headers.set("apikey", env.SUPABASE_SECRET_KEY);
    if (ip) headers.set("sb-forwarded-for", ip);
  } else {
    headers.set("apikey", env.SUPABASE_APP_KEY);
  }

  const upstream = await fetch(`${env.SUPABASE_URL}/${rest}${url.search}`, { method: req.method, headers, body });
  const out = new Headers();
  for (const h of RETURN) {
    const v = upstream.headers.get(h);
    if (v) out.set(h, v);
  }
  return new Response(upstream.body, { status: upstream.status, headers: out });
}

function isJwt(token: string): boolean {
  return /^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/.test(token);
}

// --- Checking a sign-in without asking Supabase -------------------------------------------------------------------

interface Jwk extends JsonWebKey { kid?: string; alg?: string }
let jwks: { keys: Map<string, CryptoKey>; at: number; url: string } | null = null;
const JWKS_TTL = 60 * 60_000;

async function signingKeys(env: ProxyEnv, refresh = false): Promise<Map<string, CryptoKey>> {
  const url = `${env.SUPABASE_URL}/auth/v1/.well-known/jwks.json`;
  if (!refresh && jwks && jwks.url === url && Date.now() - jwks.at < JWKS_TTL) return jwks.keys;
  const keys = new Map<string, CryptoKey>();
  try {
    const res = await fetch(url, { headers: { apikey: env.SUPABASE_APP_KEY! } });
    const { keys: list } = (await res.json()) as { keys?: Jwk[] };
    for (const k of list ?? []) {
      if (k.kty !== "EC" || k.crv !== "P-256" || !k.kid) continue;
      keys.set(k.kid, await crypto.subtle.importKey("jwk", { kty: k.kty, crv: k.crv, x: k.x, y: k.y },
        { name: "ECDSA", namedCurve: "P-256" }, false, ["verify"]));
    }
  } catch (err) {
    console.error("proxy: no signing keys", err instanceof Error ? err.message : err);
  }
  jwks = { keys, at: Date.now(), url };
  return keys;
}

const b64url = (s: string) => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));

/** The account a token belongs to, when Supabase Auth signed it (ES256) and it hasn't expired; else null. Only used to
 * pick a rate limit: Supabase checks the token itself on every request. */
export async function verifiedUser(env: ProxyEnv, token: string): Promise<string | null> {
  try {
    const [h, p, s] = token.split(".");
    const header = JSON.parse(new TextDecoder().decode(b64url(h))) as { alg?: string; kid?: string };
    if (header.alg !== "ES256" || !header.kid) return null;
    let key = (await signingKeys(env)).get(header.kid);
    if (!key) key = (await signingKeys(env, true)).get(header.kid);  // a key rotated in since
    if (!key) return null;
    const ok = await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-256" }, key, b64url(s),
      new TextEncoder().encode(`${h}.${p}`));
    if (!ok) return null;
    const claims = JSON.parse(new TextDecoder().decode(b64url(p))) as { sub?: string; exp?: number; iss?: string };
    if (!claims.sub || !claims.exp || claims.exp * 1000 < Date.now()) return null;
    if (claims.iss && claims.iss !== `${env.SUPABASE_URL}/auth/v1`) return null;
    return claims.sub;
  } catch {
    return null;
  }
}

// --- CORS for the browser pages and the desktop app ---------------------------------------------------------------

function withCors(req: Request, env: ProxyEnv, res: Response): Response {
  const origin = req.headers.get("origin") ?? "";
  // The desktop app's webview is tauri://localhost on macOS and http://tauri.localhost on Windows.
  if (!siteOrigin(origin, env) && origin !== "tauri://localhost" && origin !== "http://tauri.localhost"
      && !/^http:\/\/(localhost|127\.0\.0\.1)(:\d+)?$/.test(origin)) return res;
  const out = new Response(res.body, res);
  out.headers.set("access-control-allow-origin", origin);
  out.headers.set("access-control-allow-methods", "GET, POST, PATCH, PUT, DELETE, HEAD, OPTIONS");
  out.headers.set("access-control-allow-headers", ["apikey", ...FORWARD].join(", "));
  out.headers.set("access-control-expose-headers", "content-range, preference-applied, range-unit, retry-after");
  out.headers.set("access-control-max-age", "86400");
  out.headers.set("vary", "origin");
  return out;
}
