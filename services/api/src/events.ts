import { clean } from "./util";

export type EventType = "finished" | "needs_input" | "failed";

export interface SessionEvent {
  tool: string;
  type: EventType;
  machine: string;
  project?: string;
  duration_s?: number;
  session_id?: string;
  session_label?: string;
  turn_id?: string;
  summary?: string;
  app?: string;                                  // where the session runs: iTerm, Cursor, ...
  tab?: string;                                  // which tab or pane there, e.g. "window 1, tab 2"
  link?: string;                                 // back to the session: claude.ai, the Claude desktop app, or the user's own
  session_note?: string;                         // the user's own note on the session; from the database, not the body
  notice?: string;                               // a line from us, e.g. how many free alerts are left; never from the body
}

const EVENT_TYPES: EventType[] = ["finished", "needs_input", "failed"];
// Session links alerts may carry: any http(s) address or app scheme, but not one that runs code or reads local
// data, and nothing that could break out of an HTML attribute. The database checks the same (migration
// 20261104020000).
const SESSION_LINK = /^[a-z][a-z0-9+.-]{0,31}:\/\/[^\s\x00-\x1f\x7f"<>\\`]+$/;
const REFUSED_SCHEMES = new Set(["javascript", "vbscript", "data", "file", "blob", "about"]);

export function isSessionLink(link: string): boolean {
  return link.length <= 500 && SESSION_LINK.test(link) && !REFUSED_SCHEMES.has(link.slice(0, link.indexOf(":")));
}
export const TOOL_NAMES: Record<string, string> = {
  claude: "Claude Code", codex: "Codex", gemini: "Gemini CLI", opencode: "opencode", cursor: "Cursor", cmd: "Command",
};

// `machine` comes from the body on the spike token; with a machine token the server knows it, so it's optional.
export function parseEvent(raw: Record<string, unknown>, machine?: string): SessionEvent | null {
  const type = raw.type as EventType;
  const name = machine ?? clean(raw.machine, 64);
  if (!EVENT_TYPES.includes(type) || !name) return null;
  const duration = Number(raw.duration_s);
  return {
    tool: clean(raw.tool, 32) || "cmd",
    type,
    machine: name,
    project: clean(raw.project, 80) || undefined,
    duration_s: Number.isFinite(duration) && duration >= 0 ? Math.round(duration) : undefined,
    session_id: clean(raw.session_id, 128) || undefined,
    session_label: clean(raw.session_label, 60) || undefined,
    turn_id: clean(raw.turn_id, 128) || undefined,
    summary: clean(raw.summary, 200) || undefined,
    app: clean(raw.app, 40) || undefined,
    tab: clean(raw.tab, 40) || undefined,
    link: sessionLink(raw.link),
  };
}

// A link the alert may carry, or undefined: anything else is dropped rather than refusing the alert.
// It's checked as sent: cleaning or cutting it short could make a different link.
function sessionLink(v: unknown): string | undefined {
  return typeof v === "string" && isSessionLink(v) ? v : undefined;
}

// Where an alert's "Open session" goes from a browser or mail app. App links (claude://, the user's own) pass through
// agent-ping.com/open, since mail apps drop links that aren't http(s); the link rides in the fragment, which never
// reaches a server.
export function openUrl(link: string, appUrl: string): string {
  return /^https?:\/\//.test(link) ? link : `${appUrl}/open#${encodeURIComponent(link)}`;
}

// "Claude Code in iTerm", the alerts' "App" line; `withTab` adds "(window 1, tab 2)" where there's room.
export function appName(e: SessionEvent, withTab = false): string {
  const tool = TOOL_NAMES[e.tool] ?? e.tool;
  if (!e.app) return tool;
  return `${tool} in ${e.app}${withTab && e.tab ? ` (${e.tab})` : ""}`;
}

export function formatNotification(e: SessionEvent): { title: string; body: string } {
  const tool = appName(e);
  const title =
    e.type === "finished" ? `✅ ${e.machine} finished`
    : e.type === "needs_input" ? `⏳ ${e.machine} needs you`
    : `❌ ${e.machine} failed`;
  const parts = [e.project, tool, e.duration_s !== undefined ? formatDuration(e.duration_s) : undefined];
  const lines = [parts.filter(Boolean).join(" · "), sessionLine(e), noteLine(e), e.summary, e.notice];
  return { title, body: lines.filter(Boolean).join("\n") };
}

// Several sessions can run in one project on one machine: name the session and add a short id to tell them apart.
function sessionLine(e: SessionEvent): string | undefined {
  const label = e.session_label && e.session_label.length > 40 ? `${e.session_label.slice(0, 39)}…` : e.session_label;
  const id = e.session_id ? `#${shortSessionId(e.session_id)}` : undefined;
  return [label, id].filter(Boolean).join(" ") || undefined;
}

// The user's note on the session, on its own line under the session's name.
function noteLine(e: SessionEvent): string | undefined {
  if (!e.session_note) return undefined;
  return `📝 ${e.session_note.length > 80 ? `${e.session_note.slice(0, 79)}…` : e.session_note}`;
}

// Without a seat, the last few of the month's free alerts say how many are left (docs/PLAN.md §10). Not where to get
// a seat: they go to phones, whose apps may say alerts are paused but not where to pay. null: a seat, or a test alert.
export function freeAlertNotice(left: number | null | undefined): string | undefined {
  if (left === null || left === undefined || left > 10) return undefined;
  if (left === 0) return "That was your last free alert this month.";
  return `${left} free alert${left === 1 ? "" : "s"} left this month.`;
}

export function formatDuration(s: number): string {
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function shortSessionId(id: string): string {
  return id.replace(/[^0-9a-z]/gi, "").slice(0, 4);
}
