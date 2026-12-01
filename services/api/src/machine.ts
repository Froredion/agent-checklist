// Phase 1 hot path: an event sent with a machine token. ingest_event authenticates the token, records the event
// (once per turn), applies the user's rules and returns the verified channels to deliver to. Alerts go out at once,
// unless the user set rules.hold_s: then they wait in the user's UserHub, so one handled at the keyboard meanwhile is
// never sent (PLAN.md §3).
// The UserHub also rate limits each machine and user, and sends that fail are retried from a queue (src/retry.ts).

import { signedInUser, UUID } from "./billing";
import { CHECKLIST_HEADER, CHECKLIST_REVIEW_HEADER, ChecklistJob, fileSession, reviewAbilities } from "./checklist";
import { buildAlertEmail, EmailEnv, sendEmail } from "./email";
import { formatNotification, freeAlertNotice, parseEvent, SessionEvent } from "./events";
import type { UserHub } from "./hub";
import { clearOnPhones, supersedeInItem } from "./clear";
import { notifyUser } from "./live";
import { sendExpoPush } from "./push";
import { retryLater, RetryEnv } from "./retry";
import { patch, rpc, SupabaseEnv } from "./supabase";
import { unsubscribeUrl, UnsubscribeEnv } from "./unsubscribe";
import { bytea, clean, json, readJson, sha256 } from "./util";

export type MachineEnv = SupabaseEnv & EmailEnv & UnsubscribeEnv & RetryEnv & {
  EXPO_PUSH_URL: string;
  USER_HUB?: DurableObjectNamespace<UserHub>;
  RATE_PER_MACHINE_H?: string;                   // alerts per hour; defaults in src/hub.ts
  RATE_PER_USER_H?: string;
};

export interface Channel { id: string; kind: string; address: string }

// What the hold keeps until it's time to send: everything delivery needs, so nothing is looked up again.
export interface Delivery {
  event_id: string;
  event: SessionEvent;
  channels: Channel[];
  origin: string;
}

interface Ingested {
  status: "unauthorized" | "deduped" | "filtered" | "no_alerts_left" | "accepted";
  event_id?: string;
  machine_name?: string;
  user_id?: string;
  hold_s?: number;
  channels?: Channel[];
  resolved_ids?: string[];                       // needs_input alerts this `finished` resolved
  session_note?: string | null;                  // the user's note on the session, if any
  finished_off?: boolean;                        // the user turned off "finished" alerts
}

export async function handleMachineEvent(req: Request, env: MachineEnv, token: string, ctx?: ExecutionContext)
  : Promise<Response> {
  const body = await readJson(req);
  const draft = body && parseEvent(body, "-");
  if (!draft) return json({ error: "invalid_event" }, 400);

  const tokenHash = bytea(await sha256(token));
  const result = await rpc<Ingested>(env, "ingest_event", {
    p_token_hash: tokenHash,
    p_tool: draft.tool, p_type: draft.type, p_project: draft.project ?? null,
    p_session_id: draft.session_id ?? null, p_session_label: draft.session_label ?? null,
    p_turn_id: draft.turn_id ?? null, p_duration_s: draft.duration_s ?? null, p_summary: draft.summary ?? null,
    p_app: draft.app ?? null, p_tab: draft.tab ?? null, p_link: draft.link ?? null,
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status === "deduped") return json({ ok: true, deduped: true }, 202);
  // The user's apps and other computers show the new alert (src/live.ts), once it's on the checklist where it goes.
  const tell = () => notifyUser(env, undefined, result.user_id, ["alerts", "checklist"], null, tokenHash);
  // File the session on the checklist, whatever the rules did with the alert (docs/PLAN.md §3b). A CLI that sorts
  // sessions on its computer needs the job in this reply; for an older one it's done after replying.
  let checklist: ChecklistJob | undefined;
  if (result.event_id && req.headers.get(CHECKLIST_HEADER) === "local") {
    checklist = await fileSession(env, result.event_id, true, reviewAbilities(req.headers.get(CHECKLIST_REVIEW_HEADER)));
    if (ctx) ctx.waitUntil(tell());
    else await tell();
  } else {
    const filed = (result.event_id ? fileSession(env, result.event_id, false) : Promise.resolve()).then(tell);
    if (ctx) ctx.waitUntil(filed);
    else await filed;
  }
  await clearOnPhones(env, result.user_id!, result.resolved_ids ?? []);
  // A session already on a checklist item: this alert replaces the item's older "finished" ones from other sessions.
  // After the reply when it can be: nothing here changes what's sent for this alert.
  if (result.event_id && draft.session_id) {
    const superseding = supersedeInItem(env, tokenHash, draft.tool, draft.session_id);
    if (ctx) ctx.waitUntil(superseding);
    else await superseding;
  }
  // finished_off tells the CLI, which shows its own notification on the computer, what the user chose in the app.
  const reply = (fields: Record<string, unknown>) =>
    json({ ok: true, event_id: result.event_id, finished_off: result.finished_off, checklist, ...fields }, 202);
  if (result.status === "filtered") return reply({ filtered: true });
  // The free alerts are used up and there's no seat: the alert is in the app's list, and nothing is sent.
  if (result.status === "no_alerts_left") return reply({ no_alerts_left: true });

  const event = { ...draft, machine: result.machine_name!, session_note: result.session_note ?? undefined };
  const channels = result.channels ?? [];
  const delivery: Delivery = { event_id: result.event_id!, event, channels, origin: new URL(req.url).origin };

  // iMessage goes out from the user's own Mac: hand it back for the CLI to send (docs/PLAN.md §4.3).
  const { title, body: text } = formatNotification(event);
  const local = channels.filter((c) => c.kind === "imessage").map((c) => ({ kind: c.kind, to: c.address, title, body: text }));

  const hold = result.hold_s ?? 0;
  if (env.USER_HUB) {
    const hub = env.USER_HUB.get(env.USER_HUB.idFromName(result.user_id!));
    // The event is recorded either way, so a limited alert still shows in the app's list; it just isn't sent.
    // The CLI takes the 202 as done and doesn't retry it.
    if (!(await hub.admit(tokenHash, limits(env)))) {
      console.warn("rate limited", result.user_id);
      return reply({ rate_limited: true });
    }
    if (hold > 0) {
      await hub.hold(delivery, hold);
      return reply({ held_s: hold, local });
    }
  }
  const [claimed] = await claim(env, [delivery]);
  if (!claimed) return reply({ no_alerts_left: true, local });
  const { emailed, pushed, retrying } = await deliverOrRetry(env, claimed);
  return reply({ emailed, pushed, retrying, local });
}

// Of these deliveries, the ones to send now: alerts resolved meanwhile are dropped, and without a seat each one uses
// a free alert (claim_alerts counts them), so one past the month's 1,000th is dropped too. The last few free ones say so.
export async function claim(env: MachineEnv, deliveries: Delivery[]): Promise<Delivery[]> {
  if (deliveries.length === 0) return [];
  const claimed = await rpc<{ id: string; free_left: number | null }[]>(env, "claim_alerts",
    { p_ids: deliveries.map((d) => d.event_id) });
  const left = new Map(claimed.map((c) => [c.id, c.free_left]));
  return deliveries.filter((d) => left.has(d.event_id)).map((d) => {
    const notice = freeAlertNotice(left.get(d.event_id));
    return notice ? { ...d, event: { ...d.event, notice } } : d;
  });
}

// The user is back at a session: its open alerts are handled, and any still held won't be sent.
export async function handleResolve(req: Request, env: MachineEnv, token: string, ctx?: ExecutionContext)
  : Promise<Response> {
  const body = await readJson(req);
  const tool = clean(body?.tool, 32) || "claude";
  const session = clean(body?.session_id, 128);
  if (!session) return json({ error: "invalid_session" }, 400);
  const tokenHash = bytea(await sha256(token));
  const result = await rpc<{ status: string; resolved?: number; resolved_ids?: string[]; user_id?: string }>(
    env, "resolve_session", { p_token_hash: tokenHash, p_tool: tool, p_session_id: session });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  const cleared = await clearOnPhones(env, result.user_id!, result.resolved_ids ?? []);
  // Most resolves (every prompt and tool call) find nothing open; only real changes wake the user's hub.
  if ((result.resolved ?? 0) > 0 || (result.resolved_ids ?? []).length > 0) {
    await notifyUser(env, ctx, result.user_id, ["alerts", "checklist"], null, tokenHash);
  }
  return json({ ok: true, resolved: result.resolved ?? 0, cleared });
}

/** POST /v1/sessions/name: the computer's AI named one of its sessions (docs/PLAN.md §3c); its alerts take the name. */
export async function handleSessionName(req: Request, env: MachineEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  const tool = clean(body?.tool, 32);
  const session = clean(body?.session_id, 128);
  const name = clean(body?.name, 120);
  if (!tool || !session || !name) return json({ error: "invalid_name" }, 400);
  const result = await rpc<{ status: string; renamed?: number }>(env, "rename_session_from_machine", {
    p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_name: name,
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status !== "ok") return json({ error: result.status }, 400);
  return json({ ok: true, renamed: result.renamed ?? 0 });
}

/** POST /v1/sessions/running: which of the computer's sessions are working right now (docs/PLAN.md §3b), the whole set
 * each time; an empty list says none. The checklist shows an item as running while one of its sessions is. */
export async function handleSessionsRunning(req: Request, env: MachineEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  if (!Array.isArray(body?.sessions) || body.sessions.length > 200) return json({ error: "invalid_sessions" }, 400);
  const sessions = [];
  for (const s of body.sessions) {
    const tool = clean(s?.tool, 32);
    const session = clean(s?.session_id, 128);
    if (!tool || !session) continue;
    const since = typeof s?.since === "string" && !Number.isNaN(Date.parse(s.since))
      ? new Date(s.since).toISOString() : undefined;
    sessions.push({ tool, session_id: session, since });
  }
  const result = await rpc<{ status: string; running?: number }>(env, "report_running_from_machine", {
    p_token_hash: bytea(await sha256(token)), p_sessions: sessions,
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status !== "ok") return json({ error: result.status }, 400);
  return json({ ok: true, running: result.running ?? 0 });
}

// The app archived these alerts: tell the user's other phones to remove their notifications. The app has already
// written archived_at itself, and removed its own. An id that isn't the user's only reaches their own phones, where
// it matches nothing, so the ids aren't looked up.
export async function handleAlertsCleared(req: Request, env: MachineEnv, ctx?: ExecutionContext): Promise<Response> {
  const user = await signedInUser(req, env);
  if (!user) return json({ error: "not_signed_in" }, 401);
  const body = await readJson(req, LIST_BODY_BYTES);
  if (!body) return json({ error: "invalid_body" }, 400);
  const ids = Array.isArray(body?.event_ids)
    ? body.event_ids.filter((id): id is string => typeof id === "string" && UUID.test(id)).slice(0, MAX_CLEARED) : [];
  const except = typeof body?.except_channel === "string" && UUID.test(body.except_channel) ? body.except_channel : null;
  // And the user's other apps and computers (src/live.ts); `live_id` is this app's own socket, which shows it already.
  const liveId = typeof body.live_id === "string" && UUID.test(body.live_id) ? body.live_id : null;
  await notifyUser(env, ctx, user.id, ["alerts", "checklist"], liveId);
  return json({ ok: true, cleared: await clearOnPhones(env, user.id, ids, except) });
}

// agentping watch asks which of the sessions it's showing notifications for were archived (docs/PLAN.md §3).
export async function handleSessionsCleared(req: Request, env: MachineEnv, token: string): Promise<Response> {
  const body = await readJson(req, LIST_BODY_BYTES);
  if (!body) return json({ error: "invalid_body" }, 400);
  const sessions = Array.isArray(body?.sessions)
    ? body.sessions.slice(0, MAX_SESSIONS_ASKED).map((s: { tool?: unknown; session_id?: unknown }) =>
        ({ tool: clean(s?.tool, 32), session_id: clean(s?.session_id, 128) })).filter((s) => s.tool && s.session_id)
    : [];
  const result = await rpc<{ status: string; cleared?: unknown[] }>(env, "cleared_sessions",
    { p_token_hash: bytea(await sha256(token)), p_sessions: sessions });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  return json({ cleared: result.cleared ?? [] });
}

// agentping watch asks for the alerts of the account's other computers, to show them on this one too, and which of the
// ones it shows are no longer open (docs/PLAN.md §4.4). `since` is the cursor from its last answer.
export async function handleAlertsElsewhere(req: Request, env: MachineEnv, token: string): Promise<Response> {
  const body = await readJson(req, LIST_BODY_BYTES);
  if (!body) return json({ error: "invalid_body" }, 400);
  const since = typeof body.since === "string" && !Number.isNaN(Date.parse(body.since))
    ? new Date(body.since).toISOString() : null;
  const shown = Array.isArray(body.shown)
    ? body.shown.filter((id: unknown): id is string => typeof id === "string" && UUID.test(id)).slice(0, MAX_SHOWN_ELSEWHERE)
    : [];
  const result = await rpc<{ status: string; cursor?: string; alerts?: unknown[]; gone?: string[]; poll_s?: number }>(
    env, "alerts_elsewhere", { p_token_hash: bytea(await sha256(token)), p_since: since, p_shown: shown });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  return json({ cursor: result.cursor, alerts: result.alerts ?? [], gone: result.gone ?? [], poll_s: result.poll_s ?? 15 });
}

const MAX_SHOWN_ELSEWHERE = 100;
const MAX_CLEARED = 200;
const MAX_SESSIONS_ASKED = 100;
const LIST_BODY_BYTES = 24 * 1024;               // room for either list; the usual limit holds about 50 ids
function limits(env: MachineEnv): { machine?: number; user?: number } {
  const n = (v?: string) => (v && Number(v) > 0 ? Number(v) : undefined);
  return { machine: n(env.RATE_PER_MACHINE_H), user: n(env.RATE_PER_USER_H) };
}

// Sends now, and queues whatever failed for a retry.
export async function deliverOrRetry(env: MachineEnv, d: Delivery) {
  const sent = await deliver(env, d, { firstTry: true });
  const retrying = sent.failed.length ? await retryLater(env, { ...d, channels: sent.failed }, 1) : 0;
  return { ...sent, retrying };
}

// Email and push to the alert's remote channels. `failed` holds the channels worth trying again. On the first try
// the emails are counted against the user's caps (claim_emails); a retry resends ones already counted.
export async function deliver(env: MachineEnv, d: Delivery, opts: { firstTry?: boolean } = {}):
    Promise<{ emailed: number; pushed: number; failed: Channel[] }> {
  const { event, channels } = d;
  const { title, body: text } = formatNotification(event);

  // Every email carries a working unsubscribe link, so without the signing secret nothing is sent.
  let emails = env.UNSUBSCRIBE_SECRET ? channels.filter((c) => c.kind === "email") : [];
  let emailEvent = event;
  if (emails.length && opts.firstTry) {
    const claim = await claimEmails(env, d.event_id, emails.length);
    if (claim.allowed < emails.length) console.warn("email capped", d.event_id, emails.length - claim.allowed);
    emails = emails.slice(0, claim.allowed);
    if (claim.capped) emailEvent = { ...event, notice: emailCapNotice(claim.capped) };
  }
  const sent = await Promise.all(emails.map(async (c) =>
    sendEmail(env, c.address, buildAlertEmail(emailEvent, await unsubscribeUrl(d.origin, env.UNSUBSCRIBE_SECRET!, c.id), env.APP_URL))));

  // Phones signed in to the app. A dead token disables its channel; the app re-registers on its next start.
  const phones = channels.filter((c) => c.kind === "expo");
  const pushed = await sendExpoPush(env.EXPO_PUSH_URL, phones.map((c) => ({
    to: c.address, title, body: text,
    data: { event_id: d.event_id, type: event.type, session_id: event.session_id,
            session_label: event.session_label, session_note: event.session_note, project: event.project,
            link: event.link },
  })));
  if (pushed.error) console.error("push failed", pushed.error.status, pushed.error.detail.slice(0, 200));
  if (pushed.rejected.length) console.error("push rejected", pushed.rejected.join(", "));
  const dead = phones.filter((c) => pushed.dead.includes(c.address)).map((c) => c.id);
  if (dead.length) {
    await patch(env, "channels", `id=in.(${dead.join(",")})`, { disabled_at: new Date().toISOString() });
  }
  const failed = [...emails.filter((_, i) => !sent[i]), ...phones.filter((c) => pushed.retry.includes(c.address))];
  return { emailed: sent.filter(Boolean).length, pushed: pushed.delivered, failed };
}

// How many of an alert's emails may go out under the user's daily and monthly caps (docs/PLAN.md §4.1). If the
// database can't say, none do: email is the channel that costs money, and push still goes out.
async function claimEmails(env: MachineEnv, eventId: string, count: number):
    Promise<{ allowed: number; capped: "day" | "month" | null }> {
  try {
    return await rpc(env, "claim_emails", { p_event_id: eventId, p_count: count });
  } catch (e) {
    console.error("claim_emails failed", eventId, String(e).slice(0, 200));
    return { allowed: 0, capped: null };
  }
}

function emailCapNotice(capped: "day" | "month"): string {
  return capped === "day"
    ? "That's today's last email alert (200 a day). Alerts keep coming to the app; email resumes tomorrow (UTC)."
    : "That's this month's last email alert (2,000 a month). Alerts keep coming to the app; email resumes next month.";
}

// Remote prompts (docs/PLAN.md §3a). The watcher of a computer with them turned on polls here with the folders it
// allows (null turns them off), and gets the prompts sent to it from the app.
export async function handlePromptsPoll(req: Request, env: MachineEnv, token: string): Promise<Response> {
  const body = await readJson(req, LIST_BODY_BYTES);
  if (!body) return json({ error: "invalid_body" }, 400);
  const folders = Array.isArray(body.folders)
    ? body.folders.slice(0, MAX_REMOTE_FOLDERS).map((f: unknown) => clean(f, 1024)).filter(Boolean)
    : null;
  const result = await rpc<{ status: string; prompts?: unknown[] }>(env, "claim_remote_prompts",
    { p_token_hash: bytea(await sha256(token)), p_folders: folders });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  return json({ prompts: result.prompts ?? [] });
}

// How starting a prompt's session went: its claude.ai link, or why it didn't start.
export async function handlePromptsReport(req: Request, env: MachineEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  const id = clean(body?.id, 36);
  if (!id || !UUID.test(id)) return json({ error: "invalid_body" }, 400);
  const result = await rpc<{ status: string }>(env, "report_remote_prompt", {
    p_token_hash: bytea(await sha256(token)), p_id: id,
    p_link: clean(body?.link, 512) || null, p_error: clean(body?.error, 500) || null,
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status === "not_found") return json({ error: "not_found" }, 404);
  return json({ ok: true });
}

const MAX_REMOTE_FOLDERS = 50;
