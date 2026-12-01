import { useState } from 'react';
import { Alert, Pressable, StyleSheet, Text, View } from 'react-native';

import { StatusBadge } from '@/components/status-badge';
import {
  STATUS,
  alertTitle,
  appName,
  formatDuration,
  isDesktopLink,
  openSessionLink,
  openable,
  relativeTime,
  shortSession,
  type AlertEvent,
  type Machine,
} from '@/lib/alerts';
import { isComputer } from '@/lib/device';
import { useColors } from '@/lib/theme';

export function AlertRow({
  event,
  machine,
  now,
  onPress,
  onLongPress,
  selected,
  hoverAction,
}: {
  event: AlertEvent;
  machine?: Machine;
  now: number;
  onPress?: () => void;
  onLongPress?: () => void;
  /** The alert shown beside the list on a wide screen. */
  selected?: boolean;
  /** With a mouse: a button (Archive, Restore) shown in place of the time while the pointer is over the row. */
  hoverAction?: { label: string; onPress: () => void };
}) {
  const c = useColors();
  const [hovered, setHovered] = useState(false);
  const status = STATUS[event.type] ?? { label: event.type };
  const session = shortSession(event.session_id);
  const state = event.resolved_at ? 'Handled · ' : event.archived_at ? 'Archived · ' : '';
  const when = `${state}${relativeTime(event.created_at, now)}`;
  const meta = [event.project, machine?.name ?? 'Unknown computer', appName(event), formatDuration(event.duration_s)]
    .filter(Boolean)
    .join(' · ');
  // Open the session straight from the list, without the detail page first. A desktop-app link can't open on the
  // phone, so there it's sent to the computer, as on the detail page.
  const link = event.link && openable(event.link) ? event.link : null;
  const linkLabel = link && isDesktopLink(link) && !isComputer ? 'Send link' : 'Open ↗';
  function openLink() {
    if (link) openSessionLink(link).catch(() => Alert.alert("Couldn't open the session."));
  }

  // The hover button sits over the row rather than in it: a button inside a button isn't allowed on the web.
  return (
    <View onPointerEnter={() => setHovered(true)} onPointerLeave={() => setHovered(false)}>
      <Pressable
        onPress={onPress}
        onLongPress={onLongPress}
        style={({ pressed }) => [
          styles.card,
          { backgroundColor: pressed ? c.border : c.card, borderColor: selected ? c.tint : 'transparent' },
        ]}
        accessibilityRole="button"
        accessibilityHint="Opens the alert's details. Hold for more options."
        accessibilityLabel={`${status.label}: ${alertTitle(event)}. ${event.session_note ? `Note: ${event.session_note}. ` : ''}${meta}. ${when}`}>
        <View style={styles.top}>
          <StatusBadge type={event.type} />
          <Text style={[styles.time, { color: c.secondary }, hovered && hoverAction && styles.hidden]}>{when}</Text>
        </View>
        <Text style={[styles.title, { color: c.text }]} numberOfLines={2}>
          {alertTitle(event)}
          {session ? <Text style={{ color: c.secondary }}> {session}</Text> : null}
        </Text>
        {event.session_note ? (
          <Text style={[styles.note, { color: c.text }]} numberOfLines={2}>
            {event.session_note}
          </Text>
        ) : null}
        <Text style={[styles.meta, { color: c.secondary }, link && styles.metaBesideOpen]} numberOfLines={1}>
          {meta}
        </Text>
      </Pressable>
      {link ? (
        <Pressable
          onPress={openLink}
          hitSlop={8}
          accessibilityRole="link"
          accessibilityLabel={linkLabel === 'Send link' ? 'Send session link to computer' : 'Open session'}
          style={({ pressed }) => [styles.openButton, { backgroundColor: pressed ? c.border : c.background, borderColor: c.tint }]}>
          <Text style={[styles.openText, { color: c.tint }]}>{linkLabel}</Text>
        </Pressable>
      ) : null}
      {hovered && hoverAction ? (
        <Pressable
          onPress={hoverAction.onPress}
          hitSlop={6}
          accessibilityRole="button"
          style={({ pressed }) => [styles.actionButton, { backgroundColor: pressed ? c.border : c.card }]}>
          <Text style={[styles.time, styles.action, { color: c.text }]}>{hoverAction.label}</Text>
        </Pressable>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  card: { borderRadius: 14, padding: 14, gap: 4, borderWidth: 2 },
  top: { flexDirection: 'row', justifyContent: 'space-between', alignItems: 'center' },
  time: { fontSize: 13, fontVariant: ['tabular-nums'] },
  action: { fontWeight: '600' },
  actionButton: { position: 'absolute', top: 10, right: 10, paddingHorizontal: 6, paddingVertical: 4, borderRadius: 6 },
  hidden: { opacity: 0 },
  title: { fontSize: 17, fontWeight: '600' },
  note: { fontSize: 15 },
  meta: { fontSize: 14 },
  metaBesideOpen: { marginRight: 84 },
  openButton: {
    position: 'absolute',
    right: 12,
    bottom: 10,
    paddingHorizontal: 12,
    paddingVertical: 5,
    borderRadius: 999,
    borderWidth: 1,
  },
  openText: { fontSize: 14, fontWeight: '600' },
});
