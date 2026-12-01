import { useState } from 'react';
import { Pressable, StyleSheet, Text, TextInput, View } from 'react-native';

import { Row, Section } from '@/components/ui';
import { useColors, useScheme } from '@/lib/theme';

export type PickerOption = { key: string; title: string; detail?: string };

// Past this many options the open list gets a search field.
const SEARCH_FROM = 8;

/**
 * One row showing the current choice; tapping it opens the list in place (recent ones first, then all A–Z, with a
 * search field when the list is long), and picking one closes it again. For lists that can grow to dozens, like a
 * computer's allowed folders, where showing every option all the time would push the rest of the screen away.
 */
export function Picker({
  title,
  options,
  selected,
  recent = [],
  allTitle,
  searchPlaceholder = 'Search',
  onSelect,
}: {
  title: string;
  options: PickerOption[];
  selected: string | null;
  /** Keys of recently used options, most recent first; ones not in `options` are ignored. */
  recent?: string[];
  /** Heading over the full list when recent ones are shown above it. */
  allTitle?: string;
  searchPlaceholder?: string;
  onSelect: (key: string) => void;
}) {
  const c = useColors();
  const scheme = useScheme();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const current = options.find((o) => o.key === selected) ?? null;
  const canChange = options.length > 1;

  function pick(key: string) {
    onSelect(key);
    setOpen(false);
    setQuery('');
  }

  const header = (
    <Pressable
      onPress={canChange ? () => (open ? (setOpen(false), setQuery('')) : setOpen(true)) : undefined}
      disabled={!canChange}
      accessibilityRole={canChange ? 'button' : undefined}
      accessibilityState={canChange ? { expanded: open } : undefined}
      accessibilityHint={canChange ? (open ? 'Closes the list' : 'Shows the other choices') : undefined}
      style={({ pressed }) => [
        styles.header,
        pressed && { backgroundColor: c.border },
        open && { borderBottomColor: c.border, borderBottomWidth: StyleSheet.hairlineWidth },
      ]}>
      <View style={styles.headerText}>
        <Text style={[styles.title, { color: c.text }]} numberOfLines={1}>
          {current?.title ?? 'Choose one'}
        </Text>
        {current?.detail ? (
          <Text style={[styles.detail, { color: c.secondary }]} numberOfLines={1}>
            {current.detail}
          </Text>
        ) : null}
      </View>
      {canChange && <Text style={[styles.action, { color: c.tint }]}>{open ? 'Close' : 'Change'}</Text>}
    </Pressable>
  );

  if (!open) return <Section title={title}>{header}</Section>;

  const q = query.trim().toLowerCase();
  const sorted = [...options].sort((a, b) => a.title.localeCompare(b.title, undefined, { sensitivity: 'base' }));
  const matches = q
    ? sorted.filter((o) => o.title.toLowerCase().includes(q) || o.detail?.toLowerCase().includes(q))
    : sorted;
  const recentOptions = q
    ? []
    : recent.map((k) => options.find((o) => o.key === k)).filter((o): o is PickerOption => o != null);

  const rows = (list: PickerOption[]) =>
    list.map((o, i) => (
      <Row
        key={o.key}
        title={(o.key === selected ? '✓ ' : '') + o.title}
        detail={o.detail}
        onPress={() => pick(o.key)}
        last={i === list.length - 1}
      />
    ));

  return (
    <View style={styles.open}>
      <Section title={title}>
        {header}
        {options.length > SEARCH_FROM && (
          <TextInput
            value={query}
            onChangeText={setQuery}
            placeholder={searchPlaceholder}
            placeholderTextColor={c.secondary}
            keyboardAppearance={scheme}
            autoCapitalize="none"
            autoCorrect={false}
            clearButtonMode="while-editing"
            returnKeyType="done"
            onSubmitEditing={() => matches.length === 1 && pick(matches[0].key)}
            style={[styles.search, { backgroundColor: c.input, borderColor: c.border, color: c.text }]}
          />
        )}
      </Section>
      {recentOptions.length > 0 && <Section title="Recent">{rows(recentOptions)}</Section>}
      <Section title={recentOptions.length > 0 ? allTitle : undefined}>
        {matches.length > 0 ? rows(matches) : <Row title={`Nothing matches “${query.trim()}”`} last />}
      </Section>
    </View>
  );
}

const styles = StyleSheet.create({
  open: { gap: 16 },
  header: { flexDirection: 'row', alignItems: 'center', gap: 12, paddingHorizontal: 16, paddingVertical: 12 },
  headerText: { flex: 1, gap: 2 },
  title: { fontSize: 17 },
  detail: { fontSize: 14 },
  action: { fontSize: 17 },
  search: {
    margin: 12,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 10,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 17,
    letterSpacing: 0,
  },
});
