import { Pressable, StyleSheet, Text, View } from 'react-native';

import { useColors } from '@/lib/theme';

export type HomeView = 'checklist' | 'alerts';

/** The home screen's two views: the checklist (first) and the alert list, with how many alerts are open. */
export function ViewSwitch({
  value,
  onChange,
  openAlerts,
}: {
  value: HomeView;
  onChange: (v: HomeView) => void;
  openAlerts: number;
}) {
  const c = useColors();
  const tab = (v: HomeView, label: string) => {
    const on = value === v;
    return (
      <Pressable
        key={v}
        onPress={() => onChange(v)}
        accessibilityRole="tab"
        accessibilityState={{ selected: on }}
        style={[styles.tab, on && { backgroundColor: c.card }]}>
        <Text style={[styles.label, { color: on ? c.text : c.secondary }]}>{label}</Text>
      </Pressable>
    );
  };
  return (
    <View accessibilityRole="tablist" style={[styles.bar, { backgroundColor: c.border }]}>
      {tab('checklist', 'Checklist')}
      {tab('alerts', openAlerts > 0 ? `Alerts (${openAlerts})` : 'Alerts')}
    </View>
  );
}

const styles = StyleSheet.create({
  bar: { flexDirection: 'row', borderRadius: 10, padding: 3 },
  tab: { flex: 1, borderRadius: 8, paddingVertical: 7, alignItems: 'center' },
  label: { fontSize: 15, fontWeight: '600' },
});
