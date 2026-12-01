import type { ReactNode } from 'react';
import {
  ActivityIndicator,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  View,
  type TextInputProps,
  type ViewStyle,
} from 'react-native';

import { useColors, useScheme } from '@/lib/theme';

export function Button({
  title,
  onPress,
  disabled,
  loading,
  variant = 'primary',
}: {
  title: string;
  onPress: () => void;
  disabled?: boolean;
  loading?: boolean;
  variant?: 'primary' | 'plain' | 'destructive';
}) {
  const c = useColors();
  const primary = variant === 'primary';
  // Green is for the one main action on a screen (filled); everything else uses the normal text color.
  const color = variant === 'destructive' ? c.danger : primary ? c.tintText : c.text;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={{ disabled: disabled || loading }}
      onPress={onPress}
      disabled={disabled || loading}
      style={({ pressed }) => [
        styles.button,
        primary && { backgroundColor: c.tint },
        !primary && { backgroundColor: c.card },
        (disabled || loading) && styles.disabled,
        pressed && styles.pressed,
      ]}>
      {loading ? <ActivityIndicator color={color} /> : <Text style={[styles.buttonText, { color }]}>{title}</Text>}
    </Pressable>
  );
}

export function Field({ label, ...props }: TextInputProps & { label: string }) {
  const c = useColors();
  const scheme = useScheme();
  return (
    <View style={styles.field}>
      <Text style={[styles.label, { color: c.secondary }]}>{label}</Text>
      <TextInput
        placeholderTextColor={c.secondary}
        keyboardAppearance={scheme}
        {...props}
        style={[styles.input, { backgroundColor: c.input, borderColor: c.border, color: c.text }, props.style]}
      />
    </View>
  );
}

export function Notice({ children, tone = 'info' }: { children: ReactNode; tone?: 'info' | 'error' }) {
  const c = useColors();
  return (
    <View style={[styles.notice, { backgroundColor: tone === 'error' ? c.noticeBackground : c.card }]}>
      <Text style={[styles.noticeText, { color: tone === 'error' ? c.warning : c.secondary }]}>{children}</Text>
    </View>
  );
}

export function Section({ title, children, style }: { title?: string; children: ReactNode; style?: ViewStyle }) {
  const c = useColors();
  return (
    <View style={[styles.section, style]}>
      {title && <Text style={[styles.sectionTitle, { color: c.secondary }]}>{title.toUpperCase()}</Text>}
      <View style={[styles.sectionBody, { backgroundColor: c.card }]}>{children}</View>
    </View>
  );
}

export function Row({
  title,
  detail,
  last,
  accent,
  onPress,
  accessibilityHint,
}: {
  title: string;
  detail?: string | null;
  last?: boolean;
  /** Colors the title, for a row that's an action rather than an item. */
  accent?: boolean;
  onPress?: () => void;
  accessibilityHint?: string;
}) {
  const c = useColors();
  return (
    <Pressable
      onPress={onPress}
      disabled={!onPress}
      accessibilityRole={onPress ? 'button' : undefined}
      accessibilityHint={accessibilityHint}
      style={({ pressed }) => [
        styles.row,
        pressed && { backgroundColor: c.border },
        !last && { borderBottomColor: c.border, borderBottomWidth: StyleSheet.hairlineWidth },
      ]}>
      <Text style={[styles.rowTitle, { color: accent ? c.tint : c.text }]} numberOfLines={1}>
        {title}
      </Text>
      {detail ? (
        <Text style={[styles.rowDetail, { color: c.secondary }]} numberOfLines={1}>
          {detail}
        </Text>
      ) : null}
    </Pressable>
  );
}

const styles = StyleSheet.create({
  button: {
    borderRadius: 12,
    paddingVertical: 14,
    paddingHorizontal: 16,
    alignItems: 'center',
    justifyContent: 'center',
    minHeight: 50,
  },
  buttonText: { fontSize: 17, fontWeight: '600' },
  disabled: { opacity: 0.45 },
  pressed: { opacity: 0.7 },
  field: { gap: 6 },
  label: { fontSize: 13, fontWeight: '500' },
  // letterSpacing is set so a reused native input can't keep a code field's wide spacing, which React Native doesn't reset.
  input: { borderWidth: StyleSheet.hairlineWidth, borderRadius: 12, paddingHorizontal: 14, paddingVertical: 12, fontSize: 17, letterSpacing: 0 },
  notice: { borderRadius: 12, padding: 14 },
  noticeText: { fontSize: 15, lineHeight: 20 },
  section: { gap: 6 },
  sectionTitle: { fontSize: 13, marginLeft: 16 },
  sectionBody: { borderRadius: 12, overflow: 'hidden' },
  row: { paddingHorizontal: 16, paddingVertical: 12, gap: 2 },
  rowTitle: { fontSize: 17 },
  rowDetail: { fontSize: 14 },
});
