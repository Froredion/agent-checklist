import { useFocusEffect } from 'expo-router';
import { useCallback, useRef, useState } from 'react';
import { ActivityIndicator, ScrollView, StyleSheet, Text, TextInput, View } from 'react-native';

import { StatusBadge, statusColor } from '@/components/status-badge';
import { Button, Notice, Section } from '@/components/ui';
import {
  ALERT_COLUMNS,
  alertTitle,
  cachedAlert,
  cachedMachine,
  rememberAlerts,
  rememberMachines,
  deletionDate,
  formatDuration,
  NOTE_MAX,
  isDesktopLink,
  openSessionLink,
  setArchived,
  setSessionNote,
  appName,
  shortSession,
  type AlertEvent,
  type Machine,
} from '@/lib/alerts';
import { pageWidth } from '@/lib/layout';
import { isComputer } from '@/lib/device';
import { supabase } from '@/lib/supabase';
import { useColors, useScheme } from '@/lib/theme';
import { errorText } from '@/lib/errors';

/** One alert in full: its own page on the phone, the right-hand pane on a computer. `onArchived` runs once it's
 * archived (the page leaves, the pane clears); `refreshKey` reloads it, so the pane follows the list. */
export function AlertDetail({
  id,
  onArchived,
  refreshKey,
}: {
  id: string;
  onArchived: () => void;
  refreshKey?: number;
}) {
  const c = useColors();
  const scheme = useScheme();
  // What the tapped row already showed, so the page draws at once; load() refreshes it.
  const [event, setEvent] = useState<AlertEvent | null>(() => cachedAlert(id));
  const [machine, setMachine] = useState<Machine | null>(() => {
    const e = cachedAlert(id);
    return e ? cachedMachine(e.machine_id) : null;
  });
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState(() => cachedAlert(id)?.session_note ?? '');
  const [savingNote, setSavingNote] = useState(false);
  // The note field is filled once per alert, so a reload (the pane follows the list) can't wipe what's being typed.
  const noteFor = useRef<string | null>(cachedAlert(id)?.id ?? null);

  const load = useCallback(async () => {
    // The alert's computer is fetched alongside it when a screen already said which one it is, not after it.
    const knownMachine = cachedAlert(id)?.machine_id;
    const machineQuery = (machineId: string) =>
      supabase.from('machines').select('id, name, platform, last_seen_at, revoked_at').eq('id', machineId).maybeSingle();
    const early = knownMachine ? machineQuery(knownMachine) : null;
    const { data, error: err } = await supabase.from('events').select(ALERT_COLUMNS).eq('id', id).maybeSingle();
    setError(null);
    if (err) return setError(errorText("Couldn't load this alert", err.message));
    // Gone: purged after its retention, or archived over 7 days ago.
    if (!data) {
      setEvent(null);
      return setError('This alert is no longer available.');
    }
    const e = rememberAlerts([data as AlertEvent])[0];
    setEvent(e);
    if (noteFor.current !== e.id) {
      noteFor.current = e.id;
      setNote(e.session_note ?? '');
    }
    const { data: m } = await (early && knownMachine === e.machine_id ? early : machineQuery(e.machine_id));
    setMachine(m ? rememberMachines([m as Machine])[0] : null);
  }, [id]);

  // On focus, and again whenever the list reloads (refreshKey) so the pane shows it handled.
  useFocusEffect(
    useCallback(() => {
      load();
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [load, refreshKey]),
  );

  async function toggleArchived() {
    if (!event) return;
    setBusy(true);
    const archive = !event.archived_at;
    const failed = await setArchived([event.id], archive);
    setBusy(false);
    if (failed) return setError(errorText(`Couldn't ${archive ? 'archive' : 'restore'}`, failed));
    if (archive) onArchived();
    else setEvent({ ...event, archived_at: null });
  }

  async function saveNote() {
    if (!event || note.trim() === (event.session_note ?? '')) return;
    setSavingNote(true);
    const result = await setSessionNote(event.id, note);
    setSavingNote(false);
    if ('error' in result) return setError(errorText("Couldn't save the note", result.error));
    setEvent({ ...event, session_note: result.note });
    setNote(result.note ?? '');
  }

  function openLink() {
    if (event?.link) openSessionLink(event.link).catch(() => setError("Couldn't open the session."));
  }

  if (!event) {
    return (
      <View style={[styles.center, { backgroundColor: c.background }]}>
        {error ? <Notice tone="error">{error}</Notice> : <ActivityIndicator />}
      </View>
    );
  }

  const accent = statusColor(event.type, c);
  const when = new Date(event.created_at).toLocaleString(undefined, {
    weekday: 'short',
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  });
  const details: [string, string | null][] = [
    // The heading is already the session's name; the short id tells same-named sessions apart.
    ['Session', shortSession(event.session_id)],
    ['Project', event.project],
    ['Computer', machine?.name ?? 'Unknown computer'],
    ['App', appName(event, true)],
    ['Took', formatDuration(event.duration_s)],
    ['When', when],
  ];
  const shown = details.filter((d): d is [string, string] => d[1] != null);

  return (
    <ScrollView
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      contentContainerStyle={[styles.page, pageWidth]}>
      <StatusBadge type={event.type} size="large" />
      <Text style={[styles.title, { color: c.text }]} selectable>
        {alertTitle(event)}
      </Text>

      {event.summary ? (
        <View style={[styles.summary, { backgroundColor: c.card, borderLeftColor: accent }]}>
          <Text style={[styles.summaryText, { color: c.text }]} selectable>
            {event.summary}
          </Text>
        </View>
      ) : null}

      {event.session_id ? (
        <Section title="Note">
          <TextInput
            value={note}
            onChangeText={setNote}
            onBlur={saveNote}
            onSubmitEditing={saveNote}
            placeholder="What's this session for?"
            placeholderTextColor={c.secondary}
            keyboardAppearance={scheme}
            maxLength={NOTE_MAX}
            multiline
            submitBehavior="blurAndSubmit"
            returnKeyType="done"
            editable={!savingNote}
            accessibilityLabel="Note on this session"
            style={[styles.note, { color: c.text }]}
          />
        </Section>
      ) : null}
      {event.session_id ? (
        <Text style={[styles.noteHint, { color: c.secondary }]}>
          {savingNote ? 'Saving…' : 'Shown under the name of every alert from this session.'}
        </Text>
      ) : null}

      <Section>
        {shown.map(([label, value], i) => (
          <View
            key={label}
            style={[
              styles.detail,
              i < shown.length - 1 && { borderBottomColor: c.border, borderBottomWidth: StyleSheet.hairlineWidth },
            ]}>
            <Text style={[styles.detailLabel, { color: c.secondary }]}>{label}</Text>
            <Text style={[styles.detailValue, { color: c.text }]} selectable>
              {value}
            </Text>
          </View>
        ))}
      </Section>

      {event.link ? (
        <Text
          style={[styles.link, { color: c.tint }]}
          selectable
          accessibilityRole="link"
          accessibilityLabel={`Session link: ${event.link}`}
          onPress={openLink}>
          {event.link}
        </Text>
      ) : null}
      {event.link ? (
        <Button
          title={isDesktopLink(event.link) && !isComputer ? 'Send link to computer' : 'Open session'}
          variant="plain"
          onPress={openLink}
        />
      ) : null}
      {event.link && isDesktopLink(event.link) && !isComputer ? (
        <Text style={[styles.archivedNote, { color: c.secondary }]}>
          This session is in the Claude desktop app, so its link opens on the computer.
        </Text>
      ) : null}

      {event.resolved_at ? (
        <Text style={[styles.archivedNote, { color: c.secondary }]}>
          {event.resolved_by === 'newer' ? 'Replaced by a newer alert from this session' : 'Handled at the computer'}{' '}
          {new Date(event.resolved_at).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })}.
        </Text>
      ) : null}
      {error && <Notice tone="error">{error}</Notice>}
      {event.archived_at ? (
        <Text style={[styles.archivedNote, { color: c.secondary }]}>
          Archived. Deleted on {deletionDate(event.archived_at)} unless you restore it.
        </Text>
      ) : null}
      {/* A handled alert is in the archive already; archiving it would only start its seven days. */}
      {event.archived_at || !event.resolved_at ? (
        <Button
          title={event.archived_at ? 'Restore' : 'Archive'}
          variant="plain"
          loading={busy}
          onPress={toggleArchived}
        />
      ) : null}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  center: { flex: 1, alignItems: 'center', justifyContent: 'center', padding: 24 },
  page: { padding: 16, gap: 14 },
  title: { fontSize: 24, fontWeight: '700', marginTop: -4 },
  summary: { borderRadius: 12, borderLeftWidth: 3, padding: 14 },
  summaryText: { fontSize: 16, lineHeight: 22 },
  detail: { flexDirection: 'row', justifyContent: 'space-between', gap: 16, paddingHorizontal: 16, paddingVertical: 12 },
  detailLabel: { fontSize: 15 },
  detailValue: { fontSize: 15, flexShrink: 1, textAlign: 'right' },
  link: { fontSize: 13, lineHeight: 18, textAlign: 'center', textDecorationLine: 'underline', marginBottom: -6 },
  archivedNote: { fontSize: 14, textAlign: 'center' },
  note: { fontSize: 17, lineHeight: 22, paddingHorizontal: 16, paddingTop: 12, paddingBottom: 12, minHeight: 48 },
  noteHint: { fontSize: 13, marginTop: -8, marginHorizontal: 16 },
});
