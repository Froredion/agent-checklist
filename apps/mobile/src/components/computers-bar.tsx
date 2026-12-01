import { useRouter } from 'expo-router';
import { Pressable, StyleSheet, Text, View } from 'react-native';

import type { Machine } from '@/lib/alerts';
import { useColors } from '@/lib/theme';

/** The home screen's count of connected computers with "+ Add computer", so adding one isn't buried in Settings.
 * Names are left out (a long list only gets cut off). Tapping the count opens Settings, where each computer can be
 * renamed or removed. Shown once there's a computer; before that the home screen's setup prompt does the job. */
export function ComputersBar({ machines }: { machines: Machine[] }) {
  const c = useColors();
  const router = useRouter();
  const count = machines.length === 1 ? '1 computer' : `${machines.length} computers`;
  return (
    <View style={[styles.bar, { backgroundColor: c.card }]}>
      <Pressable
        onPress={() => router.push('/settings')}
        accessibilityRole="button"
        accessibilityLabel={`${count} connected`}
        accessibilityHint="Opens Settings, where you can rename or remove a computer"
        style={({ pressed }) => [styles.names, pressed && styles.pressed]}>
        <Text style={[styles.list, { color: c.text }]} numberOfLines={1}>
          {count} <Text style={{ color: c.secondary }}>›</Text>
        </Text>
      </Pressable>
      <Pressable
        onPress={() => router.push('/setup')}
        accessibilityRole="button"
        accessibilityLabel="Add a computer"
        hitSlop={6}
        style={({ pressed }) => [styles.add, { backgroundColor: c.tint }, pressed && styles.pressed]}>
        <Text style={[styles.addText, { color: c.tintText }]}>+ Add computer</Text>
      </Pressable>
    </View>
  );
}

const styles = StyleSheet.create({
  bar: { flexDirection: 'row', alignItems: 'center', gap: 10, borderRadius: 12, paddingVertical: 8, paddingLeft: 14, paddingRight: 8 },
  names: { flex: 1, minWidth: 0 },
  list: { fontSize: 16, fontWeight: '500' },
  add: { borderRadius: 16, paddingHorizontal: 12, paddingVertical: 7 },
  addText: { fontSize: 15, fontWeight: '600' },
  pressed: { opacity: 0.7 },
});
