import { formatDuration, rememberAlerts, type AlertEvent } from './alerts';
import { supabase } from './supabase';

/** Checked items are deleted this long after they were checked (purge_old_events). */
export const CHECKED_DAYS = 4;

export type ChecklistSession = {
  tool: string;
  session_id: string;
  label: string | null;
  machine: string;
  active_at: string;
  /** The session's newest alert while it's still kept; null once purged. */
  event_id: string | null;
  event_type: 'finished' | 'needs_input' | 'failed' | null;
  /** The session's newest alert still kept from any of its stretches (another item's, after it moved on), so the row
   * opens something once this stretch's alerts are purged; absent from servers before 20261130000000. */
  latest_event_id?: string | null;
  /** The newest session link among its kept alerts; absent from older servers. */
  link?: string | null;
  /** That alert hasn't been handled or archived. */
  open: boolean;
  /** When the session moved on from this item to other work; its alerts from then on are on that item. Null or absent
   * for a session still on it. */
  moved_at?: string | null;
  /** When its running turn started, while its computer says it's working right now; null or absent otherwise. */
  running_since?: string | null;
};

export type ChecklistItem = {
  id: string;
  project: string;
  title: string;
  /** What the item is, in one or two sentences from the computer's AI; null for items made without it. */
  description: string | null;
  /** The newest summary among its sessions' alerts, shown when there's no description. */
  summary: string | null;
  created_at: string;
  active_at: string;
  checked_at: string | null;
  /** When the computer's AI last said the item looks done; null when it hasn't, or the person answered it. Only a
   * suggestion: the person checks items off. */
  done_suggested_at?: string | null;
  /** Its one-sentence reason. */
  done_reason?: string | null;
  /** The person's own note on the item (set_checklist_item_note); the computer's AI reads it but never writes it. */
  note?: string | null;
  /** What it's waiting for (CHECKLIST_TAGS), and who decided: 'ai' or 'person' when on, 'off' when the person took it
   * off. Absent from servers before tags. */
  tags?: Partial<Record<ChecklistTag, 'ai' | 'person' | 'off'>>;
  /** The person renamed it, so the AI keeps that title. */
  renamed?: boolean;
  /** When the earliest of its running sessions started its turn; null or absent when none is running (or the server is
   * from before it). */
  running_since?: string | null;
  sessions: ChecklistSession[];
  /** Alerts still kept from its sessions (Free keeps alerts 24 hours, a seat 30 days). */
  alerts: number;
};

/** A project's items in order: open ones by the person's priority, then the rest of the open ones oldest first, then
 * checked ones. `open` counts the open items, which come first. `ranks` gives each open item the person ranked its
 * place (1 is the top); unranked and checked items aren't in it. */
export type ChecklistProject = { project: string; items: ChecklistItem[]; open: number; ranks: Map<string, number> };

/** How many of a project's ranked items carry a badge: #1, #2, #3. */
export const TOP_RANKS = 3;

/** Every item, open ones oldest first, then checked ones oldest first (my_checklist). */
export async function loadChecklist(): Promise<{ data: ChecklistItem[] | null; error: string | null }> {
  const started = ++loadsStarted;
  const { data, error } = await supabase.rpc('my_checklist');
  if (error) return { data: null, error: error.message };
  lastChecklist = withPendingChecks((data ?? []) as ChecklistItem[], started);
  return { data: lastChecklist, error: null };
}

// Marking done (or reopening) shows at once, but a load already on its way when it was pressed can come back with the
// item as it was before, which put the tick back off: a few seconds later if another load followed, or not at all.
// So each check is laid over every load that could have read the database before the write: those started while it
// was on its way, or before it. A load started after the write finished has the server's word, and ends it.
let loadsStarted = 0;
const pendingChecks = new Map<string, { checked: boolean; at: string; settledAfter: number | null }>();

function withPendingChecks(list: ChecklistItem[], started: number): ChecklistItem[] {
  for (const [id, p] of pendingChecks) if (p.settledAfter !== null && started > p.settledAfter) pendingChecks.delete(id);
  if (pendingChecks.size === 0) return list;
  return list.map((i) => {
    const p = pendingChecks.get(i.id);
    if (!p || !!i.checked_at === p.checked) return i;
    return { ...i, checked_at: p.checked ? p.at : null, done_suggested_at: null };
  });
}

// The last answers, kept in memory so an item's page opens at once with what the list already showed, and refreshes
// behind it. my_checklist builds every item, so waiting for it before drawing one took seconds.
let lastChecklist: ChecklistItem[] | null = null;
const lastItemAlerts = new Map<string, AlertEvent[]>();

/** The checklist as last loaded, with every change made here since laid over it (checks, renames, notes, tags), or
 * null before the first load. The list shows this the moment it's back on screen: its own reload builds the whole
 * checklist and takes seconds, and until then it showed what it had before an item's page changed it. */
export function cachedChecklist(): ChecklistItem[] | null {
  return lastChecklist;
}

/** Lays a change this app just saved over the cached checklist. */
function patchCached(id: string, patch: Partial<ChecklistItem>) {
  if (lastChecklist) lastChecklist = lastChecklist.map((i) => (i.id === id ? { ...i, ...patch } : i));
}

/** The item as the last checklist load had it, or null if it hasn't been loaded. */
export function cachedItem(id: string): ChecklistItem | null {
  return lastChecklist?.find((i) => i.id === id) ?? null;
}

/** The item's alerts from the last time its page loaded them, or null. */
export function cachedItemAlerts(id: string): AlertEvent[] | null {
  return lastItemAlerts.get(id) ?? null;
}

/** One item's alerts, newest first, handled and archived ones included (checklist_item_alerts). */
export async function loadItemAlerts(id: string): Promise<{ data: AlertEvent[] | null; error: string | null }> {
  const { data, error } = await supabase.rpc('checklist_item_alerts', { p_item_id: id });
  if (error) return { data: null, error: error.message };
  const alerts = rememberAlerts((data ?? []) as AlertEvent[]);
  lastItemAlerts.set(id, alerts);
  return { data: alerts, error: null };
}

/** Only the person checks items off; this is the one way in. */
export async function setChecked(id: string, checked: boolean): Promise<string | null> {
  const mine = { checked, at: new Date().toISOString(), settledAfter: null as number | null };
  pendingChecks.set(id, mine);
  if (lastChecklist) lastChecklist = withPendingChecks(lastChecklist, loadsStarted);
  const { error } = await supabase.rpc('set_checklist_item_checked', { p_item_id: id, p_checked: checked });
  // A later press on the same item replaced this one: that one decides.
  if (pendingChecks.get(id) === mine) {
    if (error) pendingChecks.delete(id);
    else mine.settledAfter = loadsStarted;
  }
  return error?.message ?? null;
}

/** Longest item title the database takes. */
export const ITEM_TITLE_MAX = 120;

/** Renames the item; the computer's AI won't change a title the person set. Returns the title as stored. */
export async function renameItem(id: string, title: string): Promise<{ title: string } | { error: string }> {
  const { data, error } = await supabase.rpc('rename_checklist_item', { p_item_id: id, p_title: title });
  if (error) return { error: error.message };
  patchCached(id, { title: data as string });
  return { title: data as string };
}

/** The AI's "looks done" for an open item, or null. Not while a session on it is running: that work isn't done yet, and
 * the turn's review will say again once it ends. */
export function doneSuggestion(item: ChecklistItem): { reason: string | null } | null {
  if (item.checked_at || !item.done_suggested_at || item.running_since) return null;
  return { reason: item.done_reason?.trim() || null };
}

/** The person disagrees with "looks done": the hint goes until the AI says so again after a later turn. */
export async function dismissSuggestion(id: string): Promise<string | null> {
  const { error } = await supabase.rpc('dismiss_checklist_suggestion', { p_item_id: id });
  if (!error) patchCached(id, { done_suggested_at: null });
  return error?.message ?? null;
}

/** Removes checked items now instead of CHECKED_DAYS after: one, or every checked item when no id is given. Open items
 * are never removed this way (remove_checked_items). */
export async function removeChecked(id?: string): Promise<string | null> {
  const { error } = await supabase.rpc('remove_checked_items', id ? { p_item_id: id } : {});
  return error?.message ?? null;
}

/** Longest item note the database takes. */
export const ITEM_NOTE_MAX = 1000;

/** Sets the item's note, or clears it when empty. Returns the note as stored, or an error message. */
export async function setItemNote(id: string, note: string): Promise<{ note: string | null } | { error: string }> {
  const { data, error } = await supabase.rpc('set_checklist_item_note', { p_item_id: id, p_note: note });
  if (error) return { error: error.message };
  patchCached(id, { note: (data as string | null) ?? null });
  return { note: (data as string | null) ?? null };
}

/** Tags on an item: what it's waiting for. The person and the computer's AI both set them; the person's choice always
 * wins (the AI never puts back one they took off, or takes off one they put on). */
export const CHECKLIST_TAGS = [
  { tag: 'verify', label: 'Waiting to verify', short: 'Verify', icon: '⏳' },
  { tag: 'release', label: 'Needs a release', short: 'Release', icon: '🚀' },
  { tag: 'waiting', label: 'Waiting on someone', short: 'Waiting', icon: '🙋' },
] as const;
export type ChecklistTag = (typeof CHECKLIST_TAGS)[number]['tag'];

/** Turns a tag on or off as the person's choice. Returns the item's tags, or an error message. */
export async function setItemTag(
  id: string,
  tag: ChecklistTag,
  on: boolean,
): Promise<{ tags: NonNullable<ChecklistItem['tags']> } | { error: string }> {
  const { data, error } = await supabase.rpc('set_checklist_item_tag', { p_item_id: id, p_tag: tag, p_on: on });
  if (error) return { error: error.message };
  patchCached(id, { tags: (data ?? {}) as NonNullable<ChecklistItem['tags']> });
  return { tags: (data ?? {}) as NonNullable<ChecklistItem['tags']> };
}

/** The line or two under an item's title: its description, else what its newest alert said. */
export function itemBlurb(item: ChecklistItem): string | null {
  return item.description?.trim() || item.summary?.trim() || null;
}

/** Items matching a search: every word of `query` appears somewhere in the item's title, note, description, newest
 * summary, project, tags (by label or short name), session names or computers, ignoring case and accents. An empty
 * query matches everything. */
export function searchChecklist(items: ChecklistItem[], query: string): ChecklistItem[] {
  const words = fold(query).split(/\s+/).filter(Boolean);
  if (words.length === 0) return items;
  return items.filter((item) => {
    const tags = CHECKLIST_TAGS.filter((t) => item.tags?.[t.tag] === 'ai' || item.tags?.[t.tag] === 'person');
    const text = fold(
      [
        item.title,
        item.note,
        item.description,
        item.summary,
        item.project || 'No project',
        ...tags.flatMap((t) => [t.label, t.short]),
        ...item.sessions.flatMap((s) => [s.label, s.machine]),
      ]
        .filter(Boolean)
        .join('\n'),
    );
    return words.every((w) => text.includes(w));
  });
}

function fold(s: string): string {
  return s.normalize('NFD').replace(/[̀-ͯ]/g, '').toLowerCase();
}

/** Starts the checklist over: every item goes, checked or not. Alerts stay; each session is filed again on its next
 * alert (clear_my_checklist). */
export async function clearChecklist(): Promise<string | null> {
  const { error } = await supabase.rpc('clear_my_checklist');
  return error?.message ?? null;
}

/** The person's own project order, highest priority first; empty for the automatic one (my_checklist_project_order). */
export async function loadProjectOrder(): Promise<{ data: string[] | null; error: string | null }> {
  const { data, error } = await supabase.rpc('my_checklist_project_order');
  if (error) return { data: null, error: error.message };
  return { data: (data ?? []) as string[], error: null };
}

/** Saves the project order, or goes back to the automatic one with an empty list (set_checklist_project_order). */
export async function saveProjectOrder(projects: string[]): Promise<string | null> {
  const { error } = await supabase.rpc('set_checklist_project_order', { p_projects: projects });
  return error?.message ?? null;
}

/** The saved order after dragging the entry at place `from` to place `to` among the ones on screen (`shown`, in their
 * current order): projects, or one project's open items. Every entry on screen gets a place, so nothing jumps around
 * afterwards; ranked entries that aren't on screen right now (a cleared checklist, other projects' items, checked items)
 * keep theirs after them, so their rank comes back with them. */
export function movedOrder(shown: string[], saved: string[], from: number, to: number, max = 100): string[] {
  const next = [...shown];
  if (from >= 0 && from < shown.length) {
    const [entry] = next.splice(from, 1);
    next.splice(Math.max(0, Math.min(next.length, to)), 0, entry);
  }
  return [...next, ...saved.filter((p) => !shown.includes(p))].slice(0, max);
}

/** Most item ids the item order keeps (set_checklist_item_order). */
const ITEM_ORDER_MAX = 500;

/** The person's own item priority, highest first; empty for the automatic order (my_checklist_item_order). */
export async function loadItemOrder(): Promise<{ data: string[] | null; error: string | null }> {
  const { data, error } = await supabase.rpc('my_checklist_item_order');
  if (error) return { data: null, error: error.message };
  lastItemOrder = (data ?? []) as string[];
  return { data: lastItemOrder, error: null };
}

/** Saves the item priority, or goes back to the automatic order with an empty list (set_checklist_item_order). */
export async function saveItemOrder(ids: string[]): Promise<string | null> {
  const { error } = await supabase.rpc('set_checklist_item_order', { p_items: ids });
  if (!error) lastItemOrder = ids;
  return error?.message ?? null;
}

let lastItemOrder: string[] = [];

/** The item order as last loaded or saved here. */
export function cachedItemOrder(): string[] {
  return lastItemOrder;
}

/** The item order after dragging the open item at place `from` to `to` within `project` (`p`, as on screen). */
export function movedItemOrder(p: ChecklistProject, saved: string[], from: number, to: number): string[] {
  const shown = p.items.slice(0, p.open).map((i) => i.id);
  return movedOrder(shown, saved, from, to, ITEM_ORDER_MAX);
}

/** The item order with item `id` put at `place` (1 is the top) among its project's open items, or taken out of it with
 * null. Uses the checklist as last loaded; null when the item isn't in it. */
export function placedItemOrder(id: string, place: number | null, saved = lastItemOrder): string[] | null {
  const item = cachedItem(id);
  if (!item || !lastChecklist) return null;
  if (place === null) return saved.filter((i) => i !== id);
  const p = byProject(lastChecklist, [], saved).find((g) => g.project === item.project);
  const from = p ? p.items.slice(0, p.open).findIndex((i) => i.id === id) : -1;
  if (!p || from < 0) return null;
  return movedItemOrder(p, saved, from, place - 1);
}

/** Item `id`'s place among its project's open items when the person ranked it (1 is the top), else null. */
export function itemRank(id: string, saved = lastItemOrder): number | null {
  const item = cachedItem(id);
  if (!item || !lastChecklist) return null;
  return byProject(lastChecklist, [], saved).find((g) => g.project === item.project)?.ranks.get(id) ?? null;
}

/** One group per project. Projects in the person's `order` come first, in that order; the rest follow alphabetically,
 * so a project stays put while its items are checked off or added. Inside each, open items the person ranked
 * (`itemOrder`) come first in that order, then the other open items oldest first, then checked ones oldest first. */
export function byProject(items: ChecklistItem[], order: string[] = [], itemOrder: string[] = []): ChecklistProject[] {
  const groups = new Map<string, ChecklistItem[]>();
  for (const item of items) {
    const list = groups.get(item.project) ?? [];
    list.push(item);
    groups.set(item.project, list);
  }
  const rankOf = new Map(itemOrder.map((id, n) => [id, n]));
  const sorted = (list: ChecklistItem[]) => {
    const key = (i: ChecklistItem) => (i.checked_at ? 2 : rankOf.has(i.id) ? 0 : 1);
    return [...list].sort(
      (a, b) =>
        key(a) - key(b) ||
        (key(a) === 0 ? rankOf.get(a.id)! - rankOf.get(b.id)! : a.created_at.localeCompare(b.created_at)),
    );
  };
  return [...groups.entries()]
    .map(([project, list]) => {
      const ordered = sorted(list);
      const ranks = new Map<string, number>();
      ordered.forEach((i, n) => {
        if (!i.checked_at && rankOf.has(i.id)) ranks.set(i.id, n + 1);
      });
      return { project, items: ordered, open: list.filter((i) => !i.checked_at).length, ranks };
    })
    .sort((a, b) => {
      const ra = order.indexOf(a.project);
      const rb = order.indexOf(b.project);
      if (ra >= 0 || rb >= 0) return ra < 0 ? 1 : rb < 0 ? -1 : ra - rb;
      return a.project.localeCompare(b.project, undefined, { sensitivity: 'base', numeric: true });
    });
}

/** What the item wants from the person right now: a session waiting on them comes before one that failed. */
export function itemAttention(item: ChecklistItem): 'needs_input' | 'failed' | null {
  if (item.checked_at) return null;
  const open = item.sessions.filter((s) => s.open);
  if (open.some((s) => s.event_type === 'needs_input')) return 'needs_input';
  if (open.some((s) => s.event_type === 'failed')) return 'failed';
  return null;
}

/** "Removed in 3 days" for a checked item. */
export function removedIn(checkedAt: string, now = Date.now()): string {
  // Never more than CHECKED_DAYS, even when `now` was taken a moment before the item was checked.
  const left = Math.min(new Date(checkedAt).getTime() + CHECKED_DAYS * 86400_000 - now, CHECKED_DAYS * 86400_000);
  if (left <= 3600_000) return 'Removed within the hour';
  if (left < 86400_000) return `Removed in ${Math.ceil(left / 3600_000)}h`;
  const days = Math.ceil(left / 86400_000);
  return `Removed in ${days} ${days === 1 ? 'day' : 'days'}`;
}

/** "Running for 12m" (just "Running" in its first minute) for a session or item that's working now, else null. */
export function runningText(since: string | null | undefined, now = Date.now()): string | null {
  if (!since) return null;
  const minutes = Math.floor((now - new Date(since).getTime()) / 60_000);
  return minutes >= 1 ? `Running for ${formatDuration(minutes * 60)}` : 'Running';
}
