import { useState } from 'react';
import { Pressable, StyleSheet, Text, View } from 'react-native';

import { useColors } from '@/lib/theme';

export type FilterChoice = { key: string; label: string };

/** A row of chips that narrows a list to one choice, with "All …" first. Past `max` choices the rest fold into a
 * "+N more" chip, so a long list of them can't push the alerts off the screen; the picked one always shows. */
export function FilterChips({
  choices,
  allLabel,
  selected,
  onSelect,
  max = Infinity,
}: {
  choices: FilterChoice[];
  /** The first chip, which clears the filter: "All computers". Also what a screen reader hears for it. */
  allLabel: string;
  selected: string | null;
  onSelect: (key: string | null) => void;
  max?: number;
}) {
  const c = useColors();
  const [expanded, setExpanded] = useState(false);
  const folded = !expanded && choices.length > max;
  // Folding away a single chip would only swap it for "+1 more".
  const shown = folded ? choices.filter((ch, i) => i < max - 1 || ch.key === selected) : choices;
  const hidden = choices.length - shown.length;

  const chip = (key: string, label: string, on: boolean, a11y: string, onPress: () => void) => (
    <Pressable
      key={key}
      onPress={onPress}
      accessibilityRole="button"
      accessibilityState={{ selected: on }}
      accessibilityLabel={a11y}
      style={[styles.chip, { backgroundColor: on ? c.tint : c.card }]}>
      <Text style={[styles.label, { color: on ? c.tintText : c.text }]} numberOfLines={1}>
        {label}
      </Text>
    </Pressable>
  );

  return (
    <View style={styles.row}>
      {chip('all', allLabel, selected === null, allLabel, () => onSelect(null))}
      {shown.map((ch) => chip(`choice:${ch.key}`, ch.label, selected === ch.key, `Only ${ch.label}`, () => onSelect(ch.key)))}
      {hidden > 0 && chip('more', `+${hidden} more`, false, `Show ${hidden} more`, () => setExpanded(true))}
    </View>
  );
}

const styles = StyleSheet.create({
  row: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  chip: { borderRadius: 16, paddingHorizontal: 12, paddingVertical: 6, maxWidth: 200 },
  label: { fontSize: 14, fontWeight: '500' },
});
