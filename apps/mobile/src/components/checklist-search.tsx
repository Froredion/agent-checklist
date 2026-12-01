import { useFocusEffect } from 'expo-router';
import { useCallback, useRef, useState, type ComponentRef, type RefObject } from 'react';
import { Platform, Pressable, StyleSheet, Text, TextInput, View } from 'react-native';

import { isComputer } from '@/lib/device';
import { useColors, useScheme } from '@/lib/theme';

/** The checklist's search field. On a computer Cmd+F / Ctrl+F jumps to it from anywhere on the screen (instead of the
 * page's own find, which only highlights), and Escape clears it.
 * On a phone it's a plain field: the keyboard's Search key closes the keyboard, and ✕ clears it. */
export function ChecklistSearch({ query, onChange }: { query: string; onChange: (query: string) => void }) {
  const c = useColors();
  const scheme = useScheme();
  const input = useRef<Field>(null);
  const [focused, setFocused] = useState(false);
  useFindKey(input, onChange);

  return (
    <View style={[styles.box, { backgroundColor: c.input, borderColor: focused ? c.tint : c.border }]}>
      <Text style={[styles.icon, { color: c.secondary }]} accessible={false}>
        ⌕
      </Text>
      <TextInput
        ref={input}
        value={query}
        onChangeText={onChange}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        placeholder={isComputer ? `Search the checklist (${isMac() ? '⌘' : 'Ctrl+'}F)` : 'Search the checklist'}
        placeholderTextColor={c.secondary}
        keyboardAppearance={scheme}
        autoCapitalize="none"
        autoCorrect={false}
        spellCheck={false}
        returnKeyType="search"
        enterKeyHint="search"
        inputMode="search"
        accessibilityLabel="Search the checklist"
        style={[styles.input, { color: c.text }]}
      />
      {query.length > 0 && (
        <Pressable
          onPress={() => {
            onChange('');
            input.current?.focus();
          }}
          hitSlop={10}
          style={({ pressed }) => [styles.clear, { backgroundColor: c.secondary }, pressed && styles.pressed]}
          accessibilityRole="button"
          accessibilityLabel="Clear the search">
          <Text style={[styles.clearText, { color: c.input }]}>✕</Text>
        </Pressable>
      )}
    </View>
  );
}

function isMac() {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
}

type Field = ComponentRef<typeof TextInput>;

/** Cmd+F / Ctrl+F focuses the field (and selects what's in it); Escape in the field clears it, or leaves it when it's
 * already empty. Only while this screen is in front, and only on the web build (the browser and the desktop app). */
function useFindKey(input: RefObject<Field | null>, onChange: (query: string) => void) {
  useFocusEffect(
    useCallback(() => {
      if (Platform.OS !== 'web' || typeof window === 'undefined') return;
      const onKey = (e: KeyboardEvent) => {
        const field = input.current as unknown as HTMLInputElement | null;
        if (!field) return;
        if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'f') {
          e.preventDefault();
          field.focus();
          field.select?.();
          return;
        }
        if (e.key === 'Escape' && document.activeElement === field) {
          e.preventDefault();
          if (field.value) onChange('');
          else field.blur();
        }
      };
      // Capture: the search input stops Escape from bubbling up to the window.
      window.addEventListener('keydown', onKey, true);
      return () => window.removeEventListener('keydown', onKey, true);
    }, [input, onChange]),
  );
}

const styles = StyleSheet.create({
  box: {
    flexDirection: 'row',
    alignItems: 'center',
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 10,
    paddingLeft: 10,
    paddingRight: 8,
  },
  icon: { fontSize: 22, lineHeight: 24, marginRight: 6 },
  // minHeight keeps a 44 pt touch target on phones. On the web the box's border shows focus, not the browser's ring.
  input: {
    flex: 1,
    fontSize: 17,
    letterSpacing: 0,
    paddingVertical: 10,
    minHeight: 44,
    ...(Platform.OS === 'web' ? ({ outlineStyle: 'none' } as object) : {}),
  },
  clear: { width: 20, height: 20, borderRadius: 10, alignItems: 'center', justifyContent: 'center', marginLeft: 6 },
  clearText: { fontSize: 11, fontWeight: '700', lineHeight: 13 },
  pressed: { opacity: 0.6 },
});
