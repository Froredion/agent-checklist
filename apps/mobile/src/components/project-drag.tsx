import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Platform, StyleSheet, Text, View } from 'react-native';
import { Gesture, GestureDetector, ScrollView } from 'react-native-gesture-handler';
import Animated, {
  measure,
  runOnJS,
  scrollTo,
  useAnimatedReaction,
  useAnimatedRef,
  useAnimatedStyle,
  useFrameCallback,
  useScrollOffset,
  useSharedValue,
  withTiming,
  type SharedValue,
} from 'react-native-reanimated';

import { useColors } from '@/lib/theme';

// Drag a project by its header to change its priority on the checklist (docs/PLAN.md §3b). The groups have different
// heights, so each one's place comes from its own layout; while one is dragged, the others between its old and new
// place slide by its height to make room, and dropping it saves the new order. Holding it near the top or bottom of the
// list scrolls the list, faster the closer it is to the edge, so a project can travel past what's on screen.
// Items inside a project are dragged the same way (useItemDrag, DraggableItem) to set their priority: on a phone by
// holding anywhere on the row, on a computer by their handle.
//
// Each of these was a bug a person hit; test/checklist-drag.mjs (`npm run test:drag`) covers them. Run it before
// changing this file, the checklist's loading, or the desktop window's config, and don't "simplify" them away:
// - Where it lands goes by the dragged group's edges, not its middle (targetIndex): with middles, a tall project could
//   hardly move up a place. [tallOneUp, oneDownOneUp]
// - The drag follows the pointer from where it went down (`pressY`), not the pan's translation, which starts a few points
//   later on the web, so the group trailed the pointer and landed a place short. [lastToFirstOnScreen]
// - A drag resets only when the order on screen changes (useProjectDrag's key in checklist-view.tsx), and the checklist
//   holds its reloads while a drag is on: live updates reload it often, and a reload used to end the drag unsaved.
//   [heldThroughAReload]
// - Holding near the list's edge scrolls it, so a project far down can reach the top. [farToTheTop]
// - The desktop window has `acceptFirstMouse` (apps/desktop/src-tauri/tauri.conf.json): without it a press on the Mac
//   app while another app is active only activates the window and the drag does nothing. Not covered by the test (it
//   needs the real app); check by hand with a real mouse from another app.

/** The list the projects are in: scrolled by the drag when the pointer nears its edges. */
export const DragScrollView = Animated.createAnimatedComponent(ScrollView);

/** How close to the list's top or bottom edge (in points) the pointer starts scrolling it, and its fastest speed. */
const EDGE = 72;
const MAX_SPEED = 14; // points per frame at 60 fps

type Layout = { y: number; h: number };

/** The list's scrolling, shared by its project drag and every project's item drag. */
type ListScroll = {
  scrollRef: ReturnType<typeof useAnimatedRef<Animated.ScrollView>>;
  scrollY: SharedValue<number>;
  minScrollY: SharedValue<number>;
  band: SharedValue<{ top: number; bottom: number }>;
  contentH: SharedValue<number>;
};

/** Shared between the groups (or items) of one list: who is being dragged, where to, and every one's place. */
export type ProjectDrag = {
  from: SharedValue<number>;
  to: SharedValue<number>;
  dy: SharedValue<number>;
  layouts: SharedValue<Record<number, Layout>>;
  /** The list's scroll position, and the lowest it has been: on iOS the top is a negative offset under the header. */
  scrollY: SharedValue<number>;
  minScrollY: SharedValue<number>;
  /** Where the drag started scrolling from, the finger's own movement, and how fast the edge is scrolling now. */
  startScroll: SharedValue<number>;
  moved: SharedValue<number>;
  speed: SharedValue<number>;
  /** The list's visible band on screen (absolute y), measured when a drag starts. */
  band: SharedValue<{ top: number; bottom: number }>;
  contentH: SharedValue<number>;
  count: SharedValue<number>;
  /** Space between neighbours, so one moving past another moves by its height plus this. */
  gap: number;
  /** The list's scrolling, for item drags inside it. */
  list: ListScroll;
};

/** The drag state for one list, and the ref its DragScrollView takes (kept apart: the groups never touch the ref). */
export function useProjectDrag(order: unknown, count: number) {
  const scrollRef = useAnimatedRef<Animated.ScrollView>();
  const scrollY = useScrollOffset(scrollRef);
  const minScrollY = useSharedValue(0);
  const band = useSharedValue({ top: 0, bottom: 0 });
  const contentH = useSharedValue(0);
  useAnimatedReaction(
    () => scrollY.get(),
    (y) => {
      if (y < minScrollY.get()) minScrollY.set(y);
    },
  );
  const drag = useSortDrag({ scrollRef, scrollY, minScrollY, band, contentH }, order, count, GAP);
  return { drag, scrollRef };
}

/** The drag state for one project's open items, inside the list the projects are in. */
export function useItemDrag(projects: ProjectDrag, order: unknown, count: number) {
  return useSortDrag(projects.list, order, count, 0);
}

function useSortDrag(list: ListScroll, order: unknown, count: number, gap: number): ProjectDrag {
  const { scrollRef, scrollY, minScrollY, band, contentH } = list;
  const from = useSharedValue(-1);
  const to = useSharedValue(-1);
  const dy = useSharedValue(0);
  const layouts = useSharedValue<Record<number, Layout>>({});
  const startScroll = useSharedValue(0);
  const moved = useSharedValue(0);
  const speed = useSharedValue(0);
  const entries = useSharedValue(count);
  useLayoutEffect(() => {
    entries.set(count);
  }, [count, entries]);

  // When a drag starts, measure the part of the list on screen: below the header on iOS, where the list's top is a
  // negative offset under it.
  useAnimatedReaction(
    () => from.get() >= 0,
    (dragging, was) => {
      if (!dragging || was) return;
      const m = measure(scrollRef);
      if (m) band.set({ top: m.pageY + Math.max(0, -minScrollY.get()), bottom: m.pageY + m.height });
    },
  );

  // While a drag holds near an edge, scroll a little every frame and carry the dragged one along with the list.
  useFrameCallback((frame) => {
    const v = speed.get();
    if (from.get() < 0 || v === 0) return;
    const step = v * ((frame.timeSincePreviousFrame ?? 16) / 16.67);
    const max = Math.max(minScrollY.get(), contentH.get() - (band.get().bottom - band.get().top) - minScrollY.get());
    const y = Math.min(max, Math.max(minScrollY.get(), scrollY.get() + step));
    if (y === scrollY.get()) return;
    scrollTo(scrollRef, 0, y, false);
    scrollY.set(y);
    const d = moved.get() + y - startScroll.get();
    dy.set(d);
    to.set(targetIndex(layouts.get(), from.get(), d, entries.get()));
  });
  // The new order is on screen: every one is in its new place, so the drag's offsets go at once, not animated back.
  useLayoutEffect(() => {
    from.set(-1);
    to.set(-1);
    dy.set(0);
    speed.set(0);
  }, [order, from, to, dy, speed]);
  return {
    from,
    to,
    dy,
    layouts,
    scrollY,
    minScrollY,
    startScroll,
    moved,
    speed,
    band,
    contentH,
    count: entries,
    gap,
    list,
  };
}

/** Edge scrolling speed for a pointer at absolute `y` in a list showing `top`..`bottom`: negative scrolls up. */
function edgeSpeed(y: number, top: number, bottom: number): number {
  'worklet';
  if (bottom <= top) return 0;
  if (y < top + EDGE) return -MAX_SPEED * Math.min(1, (top + EDGE - y) / EDGE);
  if (y > bottom - EDGE) return MAX_SPEED * Math.min(1, (y - (bottom - EDGE)) / EDGE);
  return 0;
}

/** How far the groups are apart (the page's gap), so a group moving past another moves by its height plus this. */
const GAP = 16;

/** Where the dragged group lands. Moving up, it goes above every group whose middle its top edge has passed; moving
 * down, below every group whose middle its bottom edge has passed. Its own height doesn't count: comparing middles (as
 * this did until 2026-11-30) meant a tall project had to travel half its own height past a short one before they swapped,
 * so a project with many items could hardly move up a place (test/checklist-drag.mjs tallOneUp, oneDownOneUp). */
function targetIndex(layouts: Record<number, Layout>, from: number, dy: number, count: number): number {
  'worklet';
  const self = layouts[from];
  if (!self) return from;
  const top = self.y + dy;
  const bottom = top + self.h;
  let to = 0;
  for (let i = 0; i < count; i++) {
    const l = layouts[i];
    if (i === from || !l) continue;
    const middle = l.y + l.h / 2;
    // Above it before the drag: stays above unless the top edge passed its middle. Below it: comes above once the bottom
    // edge passed its middle.
    if (i < from ? middle <= top : middle < bottom) to++;
  }
  return to;
}

/** The drag of one project (or item) at `index`: its gesture, the ref it measures itself by, and its moving style.
 * `onMove(from, to)` is called on drop when the place changed. */
function useSortable(
  drag: ProjectDrag,
  index: number,
  count: number,
  onMove: (from: number, to: number) => void,
  onDragging?: (dragging: boolean) => void,
) {
  const { from, to, dy, layouts, scrollY, startScroll, moved, speed, band, gap } = drag;

  // Its place, the count and the callbacks as they are now, read when the gesture runs rather than captured by the
  // gesture's callbacks, which can outlive the render that made them. (Suspected but not proven to matter; it costs
  // nothing, so keep it.)
  const at = useSharedValue(index);
  const total = useSharedValue(count);
  useLayoutEffect(() => {
    at.set(index);
    total.set(count);
  }, [index, count, at, total]);
  const latest = useRef({ onMove, onDragging });
  useLayoutEffect(() => {
    latest.current = { onMove, onDragging };
  });

  // Every one measures where it is on screen when a drag starts. Not onLayout: on the web it fires only when a view
  // changes size, not when a reorder moves it, so after the first move each place kept its old group's position and the
  // next drag landed wrong (or nowhere). Measuring on the UI thread also can't lose a write to another group's.
  const ref = useAnimatedRef<Animated.View>();
  useAnimatedReaction(
    () => from.get() >= 0,
    (dragging, was) => {
      if (!dragging || was) return;
      const m = measure(ref);
      if (m) layouts.set({ ...layouts.get(), [at.get()]: { y: m.pageY, h: m.height } });
    },
  );

  // Where the pointer went down. The drag follows the pointer from there: on the web the pan's own translation starts
  // where it activated, a few points on, so the dragged one trailed the pointer and landed a place short.
  const pressY = useSharedValue(0);

  const finish = useCallback((a: number, b: number) => {
    latest.current.onDragging?.(false);
    if (a !== b) latest.current.onMove(a, b);
  }, []);
  const dragging = useCallback((on: boolean) => latest.current.onDragging?.(on), []);

  const pan = Gesture.Pan()
    .enabled(count > 1)
    .activateAfterLongPress(Platform.OS === 'web' ? 0 : 250)
    .onBegin((e) => {
      pressY.set(e.absoluteY);
    })
    // eslint-disable-next-line react-hooks/refs -- runs during a drag, not in render; reads `latest` through `dragging`
    .onStart(() => {
      layouts.set({}); // measured afresh by every one as the drag starts
      from.set(at.get());
      to.set(at.get());
      dy.set(0);
      moved.set(0);
      speed.set(0);
      startScroll.set(scrollY.get());
      runOnJS(dragging)(true);
    })
    .onUpdate((e) => {
      const t = e.absoluteY - pressY.get();
      moved.set(t);
      const d = t + scrollY.get() - startScroll.get();
      dy.set(d);
      to.set(targetIndex(layouts.get(), at.get(), d, total.get()));
      speed.set(edgeSpeed(e.absoluteY, band.get().top, band.get().bottom));
    })
    // eslint-disable-next-line react-hooks/refs -- runs on drop, not in render; reads `latest` through `finish`
    .onEnd(() => {
      speed.set(0);
      const a = from.get();
      const b = to.get();
      if (a === b) {
        // Back to where it was: slide home, then nothing changes.
        dy.set(
          withTiming(0, { duration: 150 }, () => {
            from.set(-1);
            to.set(-1);
          }),
        );
      } else {
        // Land exactly in the new place; the reorder then puts it there for real (useSortDrag resets).
        const l = layouts.get();
        let landing = 0;
        if (b > a) for (let i = a + 1; i <= b; i++) landing += (l[i]?.h ?? 0) + gap;
        else for (let i = b; i < a; i++) landing -= (l[i]?.h ?? 0) + gap;
        dy.set(withTiming(landing, { duration: 120 }));
      }
      runOnJS(finish)(a, b);
    })
    // eslint-disable-next-line react-hooks/refs -- runs after a drag, not in render
    .onFinalize((_, success) => {
      speed.set(0);
      if (!success) runOnJS(dragging)(false);
    });

  // How far this one stands aside for the dragged one: animated while dragging, straight back to 0 when the drag ends
  // (by then the new order is on screen, or nothing moved).
  const shift = useSharedValue(0);
  useAnimatedReaction(
    () => {
      const f = from.get();
      const t = to.get();
      const index = at.get();
      if (f < 0 || f === index) return 0;
      const h = (layouts.get()[f]?.h ?? 0) + gap;
      if (f < t && index > f && index <= t) return -h;
      if (f > t && index >= t && index < f) return h;
      return 0;
    },
    (next, previous) => {
      if (next === previous) return;
      shift.set(from.get() < 0 ? next : withTiming(next, { duration: 150 }));
    },
  );

  const style = useAnimatedStyle(() => {
    const dragged = from.get() === at.get();
    return {
      transform: [{ translateY: dragged ? dy.get() : shift.get() }, { scale: dragged ? 1.02 : 1 }],
      zIndex: dragged ? 10 : 0,
    };
  });

  return { ref, pan, style, dragged: from, to, at };
}

/** Screen reader actions for moving the one at `index` of `count` up or down a place. */
function moveActions(index: number, count: number, onMove: (from: number, to: number) => void) {
  return {
    accessibilityActions: [
      ...(index > 0 ? [{ name: 'decrement', label: 'Move up' }] : []),
      ...(index < count - 1 ? [{ name: 'increment', label: 'Move down' }] : []),
    ],
    onAccessibilityAction: (e: { nativeEvent: { actionName: string } }) => {
      if (e.nativeEvent.actionName === 'decrement' && index > 0) onMove(index, index - 1);
      if (e.nativeEvent.actionName === 'increment' && index < count - 1) onMove(index, index + 1);
    },
  };
}

/** One project's group. `header` is dragged by: on a phone after a short hold (so the list still scrolls), on a
 * computer at once. `onMove(from, to)` is called on drop when the place changed. */
export function DraggableProject({
  drag,
  index,
  count,
  name,
  onMove,
  onDragging,
  header,
  children,
}: {
  drag: ProjectDrag;
  index: number;
  count: number;
  name: string;
  onMove: (from: number, to: number) => void;
  /** True while a drag is on, so the page can stop scrolling under it. */
  onDragging?: (dragging: boolean) => void;
  header: ReactNode;
  children: ReactNode;
}) {
  const c = useColors();
  const draggable = count > 1;
  const { ref, pan, style } = useSortable(drag, index, count, onMove, onDragging);

  return (
    <Animated.View ref={ref} style={[styles.project, style]}>
      <GestureDetector gesture={pan}>
        <View
          style={[styles.header, draggable ? styles.grab : styles.still]}
          accessible={draggable}
          accessibilityLabel={draggable ? `${name}, project ${index + 1} of ${count}` : undefined}
          accessibilityHint={draggable ? 'Hold and drag to change its priority' : undefined}
          {...(draggable ? moveActions(index, count, onMove) : {})}>
          {draggable && <Text style={[styles.handle, { color: c.secondary }]}>⠿</Text>}
          <View style={styles.headerBody}>{header}</View>
        </View>
      </GestureDetector>
      {children}
    </Animated.View>
  );
}

/** One open item in a project. On a phone the whole row is held to pick it up (a short hold, so the list still scrolls
 * and a tap still opens it), and the ⠿ handle only shows it can be; on a computer the handle is dragged at once (a
 * click on the row opens it). While it's dragged, the row is outlined and says which place it would land in.
 * `children(handle)` places the handle. No handle and no drag when it's the only open item. */
export function DraggableItem({
  drag,
  index,
  count,
  name,
  onMove,
  onDragging,
  children,
}: {
  drag: ProjectDrag;
  index: number;
  count: number;
  name: string;
  onMove: (from: number, to: number) => void;
  onDragging?: (dragging: boolean) => void;
  children: (handle: ReactNode) => ReactNode;
}) {
  const c = useColors();
  const { ref, pan, style, dragged, to, at } = useSortable(drag, index, count, onMove, onDragging);
  const wholeRow = Platform.OS !== 'web';

  // The place it would land in while it's dragged (0-based), -1 otherwise: shown on the row as "#N".
  const [target, setTarget] = useState(-1);
  useAnimatedReaction(
    () => (dragged.get() === at.get() ? to.get() : -1),
    (t, previous) => {
      if (t !== previous) runOnJS(setTarget)(t);
    },
  );
  const lifted = useAnimatedStyle(() => ({ opacity: dragged.get() === at.get() ? 1 : 0 }));

  const grip = (
    <View
      style={[styles.itemHandle, styles.grab]}
      hitSlop={wholeRow ? undefined : { left: 8, right: 4, top: 8, bottom: 8 }}
      accessible
      accessibilityLabel={`${name}, priority ${index + 1} of ${count}`}
      accessibilityHint={wholeRow ? 'Hold the item and drag to change its priority' : 'Drag to change its priority'}
      {...moveActions(index, count, onMove)}>
      <Text style={[styles.handle, { color: c.secondary }]}>⠿</Text>
    </View>
  );
  const handle = count < 2 ? null : wholeRow ? grip : <GestureDetector gesture={pan}>{grip}</GestureDetector>;
  const row = (
    // Opaque, so the rows it passes over don't show through it.
    <Animated.View ref={ref} style={[{ backgroundColor: c.card }, style]}>
      {children(handle)}
      <Animated.View pointerEvents="none" style={[styles.outline, { borderColor: c.tint }, lifted]}>
        {target >= 0 && (
          <View style={[styles.placePill, { backgroundColor: c.tint }]}>
            <Text style={[styles.placeText, { color: c.tintText }]}>→ #{target + 1}</Text>
          </View>
        )}
      </Animated.View>
    </Animated.View>
  );
  return wholeRow && count > 1 ? <GestureDetector gesture={pan}>{row}</GestureDetector> : row;
}

const styles = StyleSheet.create({
  project: { gap: 6 },
  header: { flexDirection: 'row', alignItems: 'center', marginRight: 16, paddingVertical: 2 },
  still: { marginLeft: 16 },
  // A computer shows it can be grabbed, and a drag doesn't select the header's text. The handle sits in the margin, so
  // the title lines up with the items either way.
  grab: Platform.OS === 'web' ? ({ cursor: 'grab', userSelect: 'none' } as object) : {},
  handle: { fontSize: 14, width: 16, textAlign: 'center' },
  headerBody: { flex: 1, flexDirection: 'row', justifyContent: 'space-between', alignItems: 'center' },
  // Sits in the row's left padding, level with the checkbox. Only a computer drags by it; a phone holds the whole row.
  itemHandle: { width: 16, alignSelf: 'stretch', alignItems: 'center', paddingTop: 15 },
  // The dragged item's outline, and the place it would land in.
  outline: {
    ...StyleSheet.absoluteFill,
    borderWidth: 2,
    borderRadius: 12,
    alignItems: 'flex-end',
    justifyContent: 'center',
    paddingRight: 36,
  },
  placePill: { borderRadius: 8, paddingHorizontal: 8, paddingVertical: 2 },
  placeText: { fontSize: 14, fontWeight: '700' },
});
