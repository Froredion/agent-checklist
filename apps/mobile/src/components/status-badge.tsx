import { StyleSheet, Text, View } from 'react-native';

import { STATUS, type AlertType } from '@/lib/alerts';
import { useColors, type Colors } from '@/lib/theme';

export function statusColor(type: AlertType, c: Colors): string {
  return type === 'failed' ? c.danger : type === 'needs_input' ? c.warning : c.success;
}

/** A colored dot and the status word ("Needs you"), the same in the list and on the detail page. */
export function StatusBadge({ type, size = 'small' }: { type: AlertType; size?: 'small' | 'large' }) {
  const c = useColors();
  const color = statusColor(type, c);
  const label = STATUS[type]?.label ?? type;
  return (
    <View style={styles.row}>
      <View style={[styles.dot, size === 'large' && styles.dotLarge, { backgroundColor: color }]} />
      <Text style={[styles.label, size === 'large' && styles.labelLarge, { color }]}>{label}</Text>
    </View>
  );
}

const styles = StyleSheet.create({
  row: { flexDirection: 'row', alignItems: 'center', gap: 6 },
  dot: { width: 8, height: 8, borderRadius: 4 },
  dotLarge: { width: 10, height: 10, borderRadius: 5 },
  label: { fontSize: 14, fontWeight: '600' },
  labelLarge: { fontSize: 15 },
});
