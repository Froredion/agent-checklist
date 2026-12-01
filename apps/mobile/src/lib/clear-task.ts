import * as Notifications from 'expo-notifications';
import * as TaskManager from 'expo-task-manager';

import { dismissNotifications } from './alerts';

// When the user is back at a session, the Worker sends a silent push ({ kind: 'clear', event_ids }) and this task
// removes those alerts' notifications from the phone, even while the app is closed (docs/PLAN.md §3). On iOS the
// native modules/clear-notifications does this without JS, so this task only backs it up there. iOS may delay or skip
// background pushes, so the alerts list still clears them when the app opens.
const CLEAR_TASK = 'agentping.clear-notifications';

type ClearData = { kind?: string; event_ids?: unknown };

/** The push's data: iOS and Android hand it over in different shapes. */
function pushData(payload: unknown): ClearData {
  const data = (payload as { data?: Record<string, unknown> } | undefined)?.data;
  if (!data) return {};
  if (typeof data.dataString === 'string') {
    try {
      return JSON.parse(data.dataString) as ClearData;
    } catch {
      return {};
    }
  }
  return ((data.body as ClearData | undefined) ?? data) as ClearData;
}

/** A clear push only carries work for the task; never show it. */
export function isClearPush(n: Notifications.Notification): boolean {
  return n.request.content.data?.kind === 'clear';
}

TaskManager.defineTask(CLEAR_TASK, async ({ data, error }) => {
  if (error) return;
  const { kind, event_ids: ids } = pushData(data);
  if (kind !== 'clear' || !Array.isArray(ids)) return;
  await dismissNotifications(ids.filter((id): id is string => typeof id === 'string'));
});

Notifications.registerTaskAsync(CLEAR_TASK).catch(() => {
  // Not available here (Expo Go, web): notifications are still cleared when the app opens.
});
