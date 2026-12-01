// Alerts dealt with somewhere else: the silent push that takes their notifications off the user's phones, and the
// checklist rule that a newer alert on an item replaces the item's older "finished" ones (docs/PLAN.md §3, §3b).

import { notifyUser, LiveEnv } from "./live";
import { sendExpoPush } from "./push";
import { rpc, SupabaseEnv } from "./supabase";

export type ClearEnv = SupabaseEnv & LiveEnv & { EXPO_PUSH_URL: string };

const CLEAR_PUSH_IDS = 50;                       // well inside the 4 KB push limit

// A silent push telling the user's phones to remove the notifications of alerts they dealt with elsewhere
// (docs/PLAN.md §3). Best effort: iOS may delay or drop background pushes, and the app clears them when it opens.
export async function clearOnPhones(env: ClearEnv, userId: string, eventIds: string[], except: string | null = null):
    Promise<number> {
  if (eventIds.length === 0) return 0;
  const phones = await rpc<string[]>(env, "push_addresses", { p_user_id: userId, p_except: except });
  const batches: string[][] = [];
  for (let i = 0; i < eventIds.length; i += CLEAR_PUSH_IDS) batches.push(eventIds.slice(i, i + CLEAR_PUSH_IDS));
  const sent = await sendExpoPush(env.EXPO_PUSH_URL, batches.flatMap((event_ids) => phones.map((to) => ({
    to, silent: true, data: { kind: "clear", event_ids },
  }))));
  if (sent.error) console.error("clear push failed", sent.error.status, sent.error.detail.slice(0, 200));
  return sent.delivered;
}

/** The session's newest alert on its checklist item replaces the item's older open "finished" alerts from other
 * sessions (checklist_supersede_from_machine), and their notifications go. Returns the alerts it resolved. Never
 * throws: this must not cost an alert or a sort. */
export async function supersedeInItem(env: ClearEnv, tokenHash: string, tool: string, session: string):
    Promise<string[]> {
  try {
    const r = await rpc<{ status: string; resolved_ids?: string[]; user_id?: string }>(
      env, "checklist_supersede_from_machine", { p_token_hash: tokenHash, p_tool: tool, p_session_id: session });
    const ids = r.resolved_ids ?? [];
    if (ids.length && r.user_id) {
      await clearOnPhones(env, r.user_id, ids);
      await notifyUser(env, undefined, r.user_id, ["alerts", "checklist"]);
    }
    return ids;
  } catch (err) {
    console.error("checklist: supersede failed", err instanceof Error ? err.message : err);
    return [];
  }
}
