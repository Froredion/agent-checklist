import { AppState, Platform } from 'react-native';

import { isComputer } from './device';
import { apiUrl } from './onboarding';
import { setWriteListener, supabase } from './supabase';

/** Live updates (docs/PLAN.md §8): one WebSocket to the server, which says when something this app shows changed, so
 * screens load then instead of every few seconds. Hints only, never data: a screen loads what changed as it always did.
 * Screens still poll, rarely, for what a hint can't announce. On a phone the socket is open only while the app is in
 * front; on a computer always, since the desktop app keeps its menu bar count right with the window hidden. */

export type LiveKind = 'alerts' | 'checklist' | 'prompts' | 'jobs';

/** With the socket up, how long a screen goes without loading before it loads anyway. */
export const LIVE_FALLBACK_MS = 5 * 60_000;

const PING_MS = 45_000;
const FIRST_RETRY_MS = 2_000;
const MAX_RETRY_MS = 5 * 60_000;
const STABLE_MS = 60_000;
const DEBOUNCE_MS = 400;

type Listener = { kinds: LiveKind[]; cb: () => void };

const listeners = new Set<Listener>();
let socket: WebSocket | null = null;
let up = false;
let id: string | null = null;
let everUp = false;
let retryMs = FIRST_RETRY_MS;
let retryTimer: ReturnType<typeof setTimeout> | null = null;
let pingTimer: ReturnType<typeof setInterval> | null = null;
let openedAt = 0;
let wanted = false;

/** Whether the socket is connected, so polls it replaces can run rarely. */
export function isLiveUp(): boolean {
  return up;
}

/** This app's socket id, so the server leaves it out of a change it made (POST /v1/alerts/cleared). */
export function liveId(): string | null {
  return id;
}

/** Calls `cb` (debounced) whenever the server says one of `kinds` changed, and after a reconnect, when something may
 * have changed unseen. Returns the unsubscribe. */
export function subscribeLive(kinds: LiveKind[], cb: () => void): () => void {
  let timer: ReturnType<typeof setTimeout> | null = null;
  const l: Listener = {
    kinds,
    cb: () => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        timer = null;
        cb();
      }, DEBOUNCE_MS);
    },
  };
  listeners.add(l);
  ensure();
  return () => {
    if (timer) clearTimeout(timer);
    listeners.delete(l);
  };
}

function fire(kinds: LiveKind[] | 'all') {
  for (const l of listeners) {
    if (kinds === 'all' || l.kinds.some((k) => kinds.includes(k))) l.cb();
  }
}

/** Tell the user's other apps and computers that this app changed something by writing to the database itself. */
export function relayLive(kinds: LiveKind[]) {
  if (!up || !socket || kinds.length === 0) return;
  try {
    socket.send(JSON.stringify({ type: 'changed', what: kinds }));
  } catch {
    // Closing: the others see it at their next load.
  }
}

// Writes this app makes straight to the database, and what they change. Reads go through POST too (RPCs), so only
// these names count.
const RPC_CHANGES: Record<string, LiveKind[]> = {
  send_remote_prompt: ['prompts'],
  clear_my_checklist: ['checklist', 'jobs'],
  set_checklist_item_checked: ['checklist'],
  set_checklist_item_note: ['checklist'],
  set_checklist_item_order: ['checklist'],
  set_checklist_item_tag: ['checklist'],
  set_checklist_project_order: ['checklist'],
  rename_checklist_item: ['checklist'],
  dismiss_checklist_suggestion: ['checklist'],
  remove_checked_items: ['checklist'],
  set_session_note: ['alerts', 'checklist'],
};
// Not `events`: archiving goes through POST /v1/alerts/cleared, which tells everyone itself, and setArchived relays a
// restore.
const TABLE_CHANGES: Record<string, LiveKind[]> = {
  machines: ['alerts'], // rename, remove
};

/** What a successful write to PostgREST at `path` (after /rest/v1/) changed. */
export function writeChanges(method: string, path: string): LiveKind[] {
  if (method === 'GET' || method === 'HEAD') return [];
  const name = path.split('?')[0].replace(/^\/+/, '');
  if (name.startsWith('rpc/')) return RPC_CHANGES[name.slice(4)] ?? [];
  return TABLE_CHANGES[name] ?? [];
}

let pending = new Set<LiveKind>();
let pendingTimer: ReturnType<typeof setTimeout> | null = null;
setWriteListener((method, path) => {
  for (const k of writeChanges(method, path)) pending.add(k);
  if (pending.size === 0 || pendingTimer) return;
  // A drag or Clear all is several writes: one hint for them.
  pendingTimer = setTimeout(() => {
    const kinds = [...pending];
    pending = new Set();
    pendingTimer = null;
    relayLive(kinds);
  }, DEBOUNCE_MS);
});

function socketUrl(): string {
  return `${apiUrl.replace(/^http/, 'ws').replace(/\/+$/, '')}/v1/live`;
}

function shouldConnect(): boolean {
  return listeners.size > 0 && (isComputer || AppState.currentState === 'active');
}

/** Connects if the app wants a socket and has none; closes it if it no longer does. */
function ensure() {
  wanted = shouldConnect();
  if (!wanted) {
    close();
    return;
  }
  if (socket || retryTimer) return;
  void connect();
}

async function connect() {
  const { data } = await supabase.auth.getSession();
  const token = data.session?.access_token;
  if (!token || !wanted || socket) return;
  let ws: WebSocket;
  try {
    // A browser can't set headers on a WebSocket: the token goes as a second subprotocol (services/api/src/live.ts).
    ws = new WebSocket(socketUrl(), ['agentping', token]);
  } catch {
    scheduleRetry();
    return;
  }
  socket = ws;
  ws.onopen = () => {
    if (socket !== ws) return;
    up = true;
    openedAt = Date.now();
    if (everUp) fire('all'); // back after a gap: anything may have changed meanwhile
    everUp = true;
    pingTimer = setInterval(() => {
      try {
        ws.send('ping');
      } catch {
        // closing
      }
    }, PING_MS);
  };
  ws.onmessage = (e) => {
    if (typeof e.data !== 'string' || e.data === 'pong') return;
    try {
      const msg = JSON.parse(e.data) as { type?: string; id?: string; what?: LiveKind[] };
      if (msg.type === 'hello' && typeof msg.id === 'string') id = msg.id;
      else if (msg.type === 'changed' && Array.isArray(msg.what)) fire(msg.what);
    } catch {
      // not ours
    }
  };
  ws.onclose = () => {
    if (socket !== ws) return;
    dropped();
    if (Date.now() - openedAt >= STABLE_MS) retryMs = FIRST_RETRY_MS;
    scheduleRetry();
  };
  ws.onerror = () => {
    // onclose follows
  };
}

function dropped() {
  socket = null;
  up = false;
  id = null;
  if (pingTimer) clearInterval(pingTimer);
  pingTimer = null;
}

function scheduleRetry() {
  if (!wanted || retryTimer) return;
  const wait = retryMs + Math.random() * (retryMs / 2);
  retryMs = Math.min(retryMs * 2, MAX_RETRY_MS);
  retryTimer = setTimeout(() => {
    retryTimer = null;
    ensure();
  }, wait);
}

function close() {
  if (retryTimer) clearTimeout(retryTimer);
  retryTimer = null;
  const ws = socket;
  dropped();
  try {
    ws?.close();
  } catch {
    // already closed
  }
}

// A phone opens the socket only while the app is in front.
if (Platform.OS !== 'web') {
  AppState.addEventListener('change', () => {
    retryMs = FIRST_RETRY_MS;
    ensure();
  });
}

// Signed out: no socket. Signed in (or a new account): connect with the new token.
supabase.auth.onAuthStateChange((event) => {
  if (event === 'SIGNED_OUT' || event === 'SIGNED_IN') {
    close();
    everUp = false;
    retryMs = FIRST_RETRY_MS;
    if (event === 'SIGNED_IN') ensure();
  }
});
