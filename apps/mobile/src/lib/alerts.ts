import * as Notifications from 'expo-notifications';
import { ActionSheetIOS, Alert, Linking, Platform, Share } from 'react-native';

import { confirm } from './confirm';
import { isComputer } from './device';
import { claudeAppInstalled, openExternal, openInApp } from './desktop';
import { liveId, relayLive } from './live';
import { apiUrl } from './onboarding';
import { thisChannelId } from './push';
import { supabase } from './supabase';

export type AlertType = 'finished' | 'needs_input' | 'failed';

export type AlertEvent = {
  id: string;
  tool: string;
  type: AlertType;
  project: string | null;
  session_id: string | null;
  session_label: string | null;
  duration_s: number | null;
  summary: string | null;
  created_at: string;
  archived_at: string | null;
  /** Set once the user dealt with the session at the computer (next prompt, answered prompt, session closed). */
  resolved_at: string | null;
  /** Why: 'computer' (back at the session, or looked at it there) or 'newer' (a newer alert from it replaced this). */
  resolved_by: 'computer' | 'newer' | null;
  app: string | null;
  tab: string | null;
  /** Back to the session: claude.ai (opens anywhere) or claude://code/continue (the Claude desktop app only). */
  link: string | null;
  /** The user's own note on the session (set_session_note), shown on its own line under the session's name. */
  session_note: string | null;
  machine_id: string;
};

/** The columns every alert screen selects. One literal, so supabase-js can type the rows. */
export const ALERT_COLUMNS =
  'id, tool, type, project, session_id, session_label, duration_s, summary, created_at, archived_at, resolved_at, resolved_by, app, tab, link, session_note, machine_id';

/** Archived alerts are deleted this long after archiving (purge_old_events). */
export const ARCHIVE_DAYS = 7;

export type Machine = {
  id: string;
  name: string;
  platform: string | null;
  last_seen_at: string | null;
  revoked_at: string | null;
  /** Folders the computer lets the app start sessions in; null while remote prompts are off there. */
  remote_folders?: string[] | null;
};

const PLATFORMS: Record<string, string> = { darwin: 'macOS', windows: 'Windows', linux: 'Linux' };

export function machineDetail(m: Machine): string {
  const parts = [m.platform ? (PLATFORMS[m.platform] ?? m.platform) : null];
  if (m.revoked_at) parts.push('Revoked');
  else parts.push(m.last_seen_at ? `Last seen ${relativeTime(m.last_seen_at)}` : 'Not seen yet');
  return parts.filter(Boolean).join(' · ');
}

export const STATUS: Record<AlertType, { label: string }> = {
  finished: { label: 'Finished' },
  needs_input: { label: 'Needs you' },
  failed: { label: 'Failed' },
};

/** Whether this alert wants something from the user, as opposed to reporting that a session is done. */
export function needsAttention(e: AlertEvent): boolean {
  return e.type === 'needs_input' || e.type === 'failed';
}

/** The alerts list's sections: open ones that need the user ("Needs you" above "Failed"), then other open ones.
 * Each is newest first, as `events` must be. Empty sections are left out. Handled alerts are in the archive. */
export function alertSections(events: AlertEvent[]) {
  const open = events.filter((e) => !e.resolved_at);
  const attention = open.filter(needsAttention);
  return [
    {
      key: 'attention',
      data: [...attention.filter((e) => e.type === 'needs_input'), ...attention.filter((e) => e.type === 'failed')],
    },
    { key: 'finished', data: open.filter((e) => !needsAttention(e)) },
  ].filter((s) => s.data.length > 0);
}

/** What the alert list and the archive are narrowed to; nothing set means every alert. */
export type AlertFilter = { machineId?: string | null; project?: string | null };

export function matchesFilter(e: AlertEvent, filter: AlertFilter): boolean {
  return (!filter.machineId || e.machine_id === filter.machineId) && (!filter.project || e.project === filter.project);
}

/** The projects these alerts came from, the one with the most alerts first, then by name. A project is the name of
 * the folder the session ran in, so the same repo on two computers is one project. */
export function alertProjects(events: AlertEvent[]): string[] {
  const counts = new Map<string, number>();
  for (const e of events) if (e.project?.trim()) counts.set(e.project, (counts.get(e.project) ?? 0) + 1);
  return [...counts.keys()].sort((a, b) => counts.get(b)! - counts.get(a)! || a.localeCompare(b));
}

/** "pingback on MacBook", "MacBook", "pingback": what a filter narrows to, for "No alerts from …". */
export function filterName(machine: Machine | null, project: string | null): string | null {
  if (project && machine) return `${project} on ${machine.name}`;
  return project ?? machine?.name ?? null;
}

// Every alert and computer any screen has loaded, kept in memory so an alert's page draws at once from the row that
// was tapped and refreshes behind it, instead of a spinner until its own two requests come back.
const seenAlerts = new Map<string, AlertEvent>();
const seenMachines = new Map<string, Machine>();

/** Remembers alerts a screen loaded, for the alert page to start from. Returns them as given. */
export function rememberAlerts<T extends AlertEvent>(events: T[]): T[] {
  for (const e of events) seenAlerts.set(e.id, e);
  return events;
}

/** The alert as some screen last loaded it, or null. */
export function cachedAlert(id: string): AlertEvent | null {
  return seenAlerts.get(id) ?? null;
}

/** Remembers computers a screen loaded, for the alert page to start from. Returns them as given. */
export function rememberMachines<T extends Machine>(machines: T[]): T[] {
  for (const m of machines) seenMachines.set(m.id, m);
  return machines;
}

/** The computer as some screen last loaded it, or null. */
export function cachedMachine(id: string): Machine | null {
  return seenMachines.get(id) ?? null;
}

/** Load the list's alerts, which are the open ones (handled ones are in the archive): the newest, plus any older
 * ones still waiting on the user, so that a run of finished alerts can't push a question off the end of the list.
 * With a filter, the newest that match it too, so a busier computer or project can't empty the list when filtering
 * to a quieter one. */
export async function loadAlerts(filter: AlertFilter = {}) {
  const newest = () =>
    supabase
      .from('events')
      .select(ALERT_COLUMNS)
      .is('archived_at', null)
      .is('resolved_at', null)
      .order('created_at', { ascending: false })
      .limit(50);
  const matching = () => {
    let q = newest();
    if (filter.machineId) q = q.eq('machine_id', filter.machineId);
    if (filter.project) q = q.eq('project', filter.project);
    return q;
  };
  const [recent, waiting, matched] = await Promise.all([
    newest(),
    newest().in('type', ['needs_input', 'failed']),
    filter.machineId || filter.project ? matching() : null,
  ]);
  const error = recent.error ?? waiting.error ?? matched?.error;
  if (error) return { error };
  const byId = new Map(
    [...(recent.data ?? []), ...(waiting.data ?? []), ...(matched?.data ?? [])].map((e) => [e.id, e as AlertEvent]),
  );
  return { data: rememberAlerts([...byId.values()].sort((a, b) => b.created_at.localeCompare(a.created_at))) };
}

const TOOLS: Record<string, string> = {
  claude: 'Claude Code',
  codex: 'Codex',
  gemini: 'Gemini CLI',
  opencode: 'opencode',
  cursor: 'Cursor',
  cmd: 'Command',
};

export function toolName(tool: string): string {
  return TOOLS[tool] ?? tool;
}

/** "Claude Code in iTerm", like the Worker's alerts; `withTab` adds "(window 1, tab 2)". */
export function appName(e: AlertEvent, withTab = false): string {
  if (!e.app) return toolName(e.tool);
  return `${toolName(e.tool)} in ${e.app}${withTab && e.tab ? ` (${e.tab})` : ''}`;
}

/** The alert a notification on this phone is for. Others, like "Approve this computer?", have none. */
function notificationEventId(n: Notifications.Notification): string | null {
  const id = n.request.content.data?.event_id;
  return typeof id === 'string' ? id : null;
}

/** Remove the delivered notifications of the alerts `matches` picks. Best effort: the list is right regardless. */
async function dismissWhere(matches: (eventId: string) => boolean): Promise<void> {
  if (Platform.OS === 'web') return;
  try {
    const shown = await Notifications.getPresentedNotificationsAsync();
    await Promise.all(
      shown
        .filter((n) => {
          const id = notificationEventId(n);
          return id !== null && matches(id);
        })
        .map((n) => Notifications.dismissNotificationAsync(n.request.identifier)),
    );
  } catch {
    // Nothing more to do.
  }
}

/** Remove the delivered notifications of these alerts. Also run by the clear-push task (lib/clear-task.ts). */
export async function dismissNotifications(eventIds: string[]): Promise<void> {
  const handled = new Set(eventIds);
  if (handled.size > 0) await dismissWhere((id) => handled.has(id));
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Remove notifications still on the phone for alerts no longer open: handled, archived on any device, or deleted.
 * Asks about what's showing rather than going by the list, which holds neither archived alerts nor all older ones. */
export async function clearStaleNotifications(): Promise<void> {
  if (Platform.OS === 'web') return;
  try {
    const shown = await Notifications.getPresentedNotificationsAsync();
    // Only ids the database can look up: one malformed id would fail the query for all of them.
    const ids = [...new Set(shown.map(notificationEventId).filter((id): id is string => id !== null && UUID.test(id)))];
    if (ids.length === 0) return;
    const { data, error } = await supabase
      .from('events')
      .select('id')
      .in('id', ids)
      .is('archived_at', null)
      .is('resolved_at', null);
    if (error) return;
    const open = new Set(data.map((e) => e.id));
    await dismissNotifications(ids.filter((id) => !open.has(id)));
  } catch {
    // Offline: next time the list loads.
  }
}

/** Most alert ids one clear tells the other phones about; the app removes any others from a phone when it opens. */
const MAX_CLEARED = 200;

/** Tell the user's other phones to remove these alerts' notifications. Computers find out by asking (agentping watch). */
async function clearOnOtherPhones(eventIds: string[]): Promise<void> {
  try {
    const { data } = await supabase.auth.getSession();
    if (!data.session) return;
    await fetch(`${apiUrl}/v1/alerts/cleared`, {
      method: 'POST',
      headers: { authorization: `Bearer ${data.session.access_token}`, 'content-type': 'application/json' },
      // live_id: this app's own live socket, which the server leaves out (it shows the change already).
      body: JSON.stringify({ event_ids: eventIds.slice(0, MAX_CLEARED), except_channel: thisChannelId(), live_id: liveId() }),
    });
  } catch {
    // Best effort: those phones remove them when the app next opens.
  }
}

/** Whether the link opens the session in the Claude desktop app, which only the computer has. */
export function isDesktopLink(link: string): boolean {
  return link.startsWith('claude://code/continue');
}

/** The Claude desktop app's link for a claude.ai Remote Control session (claude://code/session_…), which opens it
 * there: the session itself when it runs on this computer, else a view of it. Null for any other link. */
export function claudeAppLink(link: string): string | null {
  const m = /^https:\/\/claude\.ai\/code\/((?:cse|session)_[A-Za-z0-9_-]+)\/?(?:[?#].*)?$/.exec(link);
  return m ? `claude://code/${m[1]}` : null;
}

// Schemes an alert's link is never opened with, whatever the server let through: ones that run code or read files
// (the database refuses these too), ones that start a call or message, and ones that install or launch other apps.
const NEVER_OPENED = new Set([
  'javascript', 'vbscript', 'data', 'file', 'blob', 'about', 'intent', 'content', 'itms-services', 'tel', 'telprompt',
  'sms', 'facetime', 'facetime-audio',
]);

/** Whether a link from an alert may be handed to the system at all. */
export function openable(link: string): boolean {
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(link.trim())?.[1]?.toLowerCase();
  return !!scheme && !NEVER_OPENED.has(scheme);
}

/** Open the alert's session. Web links open here; a desktop-app link can't open on the phone, so it goes to the
 * share sheet instead (AirDrop or Messages to the computer) as agent-ping.com/open, the page alert emails use. An
 * app link of the user's own (`agentping config set session-link`) opens its app if the phone has it, else it's
 * shared the same way. */
export async function openSessionLink(link: string): Promise<void> {
  if (!openable(link)) return;
  // On a computer every link is for here: the desktop app hands it to the system, a browser tab opens it. A claude.ai
  // session opens in the Claude desktop app when that is here, rather than in a browser tab.
  if (isComputer) {
    const app = claudeAppLink(link);
    if (app && (await claudeAppInstalled())) link = app;
    else if (/^https?:\/\//.test(link) && (await openInApp(link))) return;
    if (!(await openExternal(link))) window.open(link, '_blank', 'noopener');
    return;
  }
  if (/^https?:\/\//.test(link)) {
    await Linking.openURL(link);
    return;
  }
  if (!isDesktopLink(link)) {
    try {
      await Linking.openURL(link);
      return;
    } catch {
      // No app for it on the phone.
    }
  }
  const url = `https://agent-ping.com/open#${encodeURIComponent(link)}`;
  await Share.share(Platform.OS === 'ios' ? { url } : { message: url });
}

/** Session label, falling back to the project, then the tool. */
export function alertTitle(e: AlertEvent): string {
  return e.session_label?.trim() || e.project?.trim() || toolName(e.tool);
}

/** Longest note the database takes. */
export const NOTE_MAX = 200;

/** Set (or, when empty, clear) the note on the session this alert came from. Every alert from that session, past
 * and future, shows it. Returns the stored note, or an error message. */
export async function setSessionNote(
  eventId: string,
  note: string,
): Promise<{ note: string | null } | { error: string }> {
  const { data, error } = await supabase.rpc('set_session_note', { p_event_id: eventId, p_note: note });
  return error ? { error: error.message } : { note: (data as string | null) ?? null };
}

/** "#" + the first 4 alphanumeric characters of the session id, like the Worker's alerts. */
export function shortSession(sessionId: string | null): string | null {
  const id = (sessionId ?? '').replace(/[^A-Za-z0-9]/g, '').slice(0, 4);
  return id ? `#${id}` : null;
}

/** 742 -> "12m 22s", 3725 -> "1h 2m", 9 -> "9s". */
export function formatDuration(seconds: number | null): string | null {
  if (seconds == null || seconds < 0) return null;
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = Math.floor(seconds % 60);
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  if (m > 0) return s > 0 ? `${m}m ${s}s` : `${m}m`;
  return `${s}s`;
}

export function relativeTime(iso: string, now = Date.now()): string {
  const diff = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (diff < 45) return 'just now';
  if (diff < 3600) return `${Math.max(1, Math.round(diff / 60))}m ago`;
  if (diff < 86400) return `${Math.round(diff / 3600)}h ago`;
  if (diff < 7 * 86400) return `${Math.round(diff / 86400)}d ago`;
  return new Date(iso).toLocaleDateString();
}

/** Archive (or restore) alerts. Only archived_at is writable by the app. Archiving also takes their notifications
 * off this phone and the others. */
export async function setArchived(ids: string[], archived: boolean): Promise<string | null> {
  if (ids.length === 0) return null;
  const { error } = await supabase
    .from('events')
    .update({ archived_at: archived ? new Date().toISOString() : null })
    .in('id', ids);
  if (error) return error.message;
  if (archived) {
    dismissNotifications(ids);
    clearOnOtherPhones(ids); // and the server tells the user's other apps and computers (src/lib/live.ts)
  } else {
    relayLive(['alerts', 'checklist']);
  }
  return null;
}

/** "Clear all": archive every open alert up to the newest on screen, including older ones past the end of the list,
 * but not one that arrived since the list loaded. Every alert notification on this phone goes too. With a filter,
 * only the alerts it matches and their notifications. */
export async function archiveAllUpTo(newest: string, filter: AlertFilter = {}): Promise<string | null> {
  const filtered = Boolean(filter.machineId || filter.project);
  let open = supabase
    .from('events')
    .update({ archived_at: new Date().toISOString() })
    .is('archived_at', null)
    // Handled ones are in the archive already, and archiving them would only start their seven days.
    .is('resolved_at', null)
    .lte('created_at', newest);
  if (filter.machineId) open = open.eq('machine_id', filter.machineId);
  if (filter.project) open = open.eq('project', filter.project);
  const { data, error } = await open.select('id, created_at');
  if (error) return error.message;
  if (filtered) dismissNotifications(data.map((e) => e.id));
  else dismissWhere(() => true);
  clearOnOtherPhones(data.sort((a, b) => b.created_at.localeCompare(a.created_at)).map((e) => e.id));
  return null;
}

/** Most alerts the archive shows. */
const ARCHIVE_SHOWN = 100;

/** When an alert left the list: archived by the user, or else handled. */
export function leftListAt(e: AlertEvent): string {
  return e.archived_at ?? e.resolved_at ?? e.created_at;
}

/** Load the archive: alerts the user archived and ones handled at the computer (or replaced by a newer alert), the
 * latest to leave the list first. */
export async function loadArchive() {
  const [archived, handled] = await Promise.all([
    supabase
      .from('events')
      .select(ALERT_COLUMNS)
      .not('archived_at', 'is', null)
      .order('archived_at', { ascending: false })
      .limit(ARCHIVE_SHOWN),
    supabase
      .from('events')
      .select(ALERT_COLUMNS)
      .is('archived_at', null)
      .not('resolved_at', 'is', null)
      .order('resolved_at', { ascending: false })
      .limit(ARCHIVE_SHOWN),
  ]);
  const error = archived.error ?? handled.error;
  if (error) return { error };
  const all = [...(archived.data ?? []), ...(handled.data ?? [])] as AlertEvent[];
  // Compared as times: the two columns can come back with different precision.
  const at = (e: AlertEvent) => new Date(leftListAt(e)).getTime();
  return { data: rememberAlerts(all.sort((a, b) => at(b) - at(a)).slice(0, ARCHIVE_SHOWN)) };
}

/** The day an archived alert will be deleted, e.g. "Mon, Nov 10". */
export function deletionDate(archivedAt: string): string {
  const d = new Date(new Date(archivedAt).getTime() + ARCHIVE_DAYS * 86400_000);
  return d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' });
}

/** The hold-to-open menu on an alert row: open it, or archive / restore it. */
export function showAlertMenu(title: string, archived: boolean, onOpen: () => void, onToggle: () => void) {
  const toggle = archived ? 'Restore' : 'Archive';
  if (Platform.OS === 'web') {
    // No action sheet in a browser; rows there have their own Archive button, so this only confirms the toggle.
    confirm(`${toggle} this alert?`, title, toggle, onToggle);
  } else if (Platform.OS === 'ios') {
    ActionSheetIOS.showActionSheetWithOptions(
      { title, options: ['Open', toggle, 'Cancel'], cancelButtonIndex: 2 },
      (i) => (i === 0 ? onOpen() : i === 1 ? onToggle() : undefined),
    );
  } else {
    Alert.alert(title, undefined, [
      { text: 'Open', onPress: onOpen },
      { text: toggle, onPress: onToggle },
      { text: 'Cancel', style: 'cancel' },
    ]);
  }
}
