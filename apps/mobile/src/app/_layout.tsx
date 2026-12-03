import * as Notifications from 'expo-notifications';
import { SplashScreen, Stack, ThemeProvider, useRootNavigationState, useRouter } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { useEffect } from 'react';
import { Platform, StyleSheet, Text, View } from 'react-native';
import { GestureHandlerRootView } from 'react-native-gesture-handler';

import { applyAppearance } from '@/lib/appearance';
import { isClearPush } from '@/lib/clear-task';
import { SessionProvider, useSession } from '@/lib/session';
import { isSupabaseConfigured } from '@/lib/supabase';
import { navigationTheme, useColors, useScheme } from '@/lib/theme';

SplashScreen.preventAutoHideAsync();
applyAppearance();

// Show alerts as banners even while the app is open; clear pushes only run their task. No push on the web.
if (Platform.OS !== 'web') {
  Notifications.setNotificationHandler({
    handleNotification: async (n) => {
      const show = !isClearPush(n);
      return { shouldPlaySound: show, shouldSetBadge: false, shouldShowBanner: show, shouldShowList: show };
    },
  });
}

export default function RootLayout() {
  const scheme = useScheme();
  return (
    <GestureHandlerRootView style={{ flex: 1 }}>
      <ThemeProvider value={navigationTheme(scheme)}>
        {isSupabaseConfigured ? (
          <SessionProvider>
            <SplashScreenController />
            <NotificationObserver />
            <RootNavigator />
          </SessionProvider>
        ) : (
          <MissingConfig />
        )}
        <StatusBar style="auto" />
      </ThemeProvider>
    </GestureHandlerRootView>
  );
}

function RootNavigator() {
  const { session, isLoading } = useSession();
  const signedIn = session != null;
  // Until the stored session is read, the guards would briefly show the Alerts screen to a signed-out user.
  if (isLoading) return null;
  return (
    <Stack>
      <Stack.Protected guard={signedIn}>
        <Stack.Screen name="index" options={{ title: 'Checklist', headerLargeTitle: true }} />
        <Stack.Screen name="approve" options={{ title: 'Approve a computer', presentation: 'modal' }} />
        <Stack.Screen name="settings" options={{ title: 'Settings' }} />
        <Stack.Screen name="alert/[id]" options={{ title: 'Alert' }} />
        <Stack.Screen name="archive" options={{ title: 'Archive' }} />
        <Stack.Screen name="item/[id]" options={{ title: 'Item' }} />
        <Stack.Screen name="scan" options={{ title: 'Scan the QR code', presentation: 'modal' }} />
        <Stack.Screen name="setup" options={{ title: 'Add a computer', presentation: 'modal' }} />
        <Stack.Screen name="computer/[id]" options={{ title: 'Computer' }} />
        <Stack.Screen name="new-session" options={{ title: 'Start a session' }} />
      </Stack.Protected>
      <Stack.Protected guard={!signedIn}>
        <Stack.Screen name="sign-in" options={{ title: 'Agent Checklist', headerShown: false }} />
      </Stack.Protected>
      {/* Outside the guards so a signed-out user's scanned link keeps its code; it only redirects. */}
      <Stack.Screen name="activate" options={{ headerShown: false }} />
    </Stack>
  );
}

function SplashScreenController() {
  const { isLoading } = useSession();
  useEffect(() => {
    if (!isLoading) SplashScreen.hide();
  }, [isLoading]);
  return null;
}

/** Tapping an alert opens it, and an approval request opens Approve, over the alerts list (also on a cold start). */
function NotificationObserver() {
  const router = useRouter();
  const { session } = useSession();
  const signedIn = session != null;
  // On a cold start the tap is read before the Stack below has mounted. Navigating then makes Expo Router push a
  // second copy of the whole app onto its hidden root stack, holding only the alert: no back button, no swipe back.
  // So wait until the app's own stack has state.
  const rootState = useRootNavigationState();
  const stackReady = rootState?.routes?.[rootState.index ?? 0]?.state != null;

  useEffect(() => {
    if (!signedIn || !stackReady || Platform.OS === 'web') return;
    // The Worker puts the event id in the push's data; without one, fall back to the list.
    const open = (response: Notifications.NotificationResponse) => {
      const data = response.notification.request.content.data ?? {};
      router.navigate('/');
      // "Approve a new computer?", sent when `agentping login` names this account's email.
      if (data.kind === 'approve' && typeof data.user_code === 'string') {
        router.push({ pathname: '/approve', params: { code: data.user_code } });
      } else if (typeof data.event_id === 'string') {
        router.push({ pathname: '/alert/[id]', params: { id: data.event_id } });
      }
      Notifications.clearLastNotificationResponse();
    };
    const last = Notifications.getLastNotificationResponse();
    if (last?.notification) open(last);
    const sub = Notifications.addNotificationResponseReceivedListener(open);
    return () => sub.remove();
  }, [router, signedIn, stackReady]);

  return null;
}

function MissingConfig() {
  const c = useColors();
  useEffect(() => {
    SplashScreen.hide();
  }, []);
  return (
    <View style={[styles.missing, { backgroundColor: c.background }]}>
      <Text style={[styles.missingTitle, { color: c.text }]}>Agent Checklist is not configured</Text>
      <Text style={[styles.missingBody, { color: c.secondary }]}>
        Set EXPO_PUBLIC_SUPABASE_URL and EXPO_PUBLIC_SUPABASE_KEY in apps/mobile/.env (see .env.example), then
        restart the dev server.
      </Text>
    </View>
  );
}

const styles = StyleSheet.create({
  missing: { flex: 1, justifyContent: 'center', padding: 24, gap: 12 },
  missingTitle: { fontSize: 22, fontWeight: '700' },
  missingBody: { fontSize: 16, lineHeight: 22 },
});
