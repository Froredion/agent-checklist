import { Pressable, StyleSheet, Text, View } from 'react-native';

import { CHECKLIST_TAGS, TOP_RANKS, type ChecklistItem, type ChecklistTag } from '@/lib/checklist';
import { useColors, type Colors } from '@/lib/theme';

/** The item page's tag buttons: what the item is waiting for. A tap turns one on or off as the person's choice; one the
 * computer's AI turned on says "AI" until the person touches it. */
export function TagChips({
  tags,
  disabled,
  onToggle,
}: {
  tags: ChecklistItem['tags'];
  disabled?: boolean;
  onToggle: (tag: ChecklistTag, on: boolean) => void;
}) {
  const c = useColors();
  return (
    <View style={styles.row}>
      {CHECKLIST_TAGS.map((t) => {
        const by = tags?.[t.tag];
        const on = by === 'ai' || by === 'person';
        return (
          <Pressable
            key={t.tag}
            disabled={disabled}
            onPress={() => onToggle(t.tag, !on)}
            accessibilityRole="button"
            accessibilityState={{ selected: on, disabled }}
            accessibilityLabel={t.label}
            accessibilityHint={by === 'ai' ? 'Set by the AI on your computer. Tap to take it off.' : undefined}
            style={({ pressed }) => [
              styles.chip,
              on
                ? { backgroundColor: c.tint, borderColor: c.tint }
                : { backgroundColor: c.card, borderColor: c.border },
              pressed && styles.pressed,
            ]}>
            <Text style={[styles.text, { color: on ? c.tintText : c.text }]}>
              {t.icon} {t.label}
              {by === 'ai' && <Text style={styles.ai}> · AI</Text>}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}

/** The item page's priority buttons: Top 1, 2, 3 put the item at that place in its project (the others move down),
 * None takes it out of the person's order. `rank` is its place now when ranked, else null. */
export function PriorityChips({
  rank,
  disabled,
  onPick,
}: {
  rank: number | null;
  disabled?: boolean;
  onPick: (place: number | null) => void;
}) {
  const c = useColors();
  const places = Array.from({ length: TOP_RANKS }, (_, n) => n + 1);
  return (
    <View style={styles.row}>
      {[...places, null].map((place) => {
        const on = place === null ? rank === null : rank === place;
        const [bg, fg] = place === null ? [c.tint, c.tintText] : rankColors(c, place);
        return (
          <Pressable
            key={place ?? 'none'}
            disabled={disabled || on}
            onPress={() => onPick(place)}
            accessibilityRole="button"
            accessibilityState={{ selected: on, disabled }}
            accessibilityLabel={place === null ? 'No priority' : `Top ${place} priority`}
            style={({ pressed }) => [
              styles.chip,
              on ? { backgroundColor: bg, borderColor: bg } : { backgroundColor: c.card, borderColor: c.border },
              pressed && styles.pressed,
            ]}>
            <Text style={[styles.text, { color: on ? fg : c.text }]}>{place === null ? 'None' : `#${place}`}</Text>
          </Pressable>
        );
      })}
      {rank !== null && rank > TOP_RANKS && (
        <Text style={[styles.text, styles.below, { color: c.secondary }]}>Now #{rank}</Text>
      )}
    </View>
  );
}

/** The badge colors for place 1, 2 or 3: gold, silver, bronze. */
export function rankColors(c: Colors, rank: number): [string, string] {
  if (rank === 1) return [c.rank1, c.rank1Text];
  if (rank === 2) return [c.rank2, c.rank2Text];
  return [c.rank3, c.rank3Text];
}

/** The tags that are on, as one short line for a list row ("⏳ Verify · 🚀 Release"); null when none. */
export function tagLine(tags: ChecklistItem['tags']): string | null {
  const on = CHECKLIST_TAGS.filter((t) => tags?.[t.tag] === 'ai' || tags?.[t.tag] === 'person');
  return on.length ? on.map((t) => `${t.icon} ${t.short}`).join(' · ') : null;
}

const styles = StyleSheet.create({
  row: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  chip: { borderWidth: 1, borderRadius: 999, paddingHorizontal: 10, paddingVertical: 6 },
  pressed: { opacity: 0.6 },
  text: { fontSize: 14, fontWeight: '600' },
  ai: { fontWeight: '400', opacity: 0.8 },
  below: { alignSelf: 'center', fontWeight: '400' },
});
