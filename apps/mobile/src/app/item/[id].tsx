import { Stack, useFocusEffect, useLocalSearchParams, useRouter } from 'expo-router';
import { useCallback, useRef, useState } from 'react';
import { Pressable, RefreshControl, ScrollView, StyleSheet, Text, TextInput, View } from 'react-native';

import { AlertRow } from '@/components/alert-row';
import { RankBadge } from '@/components/checklist-view';
import { UndoBar } from '@/components/undo-bar';
import { PriorityChips, TagChips } from '@/components/tag-chips';
import { SwipeAction } from '@/components/swipe-action';
import { Button, Notice, Row, Section } from '@/components/ui';
import {
  ARCHIVE_DAYS,
  alertTitle,
  openable,
  openSessionLink,
  relativeTime,
  setArchived,
  showAlertMenu,
  toolName,
  type AlertEvent,
  type Machine,
  rememberMachines,
} from '@/lib/alerts';
import {
  CHECKED_DAYS,
  ITEM_NOTE_MAX,
  ITEM_TITLE_MAX,
  dismissSuggestion,
  doneSuggestion,
  itemAttention,
  runningText,
  itemBlurb,
  cachedItem,
  cachedItemAlerts,
  cachedItemOrder,
  itemRank,
  loadChecklist,
  loadItemAlerts,
  loadItemOrder,
  placedItemOrder,
  saveItemOrder,
  removeChecked,
  removedIn,
  renameItem,
  setChecked,
  setItemNote,
  setItemTag,
  CHECKLIST_TAGS,
  type ChecklistItem,
  type ChecklistSession,
  type ChecklistTag,
} from '@/lib/checklist';
import {
  deferRemoval,
  recordAction,
  recordCheck,
  redoLast,
  undoLast,
  useUndoKey,
  type UndoResult,
} from '@/lib/checklist-undo';
import { confirm } from '@/lib/confirm';
import { isComputer } from '@/lib/device';
import { errorText } from '@/lib/errors';
import { pageWidth } from '@/lib/layout';
import { useLivePoll } from '@/lib/live-poll';
import { supabase } from '@/lib/supabase';
import { useColors, useScheme } from '@/lib/theme';

/** One checklist item, zoomed in (docs/PLAN.md §3b): its sessions' open alerts, newest first, each opening like it
 * does from the alert list (the handled and archived ones behind a "Show" row), then the sessions themselves. Marking it done here is the same as on the list. */
export default function ItemScreen() {
  const c = useColors();
  const scheme = useScheme();
  const router = useRouter();
  const { id } = useLocalSearchParams<{ id: string }>();
  // What the list already showed, so the page draws at once; load() refreshes it.
  const [item, setItem] = useState<ChecklistItem | null>(() => cachedItem(id));
  const [alerts, setAlerts] = useState<AlertEvent[]>(() => cachedItemAlerts(id) ?? []);
  const [machines, setMachines] = useState<Record<string, Machine>>({});
  const [loaded, setLoaded] = useState(false);
  // Handled and archived alerts are hidden until asked for: each turn of a session leaves one, so they pile up.
  const [showPast, setShowPast] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const [note, setNote] = useState(() => cachedItem(id)?.note ?? '');
  // Its place in its project when the person ranked it (1 is the top), else null.
  const [rank, setRank] = useState<number | null>(() => itemRank(id));
  const [savingNote, setSavingNote] = useState(false);
  // Filled once per item, so a reload (pull to refresh, coming back to the page) can't wipe what's being typed.
  const noteFor = useRef<string | null>(cachedItem(id)?.id ?? null);
  // The title being typed while renaming; null when not renaming.
  const [title, setTitle] = useState<string | null>(null);
  const [savingTitle, setSavingTitle] = useState(false);
  // Escape cancels; the blur that follows must not save what was typed.
  const titleCancelled = useRef(false);

  const load = useCallback(async () => {
    // Each part is shown as soon as it arrives: the item's alerts and the computers come back fast, while my_checklist
    // builds the whole checklist and is the slow one.
    let failed: string | null = null;
    const alertsDone = loadItemAlerts(id).then((al) => {
      if (al.error) failed ??= al.error;
      else setAlerts(al.data!);
    });
    const machinesDone = supabase
      .from('machines')
      .select('id, name, platform, last_seen_at, revoked_at')
      .then((ma) => {
        if (ma.error) failed ??= ma.error.message;
        else setMachines(Object.fromEntries(rememberMachines(ma.data as Machine[]).map((m) => [m.id, m])));
      });
    const listDone = Promise.all([loadChecklist(), loadItemOrder()]).then(([list]) => {
      if (list.error) {
        failed ??= list.error;
        return;
      }
      const found = list.data!.find((i) => i.id === id) ?? null;
      setItem(found);
      setRank(itemRank(id));
      if (found && noteFor.current !== found.id) {
        noteFor.current = found.id;
        setNote(found.note ?? '');
      }
    });
    await Promise.all([alertsDone, machinesDone, listDone]);
    setError(failed ? errorText("Couldn't load this item", failed) : null);
    setNow(Date.now());
    setLoaded(true);
  }, [id]);

  useFocusEffect(
    useCallback(() => {
      load();
    }, [load]),
  );
  // Running starts and stops with no alert to say so.
  useLivePoll(load);

  const onRefresh = useCallback(async () => {
    setRefreshing(true);
    await load();
    setRefreshing(false);
  }, [load]);

  async function toggle() {
    if (!item) return;
    const checked = !item.checked_at;
    // Shows at once, like the list; a failure puts it back.
    setItem({ ...item, checked_at: checked ? new Date().toISOString() : null, done_suggested_at: null });
    setBusy(true);
    const failed = await setChecked(item.id, checked);
    setBusy(false);
    if (failed) {
      const { checked_at, done_suggested_at } = item;
      setItem((i) => (i && i.id === item.id ? { ...i, checked_at, done_suggested_at } : i));
      return setError(errorText(checked ? "Couldn't mark it done" : "Couldn't reopen it", failed));
    }
    recordCheck(item.id, checked, item.title);
  }

  async function saveNote() {
    if (!item || note.trim() === (item.note ?? '')) return;
    setSavingNote(true);
    const result = await setItemNote(item.id, note);
    setSavingNote(false);
    if ('error' in result) return setError(errorText("Couldn't save the note", result.error));
    setItem({ ...item, note: result.note });
    setNote(result.note ?? '');
    const itemId = item.id;
    const noteTo = (value: string) => async () => {
      const r = await setItemNote(itemId, value);
      return 'error' in r ? r.error : null;
    };
    recordAction(`Changed the note on “${item.title}”`, noteTo(item.note ?? ''), noteTo(result.note ?? ''));
  }

  // Top 1, 2 or 3 in its project (the others move down a place), or out of the person's order.
  async function pickPriority(place: number | null) {
    if (!item) return;
    const before = cachedItemOrder();
    const next = placedItemOrder(item.id, place);
    if (!next) return;
    const was = rank;
    setRank(place);
    const failed = await saveItemOrder(next);
    if (failed) {
      setRank(was);
      return setError(errorText("Couldn't set the priority", failed));
    }
    setRank(itemRank(item.id));
    recordAction(
      place === null ? `Took the priority off “${item.title}”` : `Made “${item.title}” #${place}`,
      () => saveItemOrder(before),
      () => saveItemOrder(next),
    );
  }

  // A tag, as the person's choice: theirs from now on, whatever the AI says.
  async function toggleTag(tag: ChecklistTag, on: boolean) {
    if (!item) return;
    const before = item.tags;
    setItem({ ...item, tags: { ...item.tags, [tag]: on ? 'person' : 'off' } });
    const result = await setItemTag(item.id, tag, on);
    if ('error' in result) {
      setItem({ ...item, tags: before });
      return setError(errorText("Couldn't change the tag", result.error));
    }
    setItem((i) => (i && i.id === item.id ? { ...i, tags: result.tags } : i));
    const itemId = item.id;
    const label = CHECKLIST_TAGS.find((t) => t.tag === tag)!.label;
    const tagTo = (value: boolean) => async () => {
      const r = await setItemTag(itemId, tag, value);
      return 'error' in r ? r.error : null;
    };
    recordAction(`${on ? 'Tagged' : 'Untagged'} “${item.title}” ${label}`, tagTo(!on), tagTo(on));
  }

  function startRename(current: string) {
    titleCancelled.current = false;
    setTitle(current);
  }

  // Renaming: Return or leaving the field saves, Escape (or an unchanged or empty title) leaves it as it was.
  async function saveTitle() {
    if (!item || title === null || titleCancelled.current) return;
    const next = title.replace(/\s+/g, ' ').trim();
    if (!next || next === item.title) return setTitle(null);
    // Return saves and then the field blurs: one save.
    titleCancelled.current = true;
    setSavingTitle(true);
    const result = await renameItem(item.id, next);
    setSavingTitle(false);
    if ('error' in result) {
      titleCancelled.current = false;
      return setError(errorText("Couldn't rename it", result.error));
    }
    setItem({ ...item, title: result.title, renamed: true });
    setTitle(null);
    const itemId = item.id;
    const renameTo = (value: string) => async () => {
      const r = await renameItem(itemId, value);
      return 'error' in r ? r.error : null;
    };
    recordAction(`Renamed “${item.title}”`, renameTo(item.title), renameTo(result.title));
  }

  // "Still working": the person disagrees with the AI's "looks done".
  async function dismiss() {
    if (!item) return;
    setBusy(true);
    const failed = await dismissSuggestion(item.id);
    setBusy(false);
    if (failed) return setError(errorText("Couldn't dismiss it", failed));
    setItem({ ...item, done_suggested_at: null, done_reason: null });
  }

  // Sent after UNDO_MS; the list it goes back to shows the Undo bar meanwhile.
  function remove() {
    if (!item) return;
    const itemId = item.id;
    deferRemoval([itemId], `Removed “${item.title}”`, () => removeChecked(itemId), () => {});
    if (router.canGoBack()) router.back();
    else router.replace('/');
  }

  // Archive (or restore) alerts here. Optimistic: an archived row moves under "Show N handled or archived", and a
  // restored one comes back up. A failed write puts them back on reload.
  const toggleArchived = useCallback(
    async (ids: string[], archived: boolean) => {
      const at = archived ? new Date().toISOString() : null;
      setAlerts((list) => list.map((a) => (ids.includes(a.id) ? { ...a, archived_at: at } : a)));
      const failed = await setArchived(ids, archived);
      if (failed) {
        setError(errorText(archived ? "Couldn't archive" : "Couldn't restore", failed));
        load();
        return;
      }
      const n = ids.length === 1 ? 'an alert' : `${ids.length} alerts`;
      recordAction(
        `${archived ? 'Archived' : 'Restored'} ${n}`,
        () => setArchived(ids, !archived),
        () => setArchived(ids, archived),
      );
    },
    [load],
  );

  function confirmArchiveOpen() {
    const ids = alerts.filter((a) => !a.resolved_at && !a.archived_at).map((a) => a.id);
    if (ids.length === 0) return;
    const what = ids.length === 1 ? 'this item’s open alert' : `this item’s ${ids.length} open alerts`;
    confirm(
      `Archive ${what}?`,
      `They move to the archive, where you can restore them for ${ARCHIVE_DAYS} days.`,
      'Archive',
      () => toggleArchived(ids, true),
    );
  }

  function renderAlert(a: AlertEvent) {
    const openIt = () => router.push({ pathname: '/alert/[id]', params: { id: a.id } });
    const row = { event: a, machine: machines[a.machine_id], now, onPress: openIt };
    // Handled alerts are in the archive whatever happens, so there's nothing to archive or restore (as in archive.tsx).
    if (a.resolved_at) return <AlertRow key={a.id} {...row} />;
    const archived = !!a.archived_at;
    const label = archived ? 'Restore' : 'Archive';
    const toggle = () => toggleArchived([a.id], !archived);
    return (
      <SwipeAction key={a.id} label={label} tone={archived ? 'restore' : 'archive'} onAction={toggle}>
        <AlertRow
          {...row}
          hoverAction={isComputer ? { label, onPress: toggle } : undefined}
          onLongPress={() => showAlertMenu(alertTitle(a), archived, openIt, toggle)}
        />
      </SwipeAction>
    );
  }

  // Undo and redo here put back whatever they set and show this item as it is now, note included.
  const stepped = useCallback(
    ({ entry, error: failed }: UndoResult, what: string, redone: boolean) => {
      if (!entry) return;
      if (failed) return setError(errorText(what, failed));
      // Removing this very item again: the page has nothing left to show.
      if (redone && entry.kind === 'remove' && entry.ids.includes(id)) {
        if (router.canGoBack()) router.back();
        else router.replace('/');
        return;
      }
      noteFor.current = null;
      load();
    },
    [id, load, router],
  );
  const undo = useCallback(async () => stepped(await undoLast(), "Couldn't undo that", false), [stepped]);
  const redo = useCallback(async () => stepped(await redoLast(), "Couldn't redo that", true), [stepped]);
  useUndoKey(undo, redo);

  const checked = !!item?.checked_at;
  const blurb = item ? itemBlurb(item) : null;
  const attention = item ? itemAttention(item) : null;
  const suggestion = item && !attention ? doneSuggestion(item) : null;
  const running = item && !item.checked_at ? runningText(item.running_since, now) : null;
  // A session row opens the session itself when it has a link (as an alert card's Open does), else its newest kept
  // alert. Alerts go after 30 days, archived ones after ARCHIVE_DAYS, so on a long-lived item there may be neither:
  // say so rather than do nothing.
  function openSession(s: ChecklistSession) {
    if (s.link && openable(s.link)) return openSessionLink(s.link).catch(() => setError("Couldn't open the session."));
    const id = s.event_id ?? s.latest_event_id;
    if (id) return router.push({ pathname: '/alert/[id]', params: { id } });
    setError(
      `No alerts from this session are kept any more (archived ones go after ${ARCHIVE_DAYS} days), so there's ` +
        'nothing to open here.',
    );
  }

  const runningCount = item?.sessions.filter((s) => s.running_since).length ?? 0;
  const openAlerts = alerts.filter((a) => !a.resolved_at && !a.archived_at);
  const pastAlerts = alerts.filter((a) => a.resolved_at || a.archived_at);
  const open = openAlerts.length;

  return (
    <>
      <Stack.Screen options={{ title: item?.project || 'Item' }} />
      <ScrollView
        style={{ backgroundColor: c.background }}
        contentInsetAdjustmentBehavior="automatic"
        contentContainerStyle={[styles.page, pageWidth]}
        refreshControl={<RefreshControl refreshing={refreshing} onRefresh={onRefresh} />}>
        {error && <Notice tone="error">{error}</Notice>}
        {loaded && !item && !error && (
          <Text style={[styles.empty, { color: c.secondary }]}>
            This item is gone. Done items are removed {CHECKED_DAYS} days after they’re marked done.
          </Text>
        )}
        {item && (
          <>
            <View style={styles.head}>
              {!checked && <RankBadge rank={rank} large />}
              {title !== null ? (
                <TextInput
                  value={title}
                  onChangeText={setTitle}
                  onSubmitEditing={saveTitle}
                  onBlur={saveTitle}
                  onKeyPress={(e) => {
                    if (e.nativeEvent.key === 'Escape') {
                      titleCancelled.current = true;
                      setTitle(null);
                    }
                  }}
                  autoFocus
                  selectTextOnFocus
                  returnKeyType="done"
                  keyboardAppearance={scheme}
                  maxLength={ITEM_TITLE_MAX}
                  editable={!savingTitle}
                  accessibilityLabel="Item title"
                  style={[styles.title, styles.titleInput, { color: c.text, borderColor: c.tint }]}
                />
              ) : (
                <Pressable
                  onPress={() => startRename(item.title)}
                  accessibilityRole="button"
                  accessibilityHint="Renames this item">
                  <Text style={[styles.title, { color: checked ? c.secondary : c.text }, checked && styles.struck]}>
                    {item.title}
                  </Text>
                </Pressable>
              )}
              {blurb && <Text style={[styles.blurb, { color: c.text }]}>{blurb}</Text>}
              <Text style={[styles.meta, { color: c.secondary }]}>
                {attention && (
                  <Text style={{ color: attention === 'failed' ? c.danger : c.warning }}>
                    {attention === 'failed' ? 'Failed' : 'Needs you'} ·{' '}
                  </Text>
                )}
                {[
                  item.project || 'No project',
                  `${alerts.length} ${alerts.length === 1 ? 'alert' : 'alerts'}${open ? `, ${open} open` : ''}`,
                  `added ${relativeTime(item.created_at, now)}`,
                ].join(' · ')}
              </Text>
              {running && (
                <Text style={[styles.meta, { color: c.success, fontWeight: '600' }]}>
                  ● {running}
                  {runningCount > 1 ? ` · ${runningCount} sessions working` : ''}
                </Text>
              )}
              {checked && <Text style={[styles.meta, { color: c.secondary }]}>{removedIn(item.checked_at!, now)}</Text>}
              {title === null && (
                <Text
                  style={[styles.rename, { color: c.tint }]}
                  onPress={() => startRename(item.title)}
                  accessibilityRole="button">
                  Rename
                </Text>
              )}
              {title !== null && (
                <Text style={[styles.meta, { color: c.secondary }]}>
                  {savingTitle ? 'Saving…' : 'The AI on your computer won’t change a title you set.'}
                </Text>
              )}
            </View>
            {suggestion && (
              <View style={[styles.suggestion, { backgroundColor: c.card, borderColor: c.tint }]}>
                <Text style={[styles.suggestionTitle, { color: c.tint }]}>Looks done</Text>
                <Text style={[styles.suggestionText, { color: c.text }]}>
                  {suggestion.reason ?? 'The AI on the computer thinks this work is finished.'}
                </Text>
                <Text style={[styles.suggestionNote, { color: c.secondary }]}>
                  A suggestion from the coding agent on your computer, after reading the session. Only you
                  mark items done.
                </Text>
              </View>
            )}
            <Button
              title={checked ? 'Reopen' : 'Mark done'}
              variant={checked ? 'plain' : 'primary'}
              disabled={busy}
              onPress={toggle}
            />
            {suggestion && <Button title="Still working" variant="plain" disabled={busy} onPress={dismiss} />}
            {checked && <Button title="Remove now" variant="destructive" disabled={busy} onPress={remove} />}

            {!checked && (
              <View style={styles.tags}>
                <PriorityChips rank={rank} onPick={pickPriority} />
                <Text style={[styles.noteHint, styles.tagsHint, { color: c.secondary }]}>
                  Its priority in {item.project || 'No project'}. Drag items on the checklist to order them freely.
                </Text>
              </View>
            )}
            <View style={styles.tags}>
              <TagChips tags={item.tags} onToggle={toggleTag} />
              <Text style={[styles.noteHint, styles.tagsHint, { color: c.secondary }]}>
                What it’s waiting for. The AI on your computer sets these too, but yours always win.
              </Text>
            </View>

            <Section title="Note" style={styles.noteSection}>
              <TextInput
                value={note}
                onChangeText={setNote}
                onBlur={saveNote}
                placeholder="Anything to remember: what's left, what you're waiting for, how to test it"
                placeholderTextColor={c.secondary}
                keyboardAppearance={scheme}
                maxLength={ITEM_NOTE_MAX}
                multiline
                editable={!savingNote}
                accessibilityLabel="Note on this item"
                style={[styles.noteInput, { color: c.text }]}
              />
            </Section>
            <Text style={[styles.noteHint, { color: c.secondary }]}>
              {savingNote
                ? 'Saving…'
                : 'Only you write it. The coding agent on your computer reads it when it sorts sessions and ' +
                  'judges whether this looks done.'}
            </Text>

            <Text style={[styles.sectionTitle, { color: c.secondary }]}>ALERTS</Text>
            {alerts.length === 0 ? (
              <Text style={[styles.note, { color: c.secondary }]}>
                No alerts kept for this item. Alerts are deleted after 24 hours on Free and 30 days with a seat; the
                item and its sessions stay until you mark it done.
              </Text>
            ) : (
              <>
                {open === 0 ? (
                  <Text style={[styles.note, { color: c.secondary }]}>No open alerts.</Text>
                ) : (
                  <View style={styles.alerts}>{openAlerts.map(renderAlert)}</View>
                )}
                {pastAlerts.length > 0 && (
                  <Text
                    style={[styles.rename, styles.showPast, { color: c.tint }]}
                    onPress={() => setShowPast((v) => !v)}
                    accessibilityRole="button">
                    {showPast
                      ? `Hide ${pastAlerts.length} handled or archived`
                      : `Show ${pastAlerts.length} handled or archived`}
                  </Text>
                )}
                {showPast && pastAlerts.length > 0 && (
                  <View style={styles.alerts}>{pastAlerts.map(renderAlert)}</View>
                )}
              </>
            )}
            {open > 0 && (
              <Button
                title={open === 1 ? 'Archive the open alert' : `Archive ${open} open alerts`}
                variant="plain"
                onPress={confirmArchiveOpen}
              />
            )}

            <Section title={`Sessions (${item.sessions.length})`} style={styles.sessions}>
              {item.sessions.map((s, i) => (
                <Row
                  key={`${s.tool}:${s.session_id}`}
                  title={s.label || toolName(s.tool)}
                  detail={[
                    runningText(s.running_since, now) && `● ${runningText(s.running_since, now)}`,
                    toolName(s.tool),
                    s.machine,
                    s.moved_at
                      ? `moved on ${relativeTime(s.moved_at, now)}`
                      : `last alert ${relativeTime(s.active_at, now)}`,
                    !s.event_id && !s.latest_event_id && !s.link && 'no alerts kept',
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                  last={i === item.sessions.length - 1}
                  onPress={() => openSession(s)}
                  accessibilityHint={s.link ? 'Opens the session' : "Opens the session's newest alert"}
                />
              ))}
            </Section>
          </>
        )}
      </ScrollView>
      <UndoBar onUndo={undo} onRedo={redo} />
    </>
  );
}

const styles = StyleSheet.create({
  page: { padding: 16, gap: 14, flexGrow: 1 },
  head: { gap: 6 },
  title: { fontSize: 24, fontWeight: '700' },
  struck: { textDecorationLine: 'line-through' },
  titleInput: { borderBottomWidth: 2, paddingVertical: 2 },
  rename: { fontSize: 15, fontWeight: '600', alignSelf: 'flex-start' },
  meta: { fontSize: 15 },
  blurb: { fontSize: 16, lineHeight: 22 },
  sectionTitle: { fontSize: 13, marginLeft: 16, marginTop: 10, marginBottom: -6 },
  alerts: { gap: 10 },
  showPast: { marginHorizontal: 16 },
  note: { fontSize: 14, lineHeight: 19, marginHorizontal: 16 },
  sessions: { marginTop: 10 },
  noteSection: { marginTop: 10 },
  tags: { gap: 8, marginTop: 6 },
  tagsHint: { marginTop: 0, marginHorizontal: 4 },
  noteInput: { fontSize: 17, lineHeight: 22, paddingHorizontal: 16, paddingTop: 12, paddingBottom: 12, minHeight: 72 },
  noteHint: { fontSize: 13, lineHeight: 18, marginTop: -8, marginHorizontal: 16 },
  empty: { fontSize: 16, textAlign: 'center', paddingTop: 40, lineHeight: 22 },
  suggestion: { borderRadius: 12, borderWidth: 1, padding: 14, gap: 4 },
  suggestionTitle: { fontSize: 15, fontWeight: '700' },
  suggestionText: { fontSize: 16, lineHeight: 22 },
  suggestionNote: { fontSize: 13, lineHeight: 18, marginTop: 4 },
});
