import { useRef, type ReactNode } from 'react';
import { Pressable, StyleSheet, Text } from 'react-native';
import ReanimatedSwipeable, { type SwipeableMethods } from 'react-native-gesture-handler/ReanimatedSwipeable';
import Animated, { useAnimatedStyle, type SharedValue } from 'react-native-reanimated';

import { useColors } from '@/lib/theme';

const AnimatedPressable = Animated.createAnimatedComponent(Pressable);

/** Swipe a row left to reveal one action (Archive or Restore); it runs only when tapped. */
export function SwipeAction({
  label,
  tone,
  onAction,
  children,
}: {
  label: string;
  tone: 'archive' | 'restore';
  onAction: () => void;
  children: ReactNode;
}) {
  const c = useColors();
  const ref = useRef<SwipeableMethods>(null);
  const run = () => {
    ref.current?.close();
    onAction();
  };

  return (
    <ReanimatedSwipeable
      ref={ref}
      friction={2}
      rightThreshold={60}
      overshootRight={false}
      renderRightActions={(progress) => (
        <Action progress={progress} label={label} onPress={run} background={tone === 'archive' ? c.warning : c.tint}>
          <Text style={[styles.label, { color: tone === 'archive' ? c.warningText : c.tintText }]}>{label}</Text>
        </Action>
      )}>
      {children}
    </ReanimatedSwipeable>
  );
}

/** Hidden until the row moves: at rest it would show through the row's rounded corners as a colored line. */
function Action({
  progress,
  label,
  onPress,
  background,
  children,
}: {
  progress: SharedValue<number>;
  label: string;
  onPress: () => void;
  background: string;
  children: ReactNode;
}) {
  const visible = useAnimatedStyle(() => ({ opacity: progress.value > 0 ? 1 : 0 }));
  return (
    <AnimatedPressable
      onPress={onPress}
      accessibilityRole="button"
      accessibilityLabel={label}
      style={[styles.action, { backgroundColor: background }, visible]}>
      {children}
    </AnimatedPressable>
  );
}

const styles = StyleSheet.create({
  action: { width: 96, marginLeft: 8, borderRadius: 14, alignItems: 'center', justifyContent: 'center' },
  label: { fontSize: 15, fontWeight: '600' },
});
