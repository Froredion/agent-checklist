import { createClient } from '@supabase/supabase-js';
import { AppState } from 'react-native';

import { apiUrl } from './onboarding';
import { encryptedStorage } from './secure-storage';

const configuredUrl = process.env.EXPO_PUBLIC_SUPABASE_URL ?? '';
const configuredKey = process.env.EXPO_PUBLIC_SUPABASE_KEY ?? '';

/** False when apps/mobile/.env is missing the Supabase settings; the app shows a setup message instead. */
export const isSupabaseConfigured = configuredUrl.length > 0 && configuredKey.length > 0;

/** With EXPO_PUBLIC_SUPABASE_PROXY=1 the app reaches Supabase only through the Worker (services/api/src/proxy.ts), which
 * holds the key Supabase wants and rate-limits each account; whatever key the app sends is replaced there. Off by
 * default (2026-11-30): the apps ship talking to Supabase directly until IP Address Forwarding is on in Supabase's Auth
 * settings, because without it every sign-in through the Worker counts against one shared per-IP limit. Turning it on
 * for production means setting EXPO_PUBLIC_SUPABASE_PROXY=1 in eas.json, apps/mobile/.env and the desktop workflow. */
export const throughWorker = process.env.EXPO_PUBLIC_SUPABASE_PROXY === '1';
const supabaseUrl = throughWorker ? `${apiUrl.replace(/\/+$/, '')}/sb` : configuredUrl;
const supabaseKey = throughWorker ? 'set-by-the-worker' : configuredKey;
// supabase-js names the saved session after the URL's host; keep the project's name, or switching to the Worker's
// address would lose everyone's sign-in.
const storageKey = isSupabaseConfigured
  ? `sb-${new URL(configuredUrl).hostname.split('.')[0]}-auth-token`
  : undefined;

export const supabase = createClient(
  isSupabaseConfigured ? supabaseUrl : 'http://supabase.invalid',
  isSupabaseConfigured ? supabaseKey : 'missing',
  {
    auth: {
      storage: encryptedStorage,
      storageKey,
      autoRefreshToken: true,
      persistSession: true,
      detectSessionInUrl: false,
    },
    global: { fetch: fetchNoticingSignOut },
  },
);

/** When another device signed this one out (Settings → Where you're signed in), the server refuses its token with
 * `session_ended`. Drop the session here at once, so the app shows the sign-in screen instead of errors until the
 * token would have run out. */
async function fetchNoticingSignOut(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const res = await fetch(input, init);
  const url = String(typeof input === 'string' || input instanceof URL ? input : input.url);
  if (res.ok && writeListener) {
    const at = url.indexOf('/rest/v1/');
    if (at >= 0) writeListener((init?.method ?? 'GET').toUpperCase(), url.slice(at + '/rest/v1/'.length));
  }
  if ((res.status === 401 || res.status === 403) && url.includes('/rest/v1/')) {
    const body = await res.clone().text().catch(() => '');
    if (body.includes('session_ended')) void supabase.auth.signOut({ scope: 'local' }).catch(() => {});
  }
  return res;
}

let writeListener: ((method: string, path: string) => void) | null = null;

/** Told of every request to PostgREST that succeeded, so the user's other devices can hear of writes (src/lib/live.ts). */
export function setWriteListener(fn: (method: string, path: string) => void) {
  writeListener = fn;
}

// Only run the token refresh loop while the app is in the foreground (Supabase `startAutoRefresh` guidance).
AppState.addEventListener('change', (state) => {
  if (state === 'active') supabase.auth.startAutoRefresh();
  else supabase.auth.stopAutoRefresh();
});

/** Postgres exceptions raised by our RPCs and triggers arrive as `{ message: 'channel_limit_reached', hint }`. */
export type DbError = { message: string; hint?: string | null; code?: string };
