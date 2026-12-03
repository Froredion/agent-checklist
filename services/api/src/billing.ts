// Billing by seats (docs/PLAN.md §10): an org buys seats through Stripe Checkout, changes their number here or in
// the Customer Portal, and invites people by email. The signed-in user's Supabase session authenticates these routes
// (agent-ping.com/billing calls them from the browser); the database checks their role in the org. Stripe tells us
// what happened through the webhook, which is the only thing that writes an org's subscription state.

import { buildInviteEmail, EmailEnv, sendEmail } from "./email";
import { rpc, SupabaseEnv } from "./supabase";
import { bytea, json, randomBase62, readJson, sha256, timingSafeEqual } from "./util";

export interface BillingEnv extends SupabaseEnv, EmailEnv {
  APP_URL: string;
  // Other origins the site is served from (space-separated), e.g. agent-ping.com after the move to agent-checklist.com.
  SITE_ORIGINS?: string;
  STRIPE_SECRET_KEY?: string;
  STRIPE_WEBHOOK_SECRET?: string;
  STRIPE_PRICE_MONTH?: string;                   // the $6/seat/month price
  STRIPE_PRICE_YEAR?: string;                    // the $60/seat/year price
  STRIPE_API_URL?: string;                       // tests point this at a mock
}

interface AdminOrg {
  org_id: string;
  name: string;
  role: "owner" | "admin";
  paid: boolean;
  status: string | null;
  seats: number;
  seats_used: number;
  stripe_customer_id: string | null;
  stripe_subscription_id: string | null;
  email: string;
}

interface StripeSubscription {
  id: string;
  customer: string;
  status: string;
  metadata?: Record<string, string>;
  current_period_end?: number;
  items: { data: { id: string; quantity: number; current_period_end?: number;
                   price: { recurring?: { interval: string } } }[] };
}

export const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const MAX_SEATS = 1000;
const WEBHOOK_TOLERANCE_S = 300;

export const BILLING_ROUTES = ["POST /v1/billing/checkout", "POST /v1/billing/portal", "POST /v1/orgs/seats",
                               "POST /v1/orgs/invites"];

export async function handleBilling(req: Request, env: BillingEnv, route: string): Promise<Response> {
  const user = await signedInUser(req, env);
  if (!user) return json({ error: "not_signed_in" }, 401);
  const body = await readJson(req);
  const orgId = typeof body?.org_id === "string" && UUID.test(body.org_id) ? body.org_id : "";
  if (!orgId) return json({ error: "invalid_org" }, 400);

  if (route === "POST /v1/orgs/invites") return invite(env, user.id, orgId, body!);

  if (!env.STRIPE_SECRET_KEY) return json({ error: "not_configured" }, 503);
  const org = await rpc<AdminOrg | null>(env, "org_for_admin", { p_user_id: user.id, p_org_id: orgId });
  if (!org) return json({ error: "not_allowed" }, 403);
  if (route === "POST /v1/billing/checkout") return checkout(env, org, body!, user.id);
  if (route === "POST /v1/billing/portal") return portal(env, org);
  return changeSeats(env, org, body!);
}

// Stripe Checkout for an org with no live subscription. The number of seats can still be changed on Stripe's page.
async function checkout(env: BillingEnv, org: AdminOrg, body: Record<string, unknown>, buyerId: string): Promise<Response> {
  if (org.paid && org.stripe_subscription_id) return json({ error: "already_subscribed" }, 409);
  if (org.status === "comped") return json({ error: "comped" }, 409);
  const seats = seatCount(body.seats);
  if (!seats) return json({ error: "invalid_seats" }, 400);
  const price = body.interval === "year" ? env.STRIPE_PRICE_YEAR : env.STRIPE_PRICE_MONTH;
  if (!price) return json({ error: "not_configured" }, 503);

  let customer = org.stripe_customer_id;
  if (!customer) {
    const created = await stripe<{ id: string }>(env, "POST", "/customers",
      { email: org.email, name: org.name, metadata: { org_id: org.org_id } }, `customer-${org.org_id}`);
    await rpc(env, "set_org_stripe_customer", { p_org_id: org.org_id, p_customer_id: created.id });
    customer = created.id;
  }
  const back = `${env.APP_URL}/billing?org=${org.org_id}`;
  const session = await stripe<{ url: string }>(env, "POST", "/checkout/sessions", {
    mode: "subscription",
    customer,
    client_reference_id: org.org_id,
    line_items: [{ price, quantity: seats, adjustable_quantity: { enabled: true, minimum: 1, maximum: MAX_SEATS } }],
    // seat_for: the buyer ticked "Include me", so the webhook gives them a seat as the org starts paying.
    subscription_data: { metadata: { org_id: org.org_id, seat_for: body.include_me === true ? buyerId : undefined } },
    allow_promotion_codes: true,
    success_url: `${back}&paid=1`,
    cancel_url: back,
  });
  return json({ url: session.url });
}

// Stripe's Customer Portal: card, invoices, cancel, and seats too.
async function portal(env: BillingEnv, org: AdminOrg): Promise<Response> {
  if (!org.stripe_customer_id) return json({ error: "no_subscription" }, 409);
  const session = await stripe<{ url: string }>(env, "POST", "/billing_portal/sessions",
    { customer: org.stripe_customer_id, return_url: `${env.APP_URL}/billing?org=${org.org_id}` });
  return json({ url: session.url });
}

// More or fewer seats. Added seats are charged at once (prorated), so seats can't be bought, handed out and dropped
// before the invoice; fewer seats than are handed out is refused, so an admin chooses who loses one.
async function changeSeats(env: BillingEnv, org: AdminOrg, body: Record<string, unknown>): Promise<Response> {
  if (!org.paid || !org.stripe_subscription_id) return json({ error: "no_subscription" }, 409);
  const seats = seatCount(body.seats);
  if (!seats) return json({ error: "invalid_seats" }, 400);
  if (seats < org.seats_used) return json({ error: "seats_in_use", seats_used: org.seats_used }, 409);

  const current = await stripe<StripeSubscription>(env, "GET", `/subscriptions/${org.stripe_subscription_id}`);
  const item = current.items.data[0];
  const updated = await stripe<StripeSubscription>(env, "POST", `/subscriptions/${current.id}`, {
    items: [{ id: item.id, quantity: seats }],
    proration_behavior: "always_invoice",
  });
  await syncSubscription(env, updated);
  return json({ ok: true, seats });
}

async function invite(env: BillingEnv, userId: string, orgId: string, body: Record<string, unknown>)
  : Promise<Response> {
  const email = typeof body.email === "string" ? body.email.trim() : "";
  const role = body.role === "admin" ? "admin" : "member";
  const secret = randomBase62(24);
  const created = await rpc<{ status: string; org_name?: string; invited_by?: string; seat_held?: boolean }>(env, "create_org_invite", {
    p_user_id: userId, p_org_id: orgId, p_email: email, p_role: role, p_with_seat: body.with_seat !== false,
    p_secret_hash: bytea(await sha256(secret)),
  });
  const statuses: Record<string, number> = { not_allowed: 403, invalid: 400, personal_org: 409, already_member: 409,
                                             rate_limited: 429 };
  if (created.status !== "created") return json({ error: created.status }, statuses[created.status] ?? 400);
  const link = `${env.APP_URL}/invite#${secret}`;
  const sent = await sendEmail(env, email.toLowerCase(),
    buildInviteEmail(created.org_name!, created.invited_by ?? null, link, created.seat_held === true));
  return json({ ok: true, emailed: sent, seat_held: created.seat_held === true });
}

// --- Webhook ----------------------------------------------------------------------------------------------------

export async function handleStripeWebhook(req: Request, env: BillingEnv): Promise<Response> {
  if (!env.STRIPE_WEBHOOK_SECRET || !env.STRIPE_SECRET_KEY) return json({ error: "not_configured" }, 503);
  const payload = await req.text();
  if (payload.length > 256 * 1024) return json({ error: "too_large" }, 413);
  if (!(await validSignature(env.STRIPE_WEBHOOK_SECRET, req.headers.get("stripe-signature") ?? "", payload))) {
    return json({ error: "invalid_signature" }, 400);
  }
  const event = JSON.parse(payload) as { type: string; data: { object: Record<string, unknown> } };
  const obj = event.data.object;
  if (event.type === "checkout.session.completed" && typeof obj.subscription === "string") {
    await syncSubscription(env, await stripe<StripeSubscription>(env, "GET", `/subscriptions/${obj.subscription}`));
  } else if (event.type.startsWith("customer.subscription.")) {
    await syncSubscription(env, obj as unknown as StripeSubscription);
  }
  return json({ received: true });
}

// Stripe-Signature: t=<unix time>,v1=<hex HMAC-SHA256 of "t.payload">, possibly several v1 while a secret rolls.
export async function validSignature(secret: string, header: string, payload: string): Promise<boolean> {
  const parts = header.split(",").map((p) => p.split("=", 2) as [string, string]);
  const t = Number(parts.find(([k]) => k === "t")?.[1]);
  if (!Number.isFinite(t) || Math.abs(Date.now() / 1000 - t) > WEBHOOK_TOLERANCE_S) return false;
  const expected = await hmacHex(secret, `${t}.${payload}`);
  return parts.some(([k, v]) => k === "v1" && v !== undefined && timingSafeEqual(v, expected));
}

async function syncSubscription(env: BillingEnv, sub: StripeSubscription): Promise<void> {
  const orgId = sub.metadata?.org_id;
  if (!orgId || !UUID.test(orgId)) {
    console.warn("stripe subscription without org_id", sub.id);
    return;
  }
  const item = sub.items.data[0];
  // Newer Stripe API versions keep the period end on the item, older ones on the subscription.
  const periodEnd = item?.current_period_end ?? sub.current_period_end;
  const result = await rpc<{ status: string }>(env, "sync_org_subscription", {
    p_org_id: orgId, p_customer_id: sub.customer, p_subscription_id: sub.id, p_status: sub.status,
    p_seats: item?.quantity ?? 0, p_interval: item?.price.recurring?.interval === "year" ? "year" : "month",
    p_period_end: periodEnd ? new Date(periodEnd * 1000).toISOString() : null,
    p_seat_for: sub.metadata?.seat_for && UUID.test(sub.metadata.seat_for) ? sub.metadata.seat_for : null,
  });
  if (result.status !== "synced") console.warn("stripe sync", sub.id, result.status);
}

// --- Helpers ----------------------------------------------------------------------------------------------------

function seatCount(v: unknown): number {
  const n = Number(v);
  return Number.isInteger(n) && n >= 1 && n <= MAX_SEATS ? n : 0;
}

export async function signedInUser(req: Request, env: SupabaseEnv): Promise<{ id: string } | null> {
  const header = req.headers.get("authorization") ?? "";
  if (!header.startsWith("Bearer ")) return null;
  const res = await fetch(`${env.SUPABASE_URL}/auth/v1/user`,
    { headers: { apikey: env.SUPABASE_SECRET_KEY!, authorization: header } });
  if (!res.ok) return null;
  const user = (await res.json()) as { id?: string };
  return user.id ? { id: user.id } : null;
}

export class StripeError extends Error {
  constructor(readonly status: number, readonly body: string) {
    super(`stripe ${status}: ${body.slice(0, 300)}`);
  }
}

async function stripe<T>(env: BillingEnv, method: "GET" | "POST", path: string, params?: Record<string, unknown>,
  idempotencyKey?: string): Promise<T> {
  const headers: Record<string, string> = { authorization: `Bearer ${env.STRIPE_SECRET_KEY}` };
  if (params) headers["content-type"] = "application/x-www-form-urlencoded";
  if (idempotencyKey) headers["idempotency-key"] = idempotencyKey;
  const res = await fetch(`${env.STRIPE_API_URL ?? "https://api.stripe.com"}/v1${path}`,
    { method, headers, body: params ? form(params).toString() : undefined });
  const text = await res.text();
  if (!res.ok) throw new StripeError(res.status, text);
  return JSON.parse(text) as T;
}

// Stripe's form encoding: nested objects and arrays as a[b][0][c]=v.
export function form(params: Record<string, unknown>, out = new URLSearchParams(), prefix = ""): URLSearchParams {
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null) continue;
    const key = prefix ? `${prefix}[${k}]` : k;
    if (typeof v === "object") form(v as Record<string, unknown>, out, key);
    else out.append(key, String(v));
  }
  return out;
}

async function hmacHex(secret: string, message: string): Promise<string> {
  const key = await crypto.subtle.importKey("raw", new TextEncoder().encode(secret), { name: "HMAC", hash: "SHA-256" },
    false, ["sign"]);
  const sig = new Uint8Array(await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(message)));
  return [...sig].map((b) => b.toString(16).padStart(2, "0")).join("");
}

// The site's own pages: APP_URL, plus the other domains it's served from (SITE_ORIGINS), since agent-checklist.com and
// agent-ping.com both serve them and a person may be signed in on either.
export function siteOrigin(origin: string, env: { APP_URL: string; SITE_ORIGINS?: string }): boolean {
  return origin !== "" && (origin === env.APP_URL || (env.SITE_ORIGINS ?? "").split(/\s+/).includes(origin));
}

// The browser pages on agent-checklist.com and agent-ping.com call the billing routes across origins.
export function cors(req: Request, env: BillingEnv, res: Response): Response {
  const origin = req.headers.get("origin") ?? "";
  // The desktop app's webview is tauri://localhost on macOS and http://tauri.localhost on Windows.
  if (!siteOrigin(origin, env) && origin !== "tauri://localhost" && origin !== "http://tauri.localhost"
      && !/^http:\/\/(localhost|127\.0\.0\.1)(:\d+)?$/.test(origin)) return res;
  const out = new Response(res.body, res);
  out.headers.set("access-control-allow-origin", origin);
  out.headers.set("access-control-allow-methods", "POST, OPTIONS");
  out.headers.set("access-control-allow-headers", "authorization, content-type");
  out.headers.set("access-control-max-age", "86400");
  out.headers.set("vary", "origin");
  return out;
}
