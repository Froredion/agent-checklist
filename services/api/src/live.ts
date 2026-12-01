// Live updates (docs/PLAN.md §8). The apps and `agentping watch` each hold a WebSocket to the user's UserHub, which
// tells them when something they show changed, so they load it then instead of asking every few seconds. Supabase
// counts every request in its logs and every reply in its egress, and the polling was most of both.
//
// Only hints go over the socket ("alerts changed"), never data: clients load what changed the way they always did,
// with their own sign-in, so the socket can't show anyone something they couldn't read anyway. Clients still poll, far
// less often, for what the hints can't see (the hourly purge, a socket that dropped without anyone noticing).

import { signedInUser } from "./billing";
import { MACHINE_TOKEN_PREFIX } from "./device";
import type { UserHub } from "./hub";
import { rpc, SupabaseEnv } from "./supabase";
import { bytea, json, sha256 } from "./util";

/** Sent by CLIs that have live updates (cli/live.go), so they poll rarely. CLIs from before poll every 5–15 s, which
 * the database can't afford: their polls are answered here with nothing, without asking it, until they update
 * themselves (they check hourly). Each answer is what that CLI takes as "nothing new". */
export const LIVE_HEADER = "x-agentping-live";
export const OLD_CLI_POLLS: Record<string, unknown> = {
  "POST /v1/alerts/elsewhere": { alerts: [], gone: [], poll_s: 3600 }, // no cursor: it keeps its own
  "POST /v1/sessions/cleared": { cleared: [] },
  "POST /v1/prompts/poll": { prompts: [] },
  "POST /v1/checklist/jobs": { jobs: [] },
};

/** What changed. `alerts`: the alert list (new, handled, archived, renamed); `checklist`: the checklist; `prompts`: remote
 * prompts (one sent to a computer, or a computer reporting how starting it went); `jobs`: checklist sorting waiting for a
 * computer (after Clear checklist). */
export type LiveKind = "alerts" | "checklist" | "prompts" | "jobs";
export const LIVE_KINDS: readonly LiveKind[] = ["alerts", "checklist", "prompts", "jobs"];

/** What each kind of client hears about. A computer shows alerts (its own and other computers') and starts prompts. */
export const HEARS: Record<"app" | "machine", readonly LiveKind[]> = {
  app: ["alerts", "checklist", "prompts"],
  machine: ["alerts", "prompts", "jobs"],
};

/** The subprotocol browsers and the apps ask for. A browser can't set headers on a WebSocket, so the app's access token
 * rides as a second subprotocol, the way Kubernetes does it; it never shows in a URL or a log. */
export const LIVE_PROTOCOL = "agentping";

export type LiveEnv = SupabaseEnv & { USER_HUB?: DurableObjectNamespace<UserHub> };

/** GET /v1/live: a computer connects with its machine token, an app with its access token as a subprotocol. */
export async function handleLive(req: Request, env: LiveEnv): Promise<Response> {
  if (req.headers.get("upgrade")?.toLowerCase() !== "websocket") return json({ error: "expected_websocket" }, 426);
  if (!env.USER_HUB) return json({ error: "not_configured" }, 503);

  const header = req.headers.get("authorization") ?? "";
  const protocols = (req.headers.get("sec-websocket-protocol") ?? "").split(",").map((p) => p.trim()).filter(Boolean);
  let user: string | null = null;
  let kind: "app" | "machine";
  let machine = "";
  if (header.startsWith(`Bearer ${MACHINE_TOKEN_PREFIX}`)) {
    kind = "machine";
    machine = bytea(await sha256(header.slice(7)));
    user = await machineOwner(env, machine);
  } else {
    kind = "app";
    const jwt = protocols.find((p) => p !== LIVE_PROTOCOL);
    if (!protocols.includes(LIVE_PROTOCOL) || !jwt) return json({ error: "unauthorized" }, 401);
    user = (await signedInUser(new Request(req.url, { headers: { authorization: `Bearer ${jwt}` } }), env))?.id ?? null;
  }
  if (!user) return json({ error: "unauthorized" }, 401);

  const headers = new Headers({ upgrade: "websocket", "x-live-kind": kind, "x-live-machine": machine });
  if (protocols.includes(LIVE_PROTOCOL)) headers.set("x-live-protocol", LIVE_PROTOCOL);
  return env.USER_HUB.get(env.USER_HUB.idFromName(user)).fetch("https://hub/live", { headers });
}

/** Tells the user's connected apps and computers that `what` changed. Never throws, and with `ctx` it doesn't hold up
 * the reply: a hint that doesn't arrive only means a client sees the change at its next slow poll. `except` is the
 * socket id (from its hello) of the app that made the change and already shows it; `exceptMachine` the token hash of
 * the computer that did. */
export function notifyUser(env: LiveEnv, ctx: ExecutionContext | undefined, user: string | null | undefined,
  what: LiveKind[], except?: string | null, exceptMachine?: string | null): Promise<void> {
  if (!env.USER_HUB || !user || what.length === 0) return Promise.resolve();
  const p: Promise<void> = env.USER_HUB.get(env.USER_HUB.idFromName(user)).changed(what, except ?? null, exceptMachine ?? null).then(() => {})
    .catch((err) => console.error("live: notify failed", err instanceof Error ? err.message : err));
  if (ctx) {
    ctx.waitUntil(p);
    return Promise.resolve();
  }
  return p;
}

/** Same as notifyUser for a machine route whose RPC doesn't say whose machine it is. */
export async function notifyMachineOwner(env: LiveEnv, ctx: ExecutionContext | undefined, token: string,
  what: LiveKind[]): Promise<void> {
  if (!env.USER_HUB) return;
  const work = (async () => {
    try {
      await notifyUser(env, undefined, await machineOwner(env, bytea(await sha256(token))), what);
    } catch (err) {
      console.error("live: owner lookup failed", err instanceof Error ? err.message : err);
    }
  })();
  if (ctx) ctx.waitUntil(work);
  else await work;
}

// Token hash → owner, for as long as this isolate lives. A token's owner never changes; a revoked one stays in here for
// up to OWNER_TTL, which can only send its old owner a hint.
const owners = new Map<string, { user: string | null; at: number }>();
const OWNER_TTL = 10 * 60_000;
const OWNERS_MAX = 1000;

async function machineOwner(env: SupabaseEnv, tokenHash: string): Promise<string | null> {
  const hit = owners.get(tokenHash);
  if (hit && Date.now() - hit.at < OWNER_TTL) return hit.user;
  const user = await rpc<string | null>(env, "machine_owner", { p_token_hash: tokenHash });
  if (owners.size >= OWNERS_MAX) owners.delete(owners.keys().next().value!);
  if (user) owners.set(tokenHash, { user, at: Date.now() });
  return user;
}
