// No push on the web or in the desktop app: on a computer, agentping itself shows each alert as a notification
// (docs/PLAN.md §4.4), and the app only lists them.
export const pushSupported = false;

export class PushSetupError extends Error {}

export async function registerThisDevice(): Promise<{ channelId: string; name: string }> {
  throw new PushSetupError('Push notifications are only on the phone app.');
}

export function thisChannelId(): string | null {
  return null;
}

export async function unregisterThisDevice(): Promise<void> {}
