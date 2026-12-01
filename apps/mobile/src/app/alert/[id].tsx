import { Stack, useLocalSearchParams, useNavigation, useRouter } from 'expo-router';
import { useEffect, useState } from 'react';
import { Pressable, StyleSheet, Text } from 'react-native';

import { AlertDetail } from '@/components/alert-detail';
import { useColors } from '@/lib/theme';

/** One alert in full: opened from the list or by tapping its notification. */
export default function AlertPage() {
  const c = useColors();
  const router = useRouter();
  const { id } = useLocalSearchParams<{ id: string }>();

  // Opened from a notification, the list may not be under this page in its own stack (a cold start can lose that
  // race), so there is always a way back to it. Ask this stack, not `router.canGoBack()`: that one also counts
  // Expo Router's hidden root stack, which can hold a second copy of the app's stack with only this page in it.
  // Read after render and on every change: during render `getState()` can be a stale snapshot.
  const navigation = useNavigation();
  const [firstInStack, setFirstInStack] = useState(false);
  useEffect(() => {
    const check = () => setFirstInStack(navigation.getState()?.index === 0);
    check();
    return navigation.addListener('state', check);
  }, [navigation]);
  const leave = () => {
    if (!firstInStack) router.back();
    else if (router.canGoBack()) router.back(); // drops the stray copy, back to the list under it
    else router.replace('/');
  };

  return (
    <>
      <Stack.Screen
        options={{
          title: '',
          headerLeft: !firstInStack
            ? undefined
            : () => (
                <Pressable hitSlop={8} accessibilityRole="button" accessibilityLabel="Alerts" onPress={leave}>
                  <Text style={[styles.headerButton, { color: c.text }]}>Alerts</Text>
                </Pressable>
              ),
        }}
      />
      <AlertDetail id={id} onArchived={leave} />
    </>
  );
}

const styles = StyleSheet.create({
  headerButton: { fontSize: 17 },
});
