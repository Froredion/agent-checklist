import './local-storage';

// Whether this account has seen the setup guide on this device. Per user, so a second account still gets it.
const key = (userId: string) => `agentping.setup_seen.${userId}`;

export function setupSeen(userId: string): boolean {
  try {
    return localStorage.getItem(key(userId)) === '1';
  } catch {
    return true;
  }
}

export function markSetupSeen(userId: string): void {
  try {
    localStorage.setItem(key(userId), '1');
  } catch {
    // Not saved: the guide shows again next time, which is harmless.
  }
}

export const INSTALL_COMMANDS = {
  unix: 'curl -fsSL https://agent-checklist.com/install.sh | sh',
  windows: 'irm https://agent-checklist.com/install.ps1 | iex',
} as const;

export type InstallPlatform = keyof typeof INSTALL_COMMANDS;

// A single-use code from the signed-in app that connects a computer with nothing to approve (docs/PLAN.md §5).
export type Pairing = { code: string; expires_at: string };

export const pairingLink = (code: string) => `https://agent-ping.com/add#${code}`;

export function pairingCommand(platform: InstallPlatform, code: string): string {
  return platform === 'windows'
    ? `$env:AGENTPING_PAIR='${code}'; ${INSTALL_COMMANDS.windows}`
    : `${INSTALL_COMMANDS.unix} -s -- ${code}`;
}

export const apiUrl = process.env.EXPO_PUBLIC_PINGBACK_URL ?? 'https://pingback-api.ericksontalaue.workers.dev';

/** Emails the account its own link. False if it didn't go out; the server allows one a minute. */
export async function emailPairingLink(accessToken: string): Promise<boolean> {
  try {
    const res = await fetch(`${apiUrl}/v1/pair/email`, {
      method: 'POST',
      headers: { authorization: `Bearer ${accessToken}` },
    });
    return res.ok;
  } catch {
    return false;
  }
}
