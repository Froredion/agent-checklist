import { useFocusEffect } from 'expo-router';
import { useCallback, useEffect, useState } from 'react';
import { Platform } from 'react-native';

import { setChecked } from './checklist';

/** Undo and redo for the checklist: Cmd+Z / Ctrl+Z and Cmd+Shift+Z / Ctrl+Shift+Z / Ctrl+Y on the web and in the
 * desktop app, and the Undo bar (components/undo-bar.tsx) on every platform, which a phone has no keys for: it shows
 * after every change for BAR_MS with Undo, and after an undo with Redo. Checking, unchecking, renaming, notes and archiving alerts undo by
 * setting things back. Removing and clearing delete on the server, which can't be undone there, so they wait UNDO_MS
 * before being sent: until then the items are only hidden here, and undoing shows them again. Kept for the app's
 * lifetime, so a Remove on an item's page can be undone back on the list. A new action empties the redo stack. */

/** How long a removal waits before it's sent, and so how long it can be undone. */
export const UNDO_MS = 10_000;

type RemoveEntry = {
  kind: 'remove';
  ids: string[];
  label: string;
  commit: () => Promise<string | null>;
  timer: ReturnType<typeof setTimeout> | null;
};
/** A check or uncheck. `checked` is the state undoing puts back; redoing puts back the other one. */
type CheckEntry = { kind: 'check'; id: string; checked: boolean; label: string };
/** Anything else that can be set back and forth (a rename, a note, archiving alerts). */
type ActionEntry = {
  kind: 'action';
  label: string;
  undo: () => Promise<string | null>;
  redo: () => Promise<string | null>;
};
export type UndoEntry = CheckEntry | ActionEntry | RemoveEntry;

const stack: UndoEntry[] = [];
const redoStack: UndoEntry[] = [];
/** Items removed here whose removal hasn't been sent yet. */
const hiddenIds = new Set<string>();
const listeners = new Set<() => void>();

/** How long the Undo bar stays after a change (a removal's stays until it's sent). */
export const BAR_MS = 8_000;
/** The newest change, or undo or redo of one, for the Undo bar. */
let latest: { entry: UndoEntry; undone: boolean; at: number } | null = null;

function changed() {
  for (const l of listeners) l();
}

function push(entry: UndoEntry) {
  stack.push(entry);
  redoStack.length = 0;
  latest = { entry, undone: false, at: Date.now() };
  changed();
}

/** Drops the items a removal still waiting to be sent would delete. */
export function withoutHidden<T extends { id: string }>(items: T[]): T[] {
  return hiddenIds.size === 0 ? items : items.filter((i) => !hiddenIds.has(i.id));
}

/** Remembers a check or uncheck that was just made, so it can be undone. */
export function recordCheck(id: string, nowChecked: boolean, title: string) {
  push({ kind: 'check', id, checked: !nowChecked, label: nowChecked ? `Marked “${title}” done` : `Reopened “${title}”` });
}

/** Remembers an action that was just made, with how to set it back (`undo`) and do it again (`redo`). */
export function recordAction(label: string, undo: () => Promise<string | null>, redo: () => Promise<string | null>) {
  push({ kind: 'action', label, undo, redo });
}

/** Starts (or, on redo, restarts) a removal's wait: its items hide, and the delete is sent after UNDO_MS. */
function startRemoval(entry: RemoveEntry) {
  for (const id of entry.ids) hiddenIds.add(id);
  entry.timer = setTimeout(() => entry.commit(), UNDO_MS);
}

/** Hides `ids` now and runs `commit` (the real delete) after UNDO_MS unless undone first. `onError` hears a failed
 * commit. */
export function deferRemoval(ids: string[], label: string, commit: () => Promise<string | null>, onError: (e: string) => void) {
  if (ids.length === 0) return;
  const entry: RemoveEntry = {
    kind: 'remove',
    ids,
    label,
    commit: async () => {
      if (entry.timer) clearTimeout(entry.timer);
      entry.timer = null;
      const at = stack.indexOf(entry);
      if (at >= 0) stack.splice(at, 1);
      const failed = await commit();
      for (const id of ids) hiddenIds.delete(id);
      changed();
      if (failed) onError(failed);
      return failed;
    },
    timer: null,
  };
  startRemoval(entry);
  push(entry);
}

/** Sends every removal still waiting, at once: the page is going away, and leaving them unsent would bring the items
 * back next time. */
function flushRemovals() {
  for (const entry of [...stack]) {
    if (entry.kind === 'remove' && entry.timer) entry.commit();
  }
}
if (Platform.OS === 'web' && typeof window !== 'undefined') window.addEventListener('pagehide', flushRemovals);

export type UndoResult = {
  entry: UndoEntry | null;
  error: string | null;
  /** For a check: whether the item is checked now. */
  checked?: boolean;
};

/** Sets `entry` back (undo) or does it again (redo). */
async function apply(entry: UndoEntry, undo: boolean): Promise<UndoResult> {
  if (entry.kind === 'remove') {
    if (undo) {
      if (entry.timer) clearTimeout(entry.timer);
      entry.timer = null;
      for (const id of entry.ids) hiddenIds.delete(id);
    } else startRemoval(entry);
    return { entry, error: null };
  }
  if (entry.kind === 'check') {
    const checked = undo ? entry.checked : !entry.checked;
    return { entry, error: await setChecked(entry.id, checked), checked };
  }
  return { entry, error: await (undo ? entry.undo() : entry.redo()) };
}

/** Moves the newest entry of `from` to `to` after setting it back or doing it again. A failed one stays where it was. */
async function step(from: UndoEntry[], to: UndoEntry[], undo: boolean): Promise<UndoResult> {
  const entry = from.pop();
  if (!entry) return { entry: null, error: null };
  const result = await apply(entry, undo);
  (result.error ? from : to).push(entry);
  if (!result.error) latest = { entry, undone: undo, at: Date.now() };
  changed();
  return result;
}

/** Undoes the newest action. Returns it (null when there was nothing to undo) and the error when undoing failed. */
export function undoLast(): Promise<UndoResult> {
  return step(stack, redoStack, true);
}

/** Does the newest undone action again. Returns it (null when there was nothing to redo) and the error when it failed. */
export function redoLast(): Promise<UndoResult> {
  return step(redoStack, stack, false);
}

/** Re-renders the caller whenever the undo or redo stack changes. */
function useStacks() {
  const [, setTick] = useState(0);
  useEffect(() => {
    const l = () => setTick((t) => t + 1);
    listeners.add(l);
    return () => {
      listeners.delete(l);
    };
  }, []);
}

/** What the Undo bar shows: the newest change (or the one just undone), whether it was undone, and whether there's
 * anything to undo or redo now. Null once BAR_MS has passed (a removal still waiting stays until it's sent) or when
 * something else has happened to the stacks since. Re-renders when that changes. */
export function useUndoBar(): { entry: UndoEntry; undone: boolean; canUndo: boolean; canRedo: boolean } | null {
  useStacks();
  // The `at` of the change whose BAR_MS has run out.
  const [expired, setExpired] = useState<number | null>(null);
  const at = latest?.at;
  useEffect(() => {
    if (at === undefined) return;
    const t = setTimeout(() => setExpired(at), Math.max(0, at + BAR_MS - Date.now()));
    return () => clearTimeout(t);
  }, [at]);
  if (!latest) return null;
  const { entry, undone } = latest;
  // Still where the bar's button would find it: undo takes the newest done one, redo the newest undone one.
  if ((undone ? redoStack : stack).at(-1) !== entry) return null;
  const waiting = entry.kind === 'remove' && !!entry.timer;
  if (!waiting && expired === latest.at) return null;
  return { entry, undone, canUndo: stack.length > 0, canRedo: redoStack.length > 0 };
}

/** The newest change that can be undone and the newest that can be redone, for undo and redo buttons that don't go
 * away (the checklist's footer). */
export function useUndoStacks(): { undo: UndoEntry | null; redo: UndoEntry | null } {
  useStacks();
  return { undo: stack.at(-1) ?? null, redo: redoStack.at(-1) ?? null };
}

/** Forgets that the bar was showing, so it hides now (its ✕). */
export function hideUndoBar() {
  latest = null;
  changed();
}

/** Cmd+Z (macOS) / Ctrl+Z elsewhere runs `onUndo`, and Cmd+Shift+Z / Ctrl+Shift+Z / Ctrl+Y runs `onRedo`, while
 * this screen is focused, on the web and in the desktop app. Left alone while typing in a field, so a field's own undo
 * and redo still work. */
export function useUndoKey(onUndo: () => void, onRedo: () => void) {
  useFocusEffect(
    useCallback(() => {
      if (Platform.OS !== 'web' || typeof window === 'undefined') return;
      const onKey = (e: KeyboardEvent) => {
        if (e.defaultPrevented || e.altKey || !(e.metaKey || e.ctrlKey)) return;
        const key = e.key.toLowerCase();
        const redo = (key === 'z' && e.shiftKey) || (key === 'y' && e.ctrlKey && !e.shiftKey);
        if (!redo && (key !== 'z' || e.shiftKey)) return;
        const t = e.target as HTMLElement | null;
        if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
        if ((redo ? redoStack : stack).length === 0) return;
        e.preventDefault();
        (redo ? onRedo : onUndo)();
      };
      window.addEventListener('keydown', onKey);
      return () => window.removeEventListener('keydown', onKey);
    }, [onUndo, onRedo]),
  );
}
