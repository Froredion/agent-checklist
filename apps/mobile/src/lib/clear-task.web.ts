import type * as Notifications from 'expo-notifications';

// Clear pushes only go to phones.
export function isClearPush(_n: Notifications.Notification): boolean {
  return false;
}
