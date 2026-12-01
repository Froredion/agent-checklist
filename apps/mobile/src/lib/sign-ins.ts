// Where the account is signed in (docs/PLAN.md §6): each app describes its own sign-in on start, Settings lists them
// all, and any of them can sign another out. A desktop app's sign-in is matched on the server to the computer
// agentping connected, when both are on the same one.
import Constants from 'expo-constants';
import * as Device from 'expo-device';
import { Platform } from 'react-native';

import { relativeTime } from './alerts';
import { thisComputer } from './desktop';
import { thisChannelId } from './push';
import { supabase } from './supabase';

export type SignInKind = 'ios' | 'android' | 'desktop' | 'web';

export type SignIn = {
  id: string;
  current: boolean;
  /** Null when the app never described this sign-in: a page on agent-ping.com, or an app from before 1.0.4. */
  kind: SignInKind | null;
  name: string | null;
  os: string | null;
  app_version: string | null;
  user_agent: string | null;
  ip: string | null;
  signed_in_at: string;
  last_active_at: string;
  /** The row in Computers for the same computer, for a desktop app on one that agentping connected. */
  machine_id: string | null;
  machine_name: string | null;
  /** A phone whose notifications are on. */
  gets_alerts: boolean;
};

const OS_NAMES: Record<string, string> = { darwin: 'macOS', macos: 'macOS', windows: 'Windows', linux: 'Linux' };

/** Tells the server what this sign-in is. Best effort: a server from before sign-ins were listed has no such call. */
export async function registerSignIn(): Promise<void> {
  try {
    let args: Record<string, string | null>;
    if (Platform.OS === 'ios' || Platform.OS === 'android') {
      args = {
        p_kind: Platform.OS,
        p_name: Device.deviceName ?? Device.modelName ?? null,
        p_os: Platform.OS,
        p_app_version: Constants.expoConfig?.version ?? null,
        p_machine_key: null,
        p_channel_id: thisChannelId(),
      };
    } else {
      const computer = await thisComputer();
      args = computer
        ? {
            p_kind: 'desktop',
            p_name: computer.name,
            p_os: computer.os,
            p_app_version: computer.app_version,
            p_machine_key: computer.machine_key,
            p_channel_id: null,
          }
        : {
            p_kind: 'web',
            p_name: describeUserAgent(globalThis.navigator?.userAgent ?? ''),
            p_os: null,
            p_app_version: Constants.expoConfig?.version ?? null,
            p_machine_key: null,
            p_channel_id: null,
          };
    }
    const { error } = await supabase.rpc('register_sign_in', args);
    if (error) console.warn('Sign-in not recorded:', error.message);
  } catch (e) {
    console.warn('Sign-in not recorded:', e);
  }
}

export async function loadSignIns(): Promise<{ data: SignIn[] | null; error: string | null }> {
  const { data, error } = await supabase.rpc('my_sign_ins');
  return { data: error ? null : (data as SignIn[]), error: error?.message ?? null };
}

/** Sign another device out. It can't get back in without a new code from the account's email. */
export async function endSignIn(id: string): Promise<string | null> {
  const { error } = await supabase.rpc('end_sign_in', { p_session_id: id });
  return error?.message ?? null;
}

export async function endOtherSignIns(): Promise<string | null> {
  const { error } = await supabase.rpc('end_other_sign_ins');
  return error?.message ?? null;
}

/** "Chrome on macOS" from a browser's user agent; "iPhone" or "Android phone" from the phone app's; else null. */
export function describeUserAgent(ua: string): string | null {
  if (/CFNetwork|Darwin\//.test(ua) && !/Mozilla/.test(ua)) return 'iPhone';
  if (/okhttp/i.test(ua)) return 'Android phone';
  const os = /iPhone/.test(ua)
    ? 'iPhone'
    : /iPad/.test(ua)
      ? 'iPad'
      : /Android/.test(ua)
        ? 'Android'
        : /Macintosh|Mac OS X/.test(ua)
          ? 'macOS'
          : /Windows/.test(ua)
            ? 'Windows'
            : /Linux|X11|CrOS/.test(ua)
              ? 'Linux'
              : null;
  const browser = /Edg(e|A|iOS)?\//.test(ua)
    ? 'Edge'
    : /OPR\//.test(ua)
      ? 'Opera'
      : /Firefox\/|FxiOS\//.test(ua)
        ? 'Firefox'
        : /Chrome\/|CriOS\//.test(ua)
          ? 'Chrome'
          : /Safari\//.test(ua)
            ? 'Safari'
            : null;
  if (browser && os) return `${browser} on ${os}`;
  return browser ?? (os ? `A browser on ${os}` : null);
}

/** The name on a sign-in's row: the connected computer's own name when it is one, else what the device calls itself. */
export function signInTitle(s: SignIn): string {
  if (s.machine_name) return s.machine_name;
  if (s.kind === 'web' || s.kind == null) {
    return (s.kind === 'web' && s.name) || describeUserAgent(s.user_agent ?? '') || 'Unknown device';
  }
  return s.name ?? (s.kind === 'desktop' ? 'A computer' : s.kind === 'ios' ? 'iPhone' : 'Android phone');
}

/** What it is, whether it's a computer or phone listed elsewhere in Settings, and when it was last active. */
export function signInDetail(s: SignIn, now = Date.now()): string {
  const parts: string[] = [];
  if (s.kind === 'desktop') {
    parts.push(s.os && OS_NAMES[s.os] ? `${OS_NAMES[s.os]} app` : 'Desktop app');
    parts.push(s.machine_id ? 'also in Computers' : 'not in Computers');
  } else if (s.kind === 'ios' || s.kind === 'android') {
    parts.push(s.kind === 'ios' ? 'iPhone app' : 'Android app');
    parts.push(s.gets_alerts ? 'gets alerts' : 'no notifications');
  } else if (s.kind === 'web') {
    parts.push('Browser');
  } else {
    const phone = /CFNetwork|okhttp/i.test(s.user_agent ?? '') && !/Mozilla/.test(s.user_agent ?? '');
    parts.push(phone ? 'Phone app, older version' : 'Browser or older app');
  }
  parts.push(s.current ? 'this one' : relativeTime(s.last_active_at, now));
  return parts.join(' · ');
}

/** For the question asked before signing one out: when and from where it signed in. */
export function signInOrigin(s: SignIn): string {
  const when = new Date(s.signed_in_at).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
  return `Signed in ${when}${s.ip ? ` from ${s.ip}` : ''}.`;
}
