// The checklist (docs/PLAN.md §3b). After an event is recorded, its session is filed under an item of its project's
// checklist, once. The sorting is done by the AI coding tool on the person's own computer, not here: no AI key, no
// cost to us, and nothing goes to a third party the person doesn't already use.
//
// Only the AI puts work on the list (user's call, 2026-11-23). A CLI that can sort says so with the
// `x-agentping-checklist: local` header on /v1/events. For a new session it gets `checklist` in the reply (the
// session's label and summary, and the project's open items); it has its own Claude Code or Codex read the session's
// log and sends the answer to /v1/checklist/file: an item to join, a new item, or "skip" for a session that isn't a
// piece of work. A CLI that can't sort, a session past the account's daily allowance, or no answer: nothing is filed. With its answer the CLI may send groups of the project's open items
// that are the same work, which are merged into their oldest item. It also sends one or two sentences saying what the
// item is (`description`), which the app shows under the title. If the computer never answers, the claim lapses
// after two minutes and the session's next alert tries again.
//
// Only the person checks items off (set_checklist_item_checked, from the app); nothing here can.

import { ClearEnv, supersedeInItem } from "./clear";
import { rpc, SupabaseEnv } from "./supabase";
import { bytea, clean, json, readJson, sha256 } from "./util";

interface OpenItem { id: string; title: string; description?: string; note?: string; sessions: string[] }

interface ReviewItem extends OpenItem { checked?: boolean }

export interface Claim {
  status: "skip" | "filed" | "busy" | "classify" | "review";
  kind?: "review";
  item?: ReviewItem;
  machine_id?: string;
  tool?: string;
  session_id?: string;
  project?: string;
  label?: string;
  summary?: string | null;
  ai?: boolean;                                  // always true: past the allowance nothing is handed out
  items?: OpenItem[];
}

/** What the CLI needs to sort a new session, for the /v1/events reply. With `kind: "review"`, a session already on
 * `item`, whose AI is asked whether the item now looks done (only for a CLI that says it can, CHECKLIST_REVIEW_HEADER),
 * and, for a CLI that can also move sessions, whether the session has moved on to other work (`items` are then the
 * project's other open items, and `item.checked` says the person already checked it off). */
export interface ChecklistJob {
  kind?: "review";
  item?: ReviewItem;
  tool: string;
  session_id: string;
  project: string;
  label: string;
  summary?: string;
  items: OpenItem[];
}

export const CHECKLIST_HEADER = "x-agentping-checklist";
/** A CLI that can also judge whether an item looks done sends this ("done"); older ones would take a review job for a
 * sort. One that can also tell a session moved on to other work sends "done,move". */
export const CHECKLIST_REVIEW_HEADER = "x-agentping-checklist-review";

export interface ReviewAbilities { done: boolean; move: boolean }

export function reviewAbilities(header: string | null): ReviewAbilities {
  const parts = (header ?? "").split(",").map((p) => p.trim().toLowerCase());
  return { done: parts.includes("done"), move: parts.includes("done") && parts.includes("move") };
}

/** For a CLI that sorts on its computer: the job for the event's session when it needs sorting. Nothing for any other
 * CLI. Never throws: the checklist must not cost an alert. */
export async function fileSession(env: SupabaseEnv, eventId: string, local: boolean,
  review: ReviewAbilities = { done: false, move: false }): Promise<ChecklistJob | undefined> {
  if (!local) return undefined;
  try {
    const args: Record<string, unknown> = { p_event_id: eventId };
    if (review.done) args.p_review = true;
    if (review.move) args.p_move = true;
    const claim = await rpc<Claim>(env, "checklist_claim", args);
    if (claim.status === "review" && claim.item) {
      return {
        kind: "review", item: { ...claim.item, sessions: claim.item.sessions ?? [] }, tool: claim.tool!,
        session_id: claim.session_id!, project: claim.project ?? "", label: claim.label ?? "",
        summary: claim.summary ?? undefined, items: claim.items ?? [],
      };
    }
    if (claim.status !== "classify") return undefined;
    return {
      tool: claim.tool!, session_id: claim.session_id!, project: claim.project ?? "", label: claim.label!,
      summary: claim.summary ?? undefined, items: claim.items ?? [],
    };
  } catch (err) {
    console.error("checklist: filing failed", err instanceof Error ? err.message : err);
  }
  return undefined;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** POST /v1/checklist/file: the computer's answer for one of its own sessions. */
export async function handleChecklistFile(req: Request, env: ClearEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  const tool = clean(body?.tool, 32);
  const session = clean(body?.session_id, 128);
  if (!tool || !session) return json({ error: "invalid_session" }, 400);
  const item = typeof body?.item_id === "string" && UUID.test(body.item_id) ? body.item_id : null;
  const title = clean(body?.title, 120) || null;
  // One or two sentences on what the item is; the database tidies and cuts it to 300 characters.
  const description = clean(body?.description, 600) || null;
  const result = await rpc<{ status: string; item_id?: string }>(env, "checklist_file_from_machine", {
    p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_item_id: item, p_title: title,
    p_description: description, p_skip: body?.skip === true, p_sorted_with: sortedWith(body?.sorted_with),
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status !== "ok" && result.status !== "skipped") return json({ error: result.status }, 404);
  // Open items of the project that the AI says are the same work: each group becomes its oldest item.
  const groups = mergeGroups(body?.merges);
  let merged = 0;
  if (groups.length) {
    const m = await rpc<{ status: string; merged?: number }>(env, "checklist_merge_from_machine", {
      p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_groups: groups,
    });
    merged = m.merged ?? 0;
  }
  // A long session's earlier pieces of work, each its own item keeping the session's alerts from its stretch; the
  // session's item then counts from `since`, when its current work began. Only on the session's first filing.
  let earlier = 0;
  const pieces = earlierPieces(body?.earlier);
  const since = typeof body?.since === "string" && !Number.isNaN(Date.parse(body.since)) ? body.since : null;
  if (result.status === "ok" && pieces.length && since) {
    const e = await rpc<{ status: string; filed?: number }>(env, "checklist_file_earlier_from_machine", {
      p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_since: since, p_pieces: pieces,
      p_current_turns: turnIds(body?.current_turns),
    });
    earlier = e.filed ?? 0;
  }
  // Whether the item it's filed under looks done: a suggestion the app shows, never a check.
  let suggested = false;
  if (result.status === "ok" && typeof body?.done === "boolean") {
    suggested = (await suggest(env, token, tool, session, body.done, body?.done_reason)).suggested === true;
  }
  // What the item is waiting for now, by the AI's reading (tags the person set or took off stay theirs).
  const tags = tagList(body?.tags);
  if (result.status === "ok" && tags) await setTags(env, token, tool, session, tags);
  // Now on an item, the session's alert replaces the item's older "finished" ones from other sessions.
  const superseded = result.status === "ok" ? (await supersedeInItem(env, bytea(await sha256(token)), tool, session)).length : 0;
  return json({ ok: true, item_id: result.item_id ?? null, skipped: result.status === "skipped", merged, suggested,
                superseded, earlier });
}

/** The checklist's tags (checklist_tag_names in the database). */
export const CHECKLIST_TAGS = ["verify", "release", "waiting"] as const;

/** The known tags in `v`, or null when `v` isn't a list (an older CLI that doesn't tag: leave the item's alone). */
export function tagList(v: unknown): string[] | null {
  if (!Array.isArray(v)) return null;
  return [...new Set(v.filter((t): t is string => (CHECKLIST_TAGS as readonly unknown[]).includes(t)))];
}

async function setTags(env: SupabaseEnv, token: string, tool: string, session: string, tags: string[]) {
  await rpc(env, "checklist_tags_from_machine", {
    p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_tags: tags,
  });
}

function suggest(env: SupabaseEnv, token: string, tool: string, session: string, done: boolean, reason: unknown) {
  return sha256(token).then((hash) => rpc<{ status: string; suggested?: boolean }>(env, "checklist_suggest_from_machine", {
    p_token_hash: bytea(hash), p_tool: tool, p_session_id: session, p_done: done,
    p_reason: done ? clean(reason, 400) || null : null,
  }));
}

/** POST /v1/checklist/suggest: the computer's AI, asked again after a later turn of a session already on an item,
 * says whether that item looks done. Only a suggestion: the person checks items off. With `description`, the item's
 * description as now decided (a choice it left open was made). With `move` ({item_id} or
 * {title, description}), the session has moved on to other work and goes to that item from the reviewed turn on; the
 * done judgment is about the item it left, so it's applied first. */
export async function handleChecklistSuggest(req: Request, env: ClearEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  const tool = clean(body?.tool, 32);
  const session = clean(body?.session_id, 128);
  if (!tool || !session || typeof body?.done !== "boolean") return json({ error: "invalid_suggestion" }, 400);
  const result = await suggest(env, token, tool, session, body.done, body?.reason);
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status !== "ok") return json({ error: result.status }, 404);
  // Tags are about the item reviewed, so they go on before any move.
  const tags = tagList(body?.tags);
  if (tags) await setTags(env, token, tool, session, tags);
  const move = body?.move && typeof body.move === "object" ? body.move as Record<string, unknown> : null;
  let moved: { item_id?: string; moved?: boolean } | null = null;
  // Kept on the item, the review may say what the person decided: the item's description is rewritten to it.
  const description = move ? "" : clean(body?.description, 600);
  if (description) {
    await rpc(env, "checklist_describe_from_machine", {
      p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_description: description,
    });
  }
  if (move) {
    const item = typeof move.item_id === "string" && UUID.test(move.item_id) ? move.item_id : null;
    const title = clean(move.title, 120) || null;
    if (item || title) {
      moved = await rpc<{ status: string; item_id?: string; moved?: boolean }>(env, "checklist_move_from_machine", {
        p_token_hash: bytea(await sha256(token)), p_tool: tool, p_session_id: session, p_item_id: item, p_title: title,
        p_description: clean(move.description, 600) || null,
      });
    }
  }
  // On its new item, the session's alerts from the reviewed turn on replace that item's older "finished" ones.
  if (moved?.moved) await supersedeInItem(env, bytea(await sha256(token)), tool, session);
  return json({ ok: true, suggested: result.suggested === true, moved: moved?.moved === true,
                item_id: moved?.moved ? moved.item_id : undefined });
}

/** How the computer sorted the session, kept with it so a strange title can be traced: only known fields, cut short. */
export function sortedWith(v: unknown): Record<string, string | number> | null {
  if (!v || typeof v !== "object") return null;
  const o = v as Record<string, unknown>;
  const out: Record<string, string | number> = {};
  const tool = clean(o.tool, 16);
  if (["claude", "codex", "gemini", "opencode", "cursor"].includes(tool)) out.tool = tool;
  const decision = clean(o.decision, 8);
  if (["join", "new", "skip", "failed"].includes(decision)) out.decision = decision;
  const error = clean(o.error, 300);
  if (error) out.error = error;
  for (const k of ["model", "version"] as const) {
    const t = clean(o[k], 80);
    if (t) out[k] = t;
  }
  for (const k of ["read", "seconds"] as const) {
    const n = o[k];
    if (typeof n === "number" && Number.isFinite(n) && n >= 0) out[k] = Math.min(Math.round(n), 1e7);
  }
  return Object.keys(out).length ? out : null;
}

/** POST /v1/checklist/jobs: this computer's sessions waiting to be sorted (after the checklist was cleared, or a sort
 * that never answered), claimed for it. The watcher asks every few minutes, so sessions are sorted again without
 * waiting for their next alert. */
export async function handleChecklistJobs(env: SupabaseEnv, token: string): Promise<Response> {
  const result = await rpc<{ status: string; jobs?: ChecklistJob[] }>(env, "checklist_pending_jobs", {
    p_token_hash: bytea(await sha256(token)), p_limit: 5,
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  return json({ jobs: (result.jobs ?? []).map((j) => ({ ...j, items: j.items ?? [] })) });
}

/** At most 10 groups of 2 to 20 item ids, each with an optional title and description for the whole. */
export function mergeGroups(v: unknown): { ids: string[]; title: string | null; description: string | null }[] {
  if (!Array.isArray(v)) return [];
  return v.slice(0, 10).flatMap((g) => {
    const raw: unknown[] = Array.isArray(g?.ids) ? g.ids : [];
    const ids = [...new Set(raw.filter((id): id is string => typeof id === "string" && UUID.test(id)))].slice(0, 20);
    return ids.length >= 2
      ? [{ ids, title: clean(g?.title, 120) || null, description: clean(g?.description, 600) || null }]
      : [];
  });
}

/** At most 3 earlier pieces of a session's work: an open item's id or a title, when it began, and whether it looks done. */
export function earlierPieces(v: unknown): Record<string, string | boolean | string[]>[] {
  if (!Array.isArray(v)) return [];
  return v.slice(0, 3).flatMap((p) => {
    if (!p || typeof p !== "object") return [];
    const from = typeof p.from === "string" && !Number.isNaN(Date.parse(p.from)) ? p.from : "";
    const item = typeof p.item_id === "string" && UUID.test(p.item_id) ? p.item_id : "";
    const title = clean(p.title, 120);
    if (!from || (!item && !title)) return [];
    const out: Record<string, string | boolean | string[]> = { from, done: p.done === true };
    const turns = turnIds(p.turns);
    if (turns.length) out.turns = turns;
    if (item) out.item_id = item;
    if (title) out.title = title;
    const description = clean(p.description, 600);
    if (description) out.description = description;
    const reason = p.done === true ? clean(p.done_reason, 200) : "";
    if (reason) out.done_reason = reason;
    return [out];
  });
}

/** The turn ids a piece of work covers (its alerts carry them): at most 500 strings of up to 200 characters. */
export function turnIds(v: unknown): string[] {
  if (!Array.isArray(v)) return [];
  return [...new Set(v.filter((t): t is string => typeof t === "string" && t.length > 0 && t.length <= 200))].slice(0, 500);
}
