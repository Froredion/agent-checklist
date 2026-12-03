// Agent Checklist API Worker.
// Phase 1: device-code login, machine tokens, email to verified channels, one-click unsubscribe (docs/PLAN.md §6, §8).
// The Phase 0 spike (one shared token, push receivers in KV) was removed on 2026-11-20: every route needs a machine
// token or a signed-in user now.

import { BILLING_ROUTES, cors, handleBilling, handleStripeWebhook, StripeError } from "./billing";
import { handleChecklistFile, handleChecklistJobs, handleChecklistSuggest } from "./checklist";
import { handleChecklistAdd, handleChecklistItems } from "./checklist_cli";
import { handleDeviceCode, handleDeviceToken, handlePairEmail, handlePairPreview, MACHINE_TOKEN_PREFIX } from "./device";
import { UserHub } from "./hub";
import { IpLimiter } from "./limiter";
import { handleLive, LIVE_HEADER, LiveKind, notifyMachineOwner, OLD_CLI_POLLS } from "./live";
import { handleProxy, isProxyPath } from "./proxy";
import { handleAlertsCleared, handleAlertsElsewhere, handleMachineEvent, handlePromptsPoll, handlePromptsReport, handleResolve, handleSessionName,
  handleSessionsCleared, handleSessionsRunning }
  from "./machine";
import { handleRetries, Retry } from "./retry";
import { rpc, supabaseConfigured, SupabaseError } from "./supabase";
import { handleUnsubscribe } from "./unsubscribe";
import { bearer, json } from "./util";

export interface Env {
  // Phase 1
  SUPABASE_URL?: string;
  SUPABASE_SECRET_KEY?: string;
  SUPABASE_APP_KEY?: string;                     // src/proxy.ts: the publishable key only the Worker holds
  PROXY_USER_LIMIT?: RateLimit;
  PROXY_IP_LIMIT?: RateLimit;
  UNSUBSCRIBE_SECRET?: string;
  APP_URL: string;
  SITE_ORIGINS?: string;
  IP_LIMITER: DurableObjectNamespace<IpLimiter>;
  EMAIL?: SendEmail;
  EMAIL_FROM?: string;
  EMAIL_SINK_URL?: string;
  USER_HUB?: DurableObjectNamespace<UserHub>;
  RETRY?: Queue<Retry>;
  RETRY_DELAY_S?: string;
  RATE_PER_MACHINE_H?: string;
  RATE_PER_USER_H?: string;
  // Billing (src/billing.ts)
  STRIPE_SECRET_KEY?: string;
  STRIPE_WEBHOOK_SECRET?: string;
  STRIPE_PRICE_MONTH?: string;
  STRIPE_PRICE_YEAR?: string;
  STRIPE_API_URL?: string;
  EXPO_PUSH_URL: string;
}

export { IpLimiter, UserHub };

// Machine routes that change what the apps show, and what they change: the user's apps are told (src/live.ts). Their
// RPCs don't say whose machine it was, so the Worker looks the token's owner up (cached).
const CHANGES: Record<string, LiveKind[]> = {
  "POST /v1/checklist/file": ["checklist", "alerts"],
  "POST /v1/checklist/suggest": ["checklist", "alerts"],
  "POST /v1/checklist/add": ["checklist", "alerts"],
  "POST /v1/sessions/name": ["alerts", "checklist"],
  "POST /v1/prompts/report": ["prompts"],
};

function handleChanging(route: string, req: Request, env: Env, token: string): Promise<Response> {
  switch (route) {
    case "POST /v1/checklist/file": return handleChecklistFile(req, env, token);
    case "POST /v1/checklist/suggest": return handleChecklistSuggest(req, env, token);
    case "POST /v1/checklist/add": return handleChecklistAdd(req, env, token);
    case "POST /v1/sessions/name": return handleSessionName(req, env, token);
    default: return handlePromptsReport(req, env, token);
  }
}

export default {
  async fetch(req: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
    const url = new URL(req.url);
    const route = `${req.method} ${url.pathname}`;
    try {
      if (route === "GET /health") return json({ ok: true });

      // The apps' Supabase requests, through the Worker (src/proxy.ts).
      if (isProxyPath(url.pathname)) return await handleProxy(req, env);

      // Live updates for the apps and `agentping watch` (src/live.ts).
      if (route === "GET /v1/live") {
        if (!supabaseConfigured(env)) return json({ error: "not_configured" }, 503);
        return await handleLive(req, env);
      }

      // Seats, invites and Stripe (docs/PLAN.md §10). The browser pages call these from agent-ping.com.
      const billing = BILLING_ROUTES.includes(route);
      if (req.method === "OPTIONS" && BILLING_ROUTES.includes(`POST ${url.pathname}`)) {
        return cors(req, env, new Response(null, { status: 204 }));
      }
      if (billing || route === "POST /v1/stripe/webhook") {
        if (!supabaseConfigured(env)) return cors(req, env, json({ error: "not_configured" }, 503));
        if (!billing) return await handleStripeWebhook(req, env);
        return cors(req, env, await handleBilling(req, env, route));
      }

      // The app (a phone, or the desktop app's webview) archived alerts.
      if (url.pathname === "/v1/alerts/cleared" && (req.method === "POST" || req.method === "OPTIONS")) {
        if (req.method === "OPTIONS") return cors(req, env, new Response(null, { status: 204 }));
        if (!supabaseConfigured(env)) return cors(req, env, json({ error: "not_configured" }, 503));
        return cors(req, env, await handleAlertsCleared(req, env, ctx));
      }

      const phase1 = ["POST /v1/device/code", "POST /v1/device/token", "POST /v1/pair/email", "POST /v1/pair/preview", "GET /v1/unsubscribe",
                      "POST /v1/unsubscribe"];
      const token = bearer(req);
      const machineRoute = route === "POST /v1/events" || route === "POST /v1/sessions/resolve"
        || route === "POST /v1/sessions/cleared" || route === "POST /v1/prompts/poll" || route === "POST /v1/prompts/report"
        || route === "POST /v1/alerts/elsewhere" || route === "POST /v1/checklist/file"
        || route === "POST /v1/checklist/jobs" || route === "POST /v1/sessions/name"
        || route === "POST /v1/checklist/suggest" || route === "POST /v1/sessions/running"
        || route === "POST /v1/checklist/items" || route === "POST /v1/checklist/add";
      if (phase1.includes(route) || (machineRoute && token.startsWith(MACHINE_TOKEN_PREFIX))) {
        if (!supabaseConfigured(env)) return json({ error: "not_configured" }, 503);
        if (route === "POST /v1/device/code") return await handleDeviceCode(req, env);
        if (route === "POST /v1/device/token") return await handleDeviceToken(req, env);
        if (route === "POST /v1/pair/email") return await handlePairEmail(req, env);
        if (route === "POST /v1/pair/preview") return await handlePairPreview(req, env);
        // A CLI from before live updates polling: answered with nothing, without the database (src/live.ts).
        if (OLD_CLI_POLLS[route] && req.headers.get(LIVE_HEADER) !== "1") return json(OLD_CLI_POLLS[route]);
        if (route === "POST /v1/events") return await handleMachineEvent(req, env, token, ctx);
        if (route === "POST /v1/sessions/resolve") return await handleResolve(req, env, token, ctx);
        const changes = CHANGES[route];
        if (changes) {
          const res = await handleChanging(route, req, env, token);
          if (res.ok) await notifyMachineOwner(env, ctx, token, changes);
          return res;
        }
        if (route === "POST /v1/sessions/running") return await handleSessionsRunning(req, env, token);
        if (route === "POST /v1/sessions/cleared") return await handleSessionsCleared(req, env, token);
        if (route === "POST /v1/alerts/elsewhere") return await handleAlertsElsewhere(req, env, token);
        if (route === "POST /v1/checklist/jobs") return await handleChecklistJobs(env, token);
        if (route === "POST /v1/checklist/items") return await handleChecklistItems(req, env, token);
        if (route === "POST /v1/prompts/poll") return await handlePromptsPoll(req, env, token);
        return await handleUnsubscribe(req, env);
      }

      // A machine route without a machine token.
      if (machineRoute) return json({ error: "unauthorized" }, 401);
      return json({ error: "not_found" }, 404);
    } catch (err) {
      console.error(route, err instanceof SupabaseError || err instanceof StripeError ? err.message : err);
      return cors(req, env, json({ error: "internal" }, 500));
    }
  },

  // Hourly (wrangler.toml): drop events past the plan's retention, alerts archived over 7 days ago and expired device
  // codes.
  async scheduled(_controller: ScheduledController, env: Env): Promise<void> {
    if (!supabaseConfigured(env)) return;
    const deleted = await rpc<number>(env, "purge_old_events", {});
    if (deleted > 0) console.log("purged events", deleted);
  },

  // Sends that failed the first time (src/retry.ts).
  async queue(batch: MessageBatch<Retry>, env: Env): Promise<void> {
    if (!supabaseConfigured(env)) return;
    await handleRetries(batch, env);
  },
};
