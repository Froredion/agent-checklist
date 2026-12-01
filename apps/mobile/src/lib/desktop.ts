// The desktop app (apps/desktop, Tauri) loads this web build and exposes a few calls on window.__TAURI__. In a
// plain browser, and on the phone, there is none and these do nothing.
import { Linking } from 'react-native';

type Tauri = { core: { invoke: (cmd: string, args?: Record<string, unknown>) => Promise<unknown> } };

function tauri(): Tauri | null {
  return (globalThis as { __TAURI__?: Tauri }).__TAURI__ ?? null;
}

/** Whether this is the desktop app rather than a browser tab. */
export const inDesktopApp = tauri() != null;

/** The number beside the menu bar icon (and on the Dock icon): alerts not yet handled. */
export function setOpenCount(count: number): void {
  tauri()?.core.invoke('set_open_count', { count }).catch(() => {});
}

/** The computer's own yes/no dialog. Only call it when inDesktopApp is true. */
export async function askNative(title: string, message: string, action: string): Promise<boolean> {
  const answer = await tauri()!.core.invoke('plugin:dialog|message', {
    title,
    message,
    kind: 'warning',
    buttons: { OkCancelCustom: [action, 'Cancel'] },
  });
  // The dialog answers with the label of the button pressed, or "Ok" where Windows falls back to a plain message box.
  return answer === action || answer === 'Ok';
}

/** Open a link with the computer's own handler, so claude:// opens the Claude desktop app. False outside the app. */
export async function openExternal(url: string): Promise<boolean> {
  const t = tauri();
  if (!t) return false;
  await t.core.invoke('plugin:opener|open_url', { url });
  return true;
}

/** Open a session's web link in an app on this computer, if `agentping config set open-in-app` names one for its
 * address (a panel's own app). False when it doesn't, outside the desktop app, or in one from before 0.2.18. */
export async function openInApp(url: string): Promise<boolean> {
  const t = tauri();
  if (!t) return false;
  try {
    return (await t.core.invoke('open_in_app', { url })) === true;
  } catch {
    return false;
  }
}

let claudeApp: Promise<boolean> | null = null;

/** Whether the Claude desktop app is on this computer (asked once). False outside the desktop app, where a page
 * can't tell. */
export function claudeAppInstalled(): Promise<boolean> {
  const t = tauri();
  if (!t) return Promise.resolve(false);
  claudeApp ??= t.core.invoke('claude_app_installed').then(
    (v) => v === true,
    () => false
  );
  return claudeApp;
}

export type ThisComputer = { name: string | null; os: string; app_version: string; machine_key: string | null };

/** This computer, as the desktop app sees it: machine_key is the one agentping sends (cli/machinekey.go), so the
 * server can tell that this sign-in and a row in Computers are the same computer. Null in a browser, or in a desktop
 * app from before 0.2.11. */
export async function thisComputer(): Promise<ThisComputer | null> {
  const t = tauri();
  if (!t) return null;
  try {
    return (await t.core.invoke('this_computer')) as ThisComputer;
  } catch {
    return { name: null, os: '', app_version: '', machine_key: null };
  }
}

/** Open a web page, wherever this is running. The desktop app's webview ignores window.open, which is what
 * Linking.openURL comes down to on the web build, so a plain Linking call does nothing there. */
export async function openLink(url: string): Promise<void> {
  if (!(await openExternal(url))) await Linking.openURL(url);
}

/** What sessions started from the phone may do on this computer (agentping access, docs/PLAN.md §3a). */
export type ComputerAccess = {
  platform: string;
  remote_prompts: boolean;
  /** Folders sessions may start in; missing from an agentping older than these. */
  remote_folders?: string[];
  computer_use?: boolean;
  watcher: boolean;
  accessibility?: boolean;
  screen_recording?: boolean;
  run_as_admin?: boolean;
  can_run_as_admin?: boolean;
  error?: string;
};

/** Asks agentping on this computer; with request, macOS asks for what's missing. Rejects with a message. */
export async function computerAccess(request = false): Promise<ComputerAccess> {
  return (await tauri()!.core.invoke('computer_access', { request })) as ComputerAccess;
}

/** Windows: run agentping watch, and so remote sessions, as administrator. Windows' UAC prompt asks first. */
export async function setRunAsAdmin(on: boolean): Promise<void> {
  await tauri()!.core.invoke('set_run_as_admin', { on });
}

/** macOS: System Settings at the Accessibility or Screen Recording list. */
export async function openPrivacySettings(pane: 'accessibility' | 'screen_recording'): Promise<void> {
  await tauri()!.core.invoke('open_privacy_settings', { pane });
}

/**
 * Remote prompts here: turn them on or off, or add or remove a folder they may start in. The app itself asks before
 * turning them on and shows the folder picker for 'add' (apps/desktop lib.rs), so this page can't choose either.
 * Rejects with a message.
 */
export async function setRemotePrompts(action: 'on' | 'off' | 'add' | 'remove', folder?: string): Promise<string> {
  return String(await tauri()!.core.invoke('remote_prompts', { action, folder: folder ?? null }));
}
