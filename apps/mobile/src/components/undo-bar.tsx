import { Pressable, StyleSheet, Text, View } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';

import { hideUndoBar, useUndoBar } from '@/lib/checklist-undo';
import { pageWidth } from '@/lib/layout';
import { useColors } from '@/lib/theme';

/** The checklist's Undo bar: floats at the bottom of the screen for a few seconds after every change (marking an item
 * done, reopening, removing, moving, renaming, a note, archiving), with Undo, and after an undo with Redo. A phone has
 * no Cmd+Z, so this is how a mistaken tap comes back. `bottom` is how far above the screen's bottom it sits (to clear a
 * button there); the safe area is used when it's less. Place it after the screen's scroll view, in a parent that fills
 * the screen. */
export function UndoBar({ bottom = 0, onUndo, onRedo }: { bottom?: number; onUndo: () => void; onRedo: () => void }) {
  const c = useColors();
  const insets = useSafeAreaInsets();
  const bar = useUndoBar();
  if (!bar) return null;
  const { entry, undone, canUndo, canRedo } = bar;
  return (
    <View pointerEvents="box-none" style={[styles.wrap, { bottom: Math.max(bottom, insets.bottom) + 12 }]}>
      <View style={[styles.bar, pageWidth, { backgroundColor: c.text }]} accessibilityLiveRegion="polite">
        <Text style={[styles.label, { color: c.background }]} numberOfLines={2}>
          {undone ? `Undone: ${entry.label}` : entry.label}
        </Text>
        {canUndo && (
          <Pressable onPress={onUndo} hitSlop={10} accessibilityRole="button" style={styles.button}>
            <Text style={[styles.buttonText, { color: c.background }]}>Undo</Text>
          </Pressable>
        )}
        {undone && canRedo && (
          <Pressable onPress={onRedo} hitSlop={10} accessibilityRole="button" style={styles.button}>
            <Text style={[styles.buttonText, { color: c.background }]}>Redo</Text>
          </Pressable>
        )}
        <Pressable
          onPress={hideUndoBar}
          hitSlop={10}
          accessibilityRole="button"
          accessibilityLabel="Dismiss"
          style={styles.button}>
          <Text style={[styles.close, { color: c.background }]}>✕</Text>
        </Pressable>
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  wrap: { position: 'absolute', left: 16, right: 16 },
  bar: { flexDirection: 'row', alignItems: 'center', gap: 4, borderRadius: 12, paddingLeft: 16, paddingRight: 6 },
  label: { flex: 1, fontSize: 15, paddingVertical: 14 },
  button: { paddingHorizontal: 10, paddingVertical: 12 },
  buttonText: { fontSize: 15, fontWeight: '700' },
  close: { fontSize: 15, opacity: 0.7 },
});
