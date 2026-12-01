import { useFocusEffect, useRouter } from 'expo-router';
import { useCallback, useRef, useState, type ReactNode } from 'react';
import { Pressable, RefreshControl, StyleSheet, Text, View } from 'react-native';

import { ChecklistSearch } from '@/components/checklist-search';

import {
  DraggableItem,
  DraggableProject,
  DragScrollView,
  useItemDrag,
  useProjectDrag,
  type ProjectDrag,
} from '@/components/project-drag';
import { rankColors, tagLine } from '@/components/tag-chips';
import { Notice } from '@/components/ui';
import { UndoBar } from '@/components/undo-bar';
import { relativeTime } from '@/lib/alerts';
import {
  byProject,
  cachedChecklist,
  CHECKED_DAYS,
  clearChecklist,
  doneSuggestion,
  itemBlurb,
  loadChecklist,
  loadItemOrder,
  loadProjectOrder,
  itemAttention,
  movedItemOrder,
  movedOrder,
  removeChecked,
  removedIn,
  runningText,
  saveItemOrder,
  saveProjectOrder,
  searchChecklist,
  setChecked,
  TOP_RANKS,
  type ChecklistItem,
  type ChecklistProject,
} from '@/lib/checklist';
import {
  deferRemoval,
  recordAction,
  recordCheck,
  redoLast,
  undoLast,
  useUndoKey,
  useUndoStacks,
  withoutHidden,
  type UndoResult,
} from '@/lib/checklist-undo';
import { confirm } from '@/lib/confirm';
import { isComputer } from '@/lib/device';
import { errorText } from '@/lib/errors';
import { pageWidth } from '@/lib/layout';
import { useLivePoll } from '@/lib/live-poll';
import { useColors } from '@/lib/theme';

/** What the user's sessions are working on, one list per project (docs/PLAN.md §3b): the home screen. Claude files
 * each new session under the item it belongs to; only the person checks items off. Open items oldest first, checked
 * ones at the bottom until they're deleted CHECKED_DAYS after being checked.
 * `header` goes above everything (the home screen's switch and notices); `refreshKey` reloads when the alerts do;
 * `empty` replaces the text shown before there's anything (the home screen's setup prompt). */
export function ChecklistView({
  header,
  refreshKey,
  empty,
  bottomInset = 0,
}: {
  header?: ReactNode;
  refreshKey?: number;
  empty?: ReactNode;
  bottomInset?: number;
}) {
  const c = useColors();
  const [items, setItems] = useState<ChecklistItem[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());
  /** The person's project order, highest priority first; empty for the automatic one. */
  const [order, setOrder] = useState<string[]>([]);
  /** The person's item priority, highest first (every project's in one list); empty for the automatic order. */
  const [itemOrder, setItemOrder] = useState<string[]>([]);
  /** A project or item is being dragged: the page stops scrolling under it. */
  const [dragging, setDragging] = useState(false);
  /** What the search field holds; while it's not blank only matching items show, and nothing can be dragged. */
  const [query, setQuery] = useState('');
  /** Bumped when an order change starts and again when its save is done: a load that saw either keeps the order on
   * screen, since it may have read the database before the save (and would put the dragged project back). */
  const orderWrites = useRef(0);
  const itemOrderWrites = useRef(0);

  /** While a drag is on, reloads wait (a changed list would end the drag); one runs when it's dropped. */
  const draggingNow = useRef(false);
  const loadAfterDrag = useRef(false);

  const load = useCallback(async () => {
    if (draggingNow.current) {
      loadAfterDrag.current = true;
      return;
    }
    const seenOrder = orderWrites.current;
    const seenItemOrder = itemOrderWrites.current;
    const [{ data, error: failed }, saved, savedItems] = await Promise.all([
      loadChecklist(),
      loadProjectOrder(),
      loadItemOrder(),
    ]);
    // Dragged meanwhile: what came back is set aside, and the load after the drop shows it.
    if (draggingNow.current) {
      loadAfterDrag.current = true;
      return;
    }
    if (failed) setError(errorText("Couldn't load the checklist", failed));
    else {
      setError(null);
      setItems(withoutHidden(data!));
    }
    // A server without the order yet (or a failed load) just keeps the automatic one.
    // Kept as the same array when nothing changed, so a reload mid-drag doesn't end the drag (useProjectDrag resets
    // when the order does).
    if (saved.data && orderWrites.current === seenOrder) setOrder((o) => sameList(o, saved.data!));
    if (savedItems.data && itemOrderWrites.current === seenItemOrder)
      setItemOrder((o) => sameList(o, savedItems.data!));
    setNow(Date.now());
    setLoaded(true);
  }, []);

  // On focus, and again whenever the alerts reload (refreshKey), since new alerts may have filed a session somewhere new.
  useFocusEffect(
    useCallback(() => {
      // Back from an item's page: what was done there shows at once, not after the slow reload below.
      const cached = cachedChecklist();
      if (cached && !draggingNow.current) setItems(withoutHidden(cached));
      load();
      // refreshKey isn't read; changing it is what asks for the reload.
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [load, refreshKey]),
  );
  // Running starts and stops with no alert, so a phone looks again every 15 s. On a computer the home screen already
  // reloads the alerts that often, and refreshKey brings this along.
  useLivePoll(load, 15_000, !isComputer);

  const toggle = useCallback(
    async (item: ChecklistItem) => {
      const checked = !item.checked_at;
      // Moves at once; the server's order (checked to the bottom) is the same as this one.
      setItems((list) => withChecked(list, item.id, checked));
      const failed = await setChecked(item.id, checked);
      if (failed) {
        setError(errorText(checked ? "Couldn't mark it done" : "Couldn't reopen it", failed));
        load();
      } else recordCheck(item.id, checked, item.title);
    },
    [load],
  );

  const failedLater = useCallback(
    (what: string) => (failed: string) => {
      setError(errorText(what, failed));
      load();
    },
    [load],
  );

  /** Takes checked items off at once rather than waiting CHECKED_DAYS: one (its Remove), or all (no id). Sent after
   * UNDO_MS, one item at a time, so an item checked meanwhile isn't taken too. */
  const remove = useCallback(
    (id?: string) => {
      const gone = items.filter((i) => i.checked_at && (id === undefined || i.id === id));
      setItems((list) => list.filter((i) => !gone.includes(i)));
      deferRemoval(
        gone.map((i) => i.id),
        gone.length === 1 ? `Removed “${gone[0].title}”` : `Removed ${gone.length} items`,
        async () => {
          for (const i of gone) {
            const failed = await removeChecked(i.id);
            if (failed) return failed;
          }
          return null;
        },
        failedLater("Couldn't remove it"),
      );
    },
    [items, failedLater],
  );

  // After an undo or redo: shows what it did at once, then the checklist as it is now.
  const stepped = useCallback(
    ({ entry, error: failed, checked }: UndoResult, what: string) => {
      if (!entry) return;
      if (failed) setError(errorText(what, failed));
      else if (entry.kind === 'check') setItems((list) => withChecked(list, entry.id, checked!));
      else if (entry.kind === 'remove') setItems((list) => withoutHidden(list));
      load();
    },
    [load],
  );
  const undo = useCallback(async () => stepped(await undoLast(), "Couldn't undo that"), [stepped]);
  const redo = useCallback(async () => stepped(await redoLast(), "Couldn't redo that"), [stepped]);
  useUndoKey(undo, redo);
  const stacks = useUndoStacks();

  const onDragging = useCallback(
    (on: boolean) => {
      draggingNow.current = on;
      setDragging(on);
      if (!on && loadAfterDrag.current) {
        loadAfterDrag.current = false;
        load();
      }
    },
    [load],
  );

  const onRefresh = useCallback(async () => {
    setRefreshing(true);
    await load();
    setRefreshing(false);
  }, [load]);

  /** A project dragged from place `from` to `to`. Saved at once; the order is the same on every phone and computer. */
  const move = async (from: number, to: number) => {
    const next = movedOrder(
      projects.map((p) => p.project),
      order,
      from,
      to,
    );
    const before = order;
    orderWrites.current++;
    setOrder(next);
    const failed = await saveProjectOrder(next);
    orderWrites.current++;
    if (failed) {
      setError(errorText("Couldn't save the order", failed));
      load();
    } else {
      const name = projects[from]?.project || 'No project';
      recordAction(`Moved ${name} to place ${to + 1}`, () => saveProjectOrder(before), () => saveProjectOrder(next));
    }
  };

  /** An open item of project `p` dragged from place `from` to `to`: every open item of the project gets its place, and
   * the first TOP_RANKS a badge. Saved at once, and undoable. */
  const moveItem = async (p: ChecklistProject, from: number, to: number) => {
    const before = itemOrder;
    const next = movedItemOrder(p, itemOrder, from, to);
    itemOrderWrites.current++;
    setItemOrder(next);
    const failed = await saveItemOrder(next);
    itemOrderWrites.current++;
    if (failed) {
      setError(errorText("Couldn't save the priority", failed));
      load();
    } else {
      const title = p.items[from]?.title ?? 'the item';
      recordAction(`Moved “${title}” to #${to + 1}`, () => saveItemOrder(before), () => saveItemOrder(next));
    }
  };

  const clearItemOrder = async () => {
    const before = itemOrder;
    itemOrderWrites.current++;
    setItemOrder([]);
    const failed = await saveItemOrder([]);
    itemOrderWrites.current++;
    if (failed) {
      setError(errorText("Couldn't clear the priorities", failed));
      load();
    } else recordAction('Cleared item priorities', () => saveItemOrder(before), () => saveItemOrder([]));
  };

  const confirmClear = () =>
    confirm(
      'Clear the checklist?',
      'Every item goes, done or not. Your alerts stay, and each session is sorted again the next time it alerts.',
      'Clear',
      () => {
        const ids = items.map((i) => i.id);
        setItems([]);
        deferRemoval(ids, 'Cleared the checklist', clearChecklist, failedLater("Couldn't clear the checklist"));
      },
    );

  const searching = query.trim().length > 0;
  const allProjects = byProject(items, order, itemOrder);
  // Matches keep their projects' order and their own; dragging is off while searching, so the hidden ones keep their
  // places too.
  // Badges keep the place each item has in its whole project, not among the matches.
  const projects = searching
    ? byProject(searchChecklist(items, query), order, itemOrder).map((p) => ({
        ...p,
        ranks: allProjects.find((all) => all.project === p.project)?.ranks ?? p.ranks,
      }))
    : allProjects;
  // Reset by what's on screen, not the saved order's identity: a reload that changes nothing must not end a drag.
  const { drag, scrollRef } = useProjectDrag(projects.map((p) => p.project).join('\n'), projects.length);
  const checkedCount = items.filter((i) => i.checked_at).length;

  return (
    <>
      <DragScrollView
        ref={scrollRef}
        onContentSizeChange={(_, h) => drag.contentH.set(h)}
        scrollEnabled={!dragging}
        keyboardDismissMode="on-drag"
        keyboardShouldPersistTaps="handled"
        style={{ backgroundColor: c.background }}
        contentInsetAdjustmentBehavior="automatic"
        contentContainerStyle={[styles.page, pageWidth, { paddingBottom: 16 + bottomInset }]}
        refreshControl={<RefreshControl refreshing={refreshing} onRefresh={onRefresh} />}>
        {header}
        {error && <Notice tone="error">{error}</Notice>}
        {allProjects.length > 0 && (
          <ChecklistSearch query={query} onChange={setQuery} />
        )}
        {searching ? (
          <Text style={[styles.note, { color: c.secondary }]}>
            {projects.length === 0
              ? `Nothing on the checklist matches “${query.trim()}”.`
              : (() => {
                  const n = projects.reduce((sum, p) => sum + p.items.length, 0);
                  return `${n} matching item${n === 1 ? '' : 's'}. Clear the search to drag items.`;
                })()}
          </Text>
        ) : loaded && projects.length === 0 ? (
          (empty ?? (
            <Text style={[styles.empty, { color: c.secondary }]}>
              Nothing yet. After a session’s first alert, the coding agent on its computer reads it and puts the work
              here, with sessions on the same task sharing an item. Questions and quick chores stay off. Only you check
              items off.
            </Text>
          ))
        ) : (
          projects.length > 0 && (
            <Text style={[styles.note, { color: c.secondary }]}>
              What your sessions are working on, by project. The AI marks items that look done, but only you mark them
              done; done items are removed{' '}
              {CHECKED_DAYS} days later, or at once with Remove.
              {itemOrder.length === 0 && projects.some((p) => p.open > 1)
                ? isComputer
                  ? ' Drag an item by ⠿ to rank it in its project; the top three get #1, #2 and #3.'
                  : ' Hold an item, then drag it up or down to rank it in its project; the top three get #1, #2 and #3.'
                : ''}
            </Text>
          )
        )}

        {projects.map((p, index) => (
          <DraggableProject
            key={p.project}
            drag={drag}
            index={index}
            count={searching ? 1 : projects.length}
            name={p.project || 'No project'}
            onMove={move}
            onDragging={onDragging}
            header={
              <>
                <Text style={[styles.projectTitle, { color: c.secondary }]}>{(p.project || 'No project').toUpperCase()}</Text>
                <Text style={[styles.projectCount, { color: c.secondary }]}>
                  {p.open === 0 ? 'All done' : `${p.open} open`}
                </Text>
              </>
            }>
            <ProjectItems
              project={p}
              drag={drag}
              now={now}
              onToggle={toggle}
              onRemove={remove}
              onMove={moveItem}
              onDragging={onDragging}
              still={searching}
            />
          </DraggableProject>
        ))}

        {projects.length > 0 && !searching && (
          <View style={styles.footer}>
            {(stacks.undo || stacks.redo) && (
              <View style={styles.undoRow}>
                {stacks.undo && (
                  <Pressable onPress={undo} hitSlop={8} style={[styles.clear, styles.shrink]} accessibilityRole="button">
                    <Text style={[styles.clearText, { color: c.tint }]} numberOfLines={1}>
                      Undo: {stacks.undo.label}
                    </Text>
                  </Pressable>
                )}
                {stacks.redo && (
                  <Pressable onPress={redo} hitSlop={8} style={styles.clear} accessibilityRole="button">
                    <Text style={[styles.clearText, { color: c.tint }]}>Redo</Text>
                  </Pressable>
                )}
              </View>
            )}
            {checkedCount > 0 && (
              <Pressable onPress={() => remove()} hitSlop={8} style={styles.clear} accessibilityRole="button">
                <Text style={[styles.clearText, { color: c.tint }]}>
                  Remove {checkedCount === 1 ? 'the done item' : `${checkedCount} done items`}
                </Text>
              </Pressable>
            )}
            {projects.some((p) => p.ranks.size > 0) && (
              <Pressable onPress={clearItemOrder} hitSlop={8} style={styles.clear} accessibilityRole="button">
                <Text style={[styles.clearText, { color: c.secondary }]}>Clear item priorities</Text>
              </Pressable>
            )}
            <Pressable onPress={confirmClear} hitSlop={8} style={styles.clear} accessibilityRole="button">
              <Text style={[styles.clearText, { color: c.secondary }]}>Clear checklist</Text>
            </Pressable>
          </View>
        )}
      </DragScrollView>
      <UndoBar bottom={bottomInset} onUndo={undo} onRedo={redo} />
    </>
  );
}

/** `next`, or `current` itself when they hold the same entries in the same order. */
function sameList(current: string[], next: string[]): string[] {
  return current.length === next.length && current.every((v, n) => v === next[n]) ? current : next;
}

/** `list` with item `id` checked or not; byProject puts it in its place. */
function withChecked(list: ChecklistItem[], id: string, checked: boolean): ChecklistItem[] {
  // Checking or unchecking answers the AI's "looks done" (set_checklist_item_checked clears it too).
  return list.map((i) =>
    i.id === id ? { ...i, checked_at: checked ? new Date().toISOString() : null, done_suggested_at: null } : i,
  );
}

/** One project's card: its open items, each dragged by its handle to set its priority, then its checked ones. */
function ProjectItems({
  project: p,
  drag,
  now,
  onToggle,
  onRemove,
  onMove,
  onDragging,
  still,
}: {
  project: ChecklistProject;
  drag: ProjectDrag;
  now: number;
  onToggle: (item: ChecklistItem) => void;
  onRemove: (id: string) => void;
  onMove: (p: ChecklistProject, from: number, to: number) => void;
  onDragging: (dragging: boolean) => void;
  /** Search results: shown as they are, with no dragging. */
  still?: boolean;
}) {
  const c = useColors();
  const itemDrag = useItemDrag(drag, p.items.map((i) => i.id).join(), p.open);
  return (
    <View style={[styles.card, { backgroundColor: c.card }]}>
      {p.items.map((item, index) => {
        const row = (handle?: ReactNode) => (
          <ItemRow
            item={item}
            now={now}
            last={index === p.items.length - 1}
            rank={p.ranks.get(item.id)}
            handle={handle}
            onToggle={() => onToggle(item)}
            onRemove={() => onRemove(item.id)}
          />
        );
        return index < p.open && !still ? (
          <DraggableItem
            key={item.id}
            drag={itemDrag}
            index={index}
            count={p.open}
            name={item.title}
            onMove={(a, b) => onMove(p, a, b)}
            onDragging={onDragging}>
            {row}
          </DraggableItem>
        ) : (
          <View key={item.id}>{row()}</View>
        );
      })}
    </View>
  );
}

/** The #1, #2, #3 badge on an item the person ranked in the top TOP_RANKS of its project; nothing for the rest. */
export function RankBadge({ rank, large }: { rank: number | null | undefined; large?: boolean }) {
  const c = useColors();
  if (!rank || rank > TOP_RANKS) return null;
  const [bg, fg] = rankColors(c, rank);
  return (
    <View
      style={[styles.rank, large && styles.rankLarge, { backgroundColor: bg }]}
      accessible
      accessibilityLabel={`Top ${rank} priority`}>
      <Text style={[styles.rankText, large && styles.rankTextLarge, { color: fg }]}>#{rank}</Text>
    </View>
  );
}


/** One item: its checkbox, and the rest of the row opens the item's page with its alerts. */
export function ItemRow({
  item,
  now,
  last,
  rank,
  handle,
  onToggle,
  onRemove,
}: {
  item: ChecklistItem;
  now: number;
  last: boolean;
  /** Its place in its project when the person ranked it (1 is the top); the first TOP_RANKS get a badge. */
  rank?: number;
  /** The drag handle, in the row's left padding; absent when the item can't be dragged. */
  handle?: ReactNode;
  onToggle: () => void;
  /** Shown on checked items: removes it now instead of CHECKED_DAYS after it was checked. */
  onRemove?: () => void;
}) {
  const c = useColors();
  const router = useRouter();
  const checked = !!item.checked_at;
  const attention = itemAttention(item);
  const suggestion = attention ? null : doneSuggestion(item);
  const running = checked ? null : runningText(item.running_since, now);
  const blurb = itemBlurb(item);
  const tags = checked ? null : tagLine(item.tags);
  const computers = [...new Set(item.sessions.map((s) => s.machine))].join(', ');
  const count = item.alerts > 0 ? item.alerts : item.sessions.length;
  const noun = item.alerts > 0 ? 'alert' : 'session';
  const detail = checked
    ? removedIn(item.checked_at!, now)
    : [`${count} ${noun}${count === 1 ? '' : 's'}`, computers, relativeTime(item.active_at, now)]
        .filter(Boolean)
        .join(' · ');

  return (
    <View
      style={[
        styles.row,
        handle ? styles.rowWithHandle : null,
        !last && { borderBottomColor: c.border, borderBottomWidth: StyleSheet.hairlineWidth },
      ]}>
      {handle}
      <Checkbox checked={checked} suggested={!!suggestion} label={item.title} onPress={onToggle} />
      <Pressable
        onPress={() => router.push({ pathname: '/item/[id]', params: { id: item.id } })}
        style={({ pressed }) => [styles.rowBody, pressed && styles.pressed]}
        accessibilityRole="button"
        accessibilityHint="Opens the item and its alerts">
        <View style={styles.rowText}>
          <View style={styles.titleLine}>
            {!checked && <RankBadge rank={rank} />}
            <Text
              style={[styles.title, styles.titleText, { color: checked ? c.secondary : c.text }, checked && styles.struck]}
              numberOfLines={2}>
              {item.title}
            </Text>
          </View>
          {item.note && !checked && (
            <Text style={[styles.itemNote, { color: c.text }]} numberOfLines={2}>
              <Text style={{ fontWeight: '600' }}>Note: </Text>
              {item.note}
            </Text>
          )}
          {blurb && !checked && (
            <Text style={[styles.blurb, { color: c.secondary }]} numberOfLines={2}>
              {blurb}
            </Text>
          )}
          <Text style={[styles.detail, { color: c.secondary }]} numberOfLines={1}>
            {attention && (
              <Text style={{ color: attention === 'failed' ? c.danger : c.warning }}>
                {attention === 'failed' ? 'Failed' : 'Needs you'} ·{' '}
              </Text>
            )}
            {running && <Text style={{ color: c.success, fontWeight: '600' }}>● {running} · </Text>}
            {suggestion && <Text style={{ color: c.tint, fontWeight: '600' }}>Looks done · </Text>}
            {tags && <Text style={{ color: c.text, fontWeight: '600' }}>{tags} · </Text>}
            {detail}
          </Text>
        </View>
        {!(checked && onRemove) && <Text style={[styles.chevron, { color: c.secondary }]}>›</Text>}
      </Pressable>
      {checked && onRemove && (
        <Pressable
          onPress={onRemove}
          hitSlop={8}
          style={({ pressed }) => [styles.remove, pressed && styles.pressed]}
          accessibilityRole="button"
          accessibilityLabel={`Remove ${item.title}`}>
          <Text style={[styles.removeText, { color: c.tint }]}>Remove</Text>
        </Pressable>
      )}
    </View>
  );
}

/** The round checkbox; only a person's tap sets it. `suggested`: the AI thinks the item looks done, so the ring takes
 * the accent color, still empty. */
export function Checkbox({
  checked,
  suggested,
  label,
  onPress,
}: {
  checked: boolean;
  suggested?: boolean;
  label: string;
  onPress: () => void;
}) {
  const c = useColors();
  return (
    <Pressable
      onPress={onPress}
      hitSlop={10}
      accessibilityRole="checkbox"
      accessibilityState={{ checked }}
      accessibilityLabel={label}
      accessibilityHint={suggested && !checked ? 'Looks done, says the AI. Tap to mark it done.' : undefined}
      style={[
        styles.box,
        { borderColor: checked || suggested ? c.tint : c.secondary },
        checked && { backgroundColor: c.tint },
      ]}>
      {checked && <Text style={[styles.tick, { color: c.tintText }]}>✓</Text>}
    </Pressable>
  );
}

const styles = StyleSheet.create({
  page: { padding: 16, gap: 16, flexGrow: 1 },
  note: { fontSize: 14, lineHeight: 19 },
  empty: { fontSize: 16, textAlign: 'center', paddingTop: 40, paddingHorizontal: 8, lineHeight: 22 },
  projectTitle: { fontSize: 13 },
  projectCount: { fontSize: 13 },
  card: { borderRadius: 12, overflow: 'hidden' },
  row: { flexDirection: 'row', alignItems: 'flex-start', paddingLeft: 16 },
  // The handle takes the left padding's place, so the checkbox stays where it is.
  rowWithHandle: { paddingLeft: 0 },
  titleLine: { flexDirection: 'row', alignItems: 'flex-start', gap: 6 },
  titleText: { flex: 1 },
  rank: { borderRadius: 6, paddingHorizontal: 6, paddingVertical: 1, marginTop: 1 },
  rankLarge: { borderRadius: 8, paddingHorizontal: 10, paddingVertical: 3, marginTop: 0, alignSelf: 'flex-start' },
  rankText: { fontSize: 13, fontWeight: '700', lineHeight: 18 },
  rankTextLarge: { fontSize: 15, lineHeight: 20 },
  box: {
    width: 24,
    height: 24,
    borderRadius: 12,
    borderWidth: 2,
    marginTop: 13,
    alignItems: 'center',
    justifyContent: 'center',
  },
  tick: { fontSize: 14, fontWeight: '700', lineHeight: 16 },
  rowBody: { flex: 1, flexDirection: 'row', alignItems: 'center', paddingVertical: 12, paddingLeft: 12, paddingRight: 12 },
  rowText: { flex: 1, gap: 2 },
  chevron: { fontSize: 24, marginLeft: 8 },
  title: { fontSize: 17 },
  struck: { textDecorationLine: 'line-through' },
  detail: { fontSize: 14 },
  blurb: { fontSize: 14, lineHeight: 19 },
  itemNote: { fontSize: 14, lineHeight: 19 },
  remove: { alignSelf: 'center', paddingHorizontal: 16, paddingVertical: 12 },
  removeText: { fontSize: 15, fontWeight: '600' },
  footer: { alignItems: 'center', gap: 12 },
  clear: { alignSelf: 'center', paddingVertical: 4 },
  clearText: { fontSize: 14 },
  pressed: { opacity: 0.6 },
  shrink: { flexShrink: 1 },
  undoRow: { flexDirection: 'row', gap: 20, maxWidth: '100%', paddingHorizontal: 8 },
});
