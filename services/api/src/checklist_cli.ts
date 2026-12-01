// The checklist from the CLI (docs/PLAN.md §3b): `agentping checklist list|add`, for when the computer's AI didn't put
// a piece of work on the list and the person, or a session they ask, adds it. Machine token only. Nothing here checks
// an item off; only the person does, in the app.

import { ClearEnv, supersedeInItem } from "./clear";
import { rpc, SupabaseEnv } from "./supabase";
import { bytea, clean, json, readJson, sha256 } from "./util";

/** POST /v1/checklist/items: the account's open items, of one project when `project` is a string ("" is "no project"). */
export async function handleChecklistItems(req: Request, env: SupabaseEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  const project = typeof body?.project === "string" ? clean(body.project, 200) : null;
  const result = await rpc<{ status: string; items?: unknown[] }>(env, "checklist_list_from_machine", {
    p_token_hash: bytea(await sha256(token)), p_project: project,
  });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  return json({ items: result.items ?? [] });
}

/** POST /v1/checklist/add: an open item of a project ({project, title, description}), and the calling session
 * ({tool, session_id}) put on it; with `move`, taken off another item it's on. */
export async function handleChecklistAdd(req: Request, env: ClearEnv, token: string): Promise<Response> {
  const body = await readJson(req);
  const title = clean(body?.title, 120);
  if (!title) return json({ error: "invalid_title" }, 400);
  const tool = clean(body?.tool, 32) || null;
  const session = clean(body?.session_id, 128) || null;
  const hash = bytea(await sha256(token));
  const result = await rpc<{ status: string; session?: string } & Record<string, unknown>>(
    env, "checklist_add_from_machine", {
      p_token_hash: hash, p_project: clean(body?.project, 200), p_title: title,
      p_description: clean(body?.description, 600) || null, p_tool: tool && session ? tool : null,
      p_session_id: tool && session ? session : null, p_move: body?.move === true,
    });
  if (result.status === "unauthorized") return json({ error: "unauthorized" }, 401);
  if (result.status === "too_many") return json({ error: "too_many" }, 429);
  if (result.status !== "ok") return json({ error: result.status }, 400);
  // As when the AI files it: the session's alert replaces the item's older "finished" ones from other sessions.
  if (tool && session && (result.session === "filed" || result.session === "moved")) {
    await supersedeInItem(env, hash, tool, session);
  }
  const { status: _status, ...rest } = result;
  return json({ ok: true, ...rest });
}
