import './local-storage';
import Constants from 'expo-constants';
import * as Device from 'expo-device';
import * as Notifications from 'expo-notifications';
import { AndroidImportance } from 'expo-notifications';
import { Platform } from 'react-native';

import { supabase, type DbError } from './supabase';
import { errorText } from './errors';

const CHANNEL_ID_KEY = 'agentping.channel_id';

// EXPO_PUBLIC_SCREENSHOTS=1 is for App Store screenshots in the Simulator, which can't register for push and would
// otherwise show "Push notifications need a physical device" over the list (docs/app-store/README.md).
export const pushSupported = process.env.EXPO_PUBLIC_SCREENSHOTS !== '1';

/** Thrown for problems the user can act on; `message` is shown as-is. */
export class PushSetupError extends Error {}

/** Asks for permission and returns this device's Expo push token. */
export async function getPushToken(): Promise<string> {
  // The iOS Simulator can't get a push token; an Android emulator with Google Play can.
  if (Platform.OS === 'ios' && !Device.isDevice) {
    throw new PushSetupError('Push notifications need a physical device.');
  }

  if (Platform.OS === 'android') {
    // Android 13+ only shows the permission prompt once a channel exists. A channel's sound is fixed once it's
    // created, so Agent Ping's own sound got a new channel, "alerts"; the Worker sends to it. "default" (the
    // system sound) stays for alerts an older Worker still sends there.
    await Notifications.setNotificationChannelAsync('alerts', {
      name: 'Session alerts',
      importance: AndroidImportance.MAX,
      vibrationPattern: [0, 250, 250, 250],
      sound: 'agentping.wav',
    });
    await Notifications.setNotificationChannelAsync('default', {
      name: 'Session alerts (system sound)',
      importance: AndroidImportance.MAX,
      vibrationPattern: [0, 250, 250, 250],
    });
  }

  let { status } = await Notifications.getPermissionsAsync();
  if (status !== 'granted') ({ status } = await Notifications.requestPermissionsAsync());
  if (status !== 'granted') {
    throw new PushSetupError('Notifications are off. Turn them on in Settings to get alerts on this phone.');
  }

  const projectId = Constants?.expoConfig?.extra?.eas?.projectId ?? Constants?.easConfig?.projectId;
  if (!projectId) throw new PushSetupError('No EAS projectId. Run `npx eas-cli@latest init` in apps/mobile.');

  // Without a reply from Apple (no network, or the build lacks the push entitlement) this never settles.
  const token = await withTimeout(
    Notifications.getExpoPushTokenAsync({ projectId }),
    20_000,
    "Couldn't get a push token from Apple. Check your connection and try again.",
  );
  return token.data;
}

function withTimeout<T>(promise: Promise<T>, ms: number, message: string): Promise<T> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new PushSetupError(message)), ms);
    promise.then(
      (value) => { clearTimeout(timer); resolve(value); },
      (error) => { clearTimeout(timer); reject(error); },
    );
  });
}

function pushErrorMessage(error: DbError): string {
  switch (error.message) {
    case 'channel_limit_reached':
      return (
        'Without a seat an account gets alerts on 1 phone, and another phone has them. ' +
        'Remove it under Phones in Settings on that phone, then open the app here again.'
      );
    case 'invalid_push_token':
      return 'This phone returned a push token the server did not accept. Try again later.';
    case 'not_authenticated':
      return 'You were signed out. Sign in again.';
    default:
      return errorText("Couldn't register this phone for alerts", error.message);
  }
}

/** The channel this device registered as, if any; Settings marks it in the list of phones. */
export function thisChannelId(): string | null {
  return localStorage.getItem(CHANNEL_ID_KEY);
}

/** Registers this device as an alert channel. Idempotent, so it runs on every app start. */
export async function registerThisDevice(): Promise<{ channelId: string; name: string }> {
  const token = await getPushToken();
  const name = Device.deviceName ?? Device.modelName ?? 'Phone';
  const { data, error } = await supabase.rpc('register_push_channel', { p_token: token, p_name: name });
  if (error) throw new PushSetupError(pushErrorMessage(error));
  const result = data as { channel_id: string; name: string };
  localStorage.setItem(CHANNEL_ID_KEY, result.channel_id);
  return { channelId: result.channel_id, name: result.name };
}

/** Best effort: stop sending alerts to this phone. Call before signing out, while the session is still valid. */
export async function unregisterThisDevice(): Promise<void> {
  const channelId = localStorage.getItem(CHANNEL_ID_KEY);
  if (!channelId) return;
  try {
    await supabase.from('channels').delete().eq('id', channelId);
  } catch {
    // Offline or already gone: the next sign-in on this phone moves the token anyway.
  }
  localStorage.removeItem(CHANNEL_ID_KEY);
}
