import * as Notifications from 'expo-notifications';
import { Link, Stack, useFocusEffect, useRouter } from 'expo-router';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AppState, Platform, Pressable, RefreshControl, SectionList, StyleSheet, Text, View } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';

import { AlertDetail } from '@/components/alert-detail';
import { AlertRow } from '@/components/alert-row';
import { AlertFilters } from '@/components/alert-filters';
import { ChecklistView } from '@/components/checklist-view';
import { ComputersBar } from '@/components/computers-bar';
import { SwipeAction } from '@/components/swipe-action';
import { Button, Notice } from '@/components/ui';
import { ViewSwitch, type HomeView } from '@/components/view-switch';
import { billingUrl, freeLeft, freePeriod, loadBilling, lowFreeAlerts, seatHint, type Billing } from '@/lib/billing';
import {
  alertSections,
  alertTitle,
  archiveAllUpTo,
  clearStaleNotifications,
  filterName,
  loadAlerts,
  matchesFilter,
  setArchived,
  showAlertMenu,
  type AlertEvent,
  type Machine,
  rememberMachines,
} from '@/lib/alerts';
import { confirm } from '@/lib/confirm';
import { inDesktopApp, openLink, setOpenCount } from '@/lib/desktop';
import { deviceWord, isComputer } from '@/lib/device';
import { headerInset, useWide } from '@/lib/layout';
import { isLiveUp, LIVE_FALLBACK_MS, subscribeLive } from '@/lib/live';
import { setupSeen } from '@/lib/onboarding';
import { takePendingApproval } from '@/lib/pending-approval';
import { useSession } from '@/lib/session';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';
import { errorText } from '@/lib/errors';

const SECTION_TITLES: Record<string, string> = { attention: 'Needs attention', finished: 'Finished' };

export default function Alerts() {
  const c = useColors();
  const insets = useSafeAreaInsets();
  const router = useRouter();
  const { session, push, retryPush } = useSession();
  const [events, setEvents] = useState<AlertEvent[]>([]);
  const [machines, setMachines] = useState<Record<string, Machine>>({});
  const [loaded, setLoaded] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const [paused, setPaused] = useState(false);
  const [freeLeftCount, setFreeLeftCount] = useState<number | null>(null);
  const [billing, setBilling] = useState<Billing | null>(null);
  const wide = useWide();
  // The checklist is the home screen; the alert list is one tap away (docs/PLAN.md §3b). Not saved, so the app always
  // opens on the checklist; a tapped notification opens its alert on top either way.
  const [view, setView] = useState<HomeView>('checklist');
  // Side by side (a wide window), the alert shown beside the list; the top of the list when none is picked yet.
  const [picked, setPicked] = useState<string | null>(null);
  const [loads, setLoads] = useState(0);
  // Not saved: a filter left on from last time would hide another computer's question.
  const [machineId, setMachineId] = useState<string | null>(null);
  // A computer removed while it was picked falls back to all of them.
  const activeMachine = machineId && machines[machineId] ? machines[machineId] : null;
  // Not saved either, for the same reason.
  const [project, setProject] = useState<string | null>(null);
  const activeMachineId = activeMachine?.id ?? null;
  const filter = useMemo(() => ({ machineId: activeMachineId, project }), [activeMachineId, project]);
  const shownEvents = useMemo(() => events.filter((e) => matchesFilter(e, filter)), [events, filter]);
  const filteredTo = filterName(activeMachine, project);

  const load = useCallback(async () => {
    const [ev, ma, plan] = await Promise.all([
      loadAlerts({ machineId, project }),
      supabase.from('machines').select('id, name, platform, last_seen_at, revoked_at, remote_folders'),
      loadBilling(),
    ]);
    // Without a seat, alerts stop after the free ones; say so here, since new ones still show in the list.
    setPaused(Boolean(plan.data && !plan.data.has_seat && freeLeft(plan.data) === 0));
    setBilling(plan.data);
    setFreeLeftCount(plan.data && !plan.data.has_seat ? freeLeft(plan.data) : null);
    if (ev.error || ma.error) {
      setError(errorText("Couldn't load alerts", (ev.error ?? ma.error)!.message));
    } else {
      setError(null);
      setEvents(ev.data!);
      clearStaleNotifications();
      setMachines(Object.fromEntries(rememberMachines(ma.data as Machine[]).map((m) => [m.id, m])));
    }
    setNow(Date.now());
    setLoaded(true);
    setLoads((n) => n + 1);
  }, [machineId, project]);

  // Load when the screen gains focus (first open, back from settings/approve).
  useFocusEffect(
    useCallback(() => {
      load();
    }, [load]),
  );

  // A scanned QR landed here (also after signing in): on to Approve. This person is connecting a computer already, so
  // the setup guide below stays out of the way.
  const offeredSetup = useRef(false);
  useFocusEffect(
    useCallback(() => {
      const code = takePendingApproval();
      if (!code) return;
      offeredSetup.current = true;
      router.push({ pathname: '/approve', params: { code } });
    }, [router]),
  );

  // Back from the background (say, after opening an alert email): focus doesn't change, so reload here.
  useEffect(() => {
    const sub = AppState.addEventListener('change', (state) => {
      if (state === 'active') load();
    });
    return () => sub.remove();
  }, [load]);

  // A new alert arrived while the app is open, or the user tapped one.
  useEffect(() => {
    if (Platform.OS === 'web') return;
    const received = Notifications.addNotificationReceivedListener(() => load());
    const tapped = Notifications.addNotificationResponseReceivedListener(() => load());
    return () => {
      received.remove();
      tapped.remove();
    };
  }, [load]);

  // A computer gets no push to say a new alert arrived, so it loads when the server says alerts or the checklist changed
  // (src/lib/live.ts; the checklist follows through refreshKey), always in the desktop app, whose menu bar count must
  // stay right with the window hidden. Without the socket it looks every 15 seconds, as before; with it, every few
  // minutes as a backstop. A browser only while the tab is showing.
  const lastLoad = useRef(0);
  useEffect(() => {
    if (!isComputer) return;
    lastLoad.current = Date.now();
    const run = () => {
      lastLoad.current = Date.now();
      load();
    };
    const unsubscribe = subscribeLive(['alerts', 'checklist'], run);
    const t = setInterval(() => {
      if (!inDesktopApp && document.visibilityState !== 'visible') return;
      if (isLiveUp() && Date.now() - lastLoad.current < LIVE_FALLBACK_MS) return;
      run();
    }, 15_000);
    return () => {
      unsubscribe();
      clearInterval(t);
    };
  }, [load]);

  // The desktop app's menu bar count follows the list.
  useEffect(() => {
    if (loaded) setOpenCount(events.length);
  }, [events, loaded]);

  // Keep "5m ago" labels fresh.
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(t);
  }, []);

  const onRefresh = useCallback(async () => {
    setRefreshing(true);
    await load();
    setRefreshing(false);
  }, [load]);

  const connected = useMemo(() => Object.values(machines).filter((m) => !m.revoked_at), [machines]);
  const hasMachines = connected.length > 0;
  // A computer that turned remote prompts on (docs/PLAN.md §3a): sessions can be started from here.
  const canStartSessions = Object.values(machines).some((m) => !m.revoked_at && m.remote_folders != null);

  // A new account with no computer yet gets the setup guide once, after the first load shows there's none.
  const userId = session?.user.id;
  useEffect(() => {
    if (!loaded || offeredSetup.current || !userId) return;
    offeredSetup.current = true;
    if (!hasMachines && !error && !setupSeen(userId)) router.push('/setup');
  }, [loaded, hasMachines, error, userId, router]);

  // What needs the user first. Empty sections are left out so the empty state still shows.
  const sections = useMemo(() => alertSections(shownEvents), [shownEvents]);

  // Optimistic: the row leaves at once; a failed write brings it back on reload.
  const archive = useCallback(
    async (ids: string[]) => {
      setEvents((list) => list.filter((e) => !ids.includes(e.id)));
      const failed = await setArchived(ids, true);
      if (failed) {
        setError(errorText("Couldn't archive", failed));
        load();
      }
    },
    [load],
  );

  const shown = wide ? (shownEvents.find((e) => e.id === picked) ?? sections[0]?.data[0] ?? null) : null;
  const open = (id: string) =>
    wide ? setPicked(id) : router.push({ pathname: '/alert/[id]', params: { id } });

  const confirmClearAll = () =>
    confirm(filteredTo ? `Clear all alerts from ${filteredTo}?` : 'Clear all alerts?', 'They move to the archive, where you can restore them for 7 days.', 'Clear all', async () => {
      const newest = shownEvents[0]?.created_at;
      if (!newest) return;
      setEvents((list) => list.filter((e) => !matchesFilter(e, filter)));
      const failed = await archiveAllUpTo(newest, filter);
      if (failed) {
        setError(errorText("Couldn't archive", failed));
        load();
      }
    });

  // Start a session on a computer that allows it (docs/PLAN.md §3a); hidden until one does.
  const newSession = canStartSessions ? (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel="Start a session on a computer"
      onPress={() => router.push('/new-session')}
      style={({ pressed }) => [
        styles.fab,
        { backgroundColor: c.tint, shadowColor: c.tint, bottom: 16 + insets.bottom },
        pressed && { opacity: 0.8 },
      ]}>
      <Text style={[styles.fabText, { color: c.tintText }]}>+ New session</Text>
    </Pressable>
  ) : null;

  // The computers sit right under the switch so "+ Add computer" is on the home screen, not only in Settings.
  const switcher = (
    <>
      <ViewSwitch value={view} onChange={setView} openAlerts={events.length} />
      {hasMachines && <ComputersBar machines={connected} />}
    </>
  );
  // Shown above either view: push trouble and the free alerts running out matter whichever one is up.
  const notices = (
    <>
      {push.status === 'error' && (
        <View style={styles.pushError}>
          <Notice tone="error">{push.message}</Notice>
          <Button title="Try again" variant="plain" onPress={retryPush} />
        </View>
      )}
      {error && <Notice tone="error">{error}</Notice>}
      {paused ? (
        <View style={styles.pushError}>
          <Notice tone="error">
            You’ve used {billing ? freePeriod(billing) : 'today'}’s free alerts, so new ones show here but aren’t sent to this {deviceWord}.{' '}
            {billing && seatHint(billing, true)}
          </Notice>
          {isComputer && <Button title="Get a seat" onPress={() => openLink(billingUrl)} />}
        </View>
      ) : (
        freeLeftCount != null &&
        freeLeftCount <= lowFreeAlerts && (
          <View style={styles.pushError}>
            <Notice>
              {freeLeftCount} free {freeLeftCount === 1 ? 'alert' : 'alerts'} left {billing ? freePeriod(billing) : 'today'}.{' '}
              {billing && seatHint(billing, false)}
            </Notice>
            {isComputer && <Button title="Get a seat" variant="plain" onPress={() => openLink(billingUrl)} />}
          </View>
        )
      )}
    </>
  );

  // Before any computer is connected, both views say how to connect one.
  const setupPrompt = (
    <View style={styles.empty}>
      <Text style={[styles.emptyTitle, { color: c.text }]}>No computers yet</Text>
      <Text style={[styles.emptyBody, { color: c.secondary }]}>
        Connect a computer to start getting alerts. Each session it runs gets an item on this checklist.
      </Text>
      <Button title="Set up a computer" onPress={() => router.push('/setup')} />
    </View>
  );

  const list = (
    <SectionList
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      contentContainerStyle={[styles.list, canStartSessions && { paddingBottom: 88 + insets.bottom }]}
      sections={sections}
      stickySectionHeadersEnabled={false}
      keyExtractor={(e) => e.id}
      renderSectionHeader={({ section }) => {
        const first = section.key === sections[0].key;
        // With only finished alerts above nothing to set them apart from, a heading adds nothing.
        if (section.key === 'finished' && first) return null;
        return (
          <View style={[styles.sectionHeader, !first && styles.sectionGap]}>
            <Text style={[styles.sectionTitle, { color: c.secondary }]}>{SECTION_TITLES[section.key]}</Text>
          </View>
        );
      }}
      renderItem={({ item }) => (
        <SwipeAction label="Archive" tone="archive" onAction={() => archive([item.id])}>
          <AlertRow
            event={item}
            machine={machines[item.machine_id]}
            now={now}
            selected={shown?.id === item.id}
            hoverAction={isComputer ? { label: 'Archive', onPress: () => archive([item.id]) } : undefined}
            onPress={() => open(item.id)}
            onLongPress={() => showAlertMenu(alertTitle(item), false, () => open(item.id), () => archive([item.id]))}
          />
        </SwipeAction>
      )}
      ItemSeparatorComponent={() => <View style={styles.separator} />}
      refreshControl={<RefreshControl refreshing={refreshing} onRefresh={onRefresh} />}
      ListHeaderComponent={
        <View style={styles.header}>
          {switcher}
          {notices}
          <AlertFilters
            machines={machines}
            events={events}
            machineId={activeMachineId}
            project={project}
            onMachine={setMachineId}
            onProject={setProject}
          />
          {shownEvents.length > 1 && (
            <Pressable onPress={confirmClearAll} hitSlop={8} style={styles.clearAll} accessibilityRole="button">
              <Text style={[styles.clearAllText, { color: c.secondary }]}>Clear all</Text>
            </Pressable>
          )}
        </View>
      }
      ListEmptyComponent={
        filteredTo ? (
          <Text style={[styles.emptyBody, styles.empty, { color: c.secondary }]}>No alerts from {filteredTo}.</Text>
        ) : loaded ? (
          <View style={styles.empty}>
            <Text style={[styles.emptyTitle, { color: c.text }]}>No alerts yet</Text>
            <Text style={[styles.emptyBody, { color: c.secondary }]}>
              {hasMachines
                ? 'When a coding agent session (Claude Code, Codex, Gemini CLI, opencode or Cursor) on one of your computers finishes, needs you, or fails, it shows up here.'
                : 'Connect a computer to start getting alerts. It takes about a minute.'}
            </Text>
            {!hasMachines && <Button title="Set up a computer" onPress={() => router.push('/setup')} />}
          </View>
        ) : undefined
      }
    />
  );

  return (
    <>
      <Stack.Screen
        options={{
          title: view === 'checklist' ? 'Checklist' : 'Alerts',
          // Android puts the title right after headerLeft otherwise, running "Archive" into "Alerts".
          headerTitleAlign: 'center',
          headerLeft: () => (
            <Link href="/archive" asChild>
              <Pressable hitSlop={8} accessibilityRole="button" accessibilityLabel="Archive">
                <Text style={[styles.headerButton, headerInset, { color: c.text }]}>Archive</Text>
              </Pressable>
            </Link>
          ),
          headerRight: () => (
            <Link href="/settings" asChild>
              <Pressable hitSlop={8} accessibilityRole="button" accessibilityLabel="Settings">
                <Text style={[styles.headerButton, headerInset, { color: c.text }]}>Settings</Text>
              </Pressable>
            </Link>
          ),
        }}
      />
      {view === 'checklist' ? (
        <View style={styles.single}>
          <ChecklistView
            header={<View style={styles.header}>{switcher}{notices}</View>}
            refreshKey={loads}
            empty={loaded && !hasMachines ? setupPrompt : undefined}
            bottomInset={canStartSessions ? 72 + insets.bottom : 0}
          />
          {newSession}
        </View>
      ) : wide ? (
        <View style={[styles.split, { backgroundColor: c.background }]}>
          <View style={[styles.listPane, { borderRightColor: c.border }]}>
            {list}
            {newSession}
          </View>
          <View style={styles.detailPane}>
            {shown ? (
              <AlertDetail
                // A fresh pane per alert, so one alert's note can't be saved onto the next.
                key={shown.id}
                id={shown.id}
                refreshKey={loads}
                onArchived={() => {
                  setEvents((list) => list.filter((e) => e.id !== shown.id));
                  setPicked(null);
                }}
              />
            ) : (
              <Text style={[styles.nothing, { color: c.secondary }]}>{loaded ? 'No alert selected' : ''}</Text>
            )}
          </View>
        </View>
      ) : (
        <View style={styles.single}>
          {list}
          {newSession}
        </View>
      )}
    </>
  );
}

const styles = StyleSheet.create({
  split: { flex: 1, flexDirection: 'row' },
  single: { flex: 1 },
  listPane: { width: 400, borderRightWidth: StyleSheet.hairlineWidth },
  detailPane: { flex: 1 },
  nothing: { fontSize: 16, textAlign: 'center', marginTop: 80 },
  list: { padding: 16, gap: 0, flexGrow: 1 },
  header: { gap: 10, marginBottom: 6 },
  pushError: { gap: 4, marginBottom: 6 },
  separator: { height: 10 },
  sectionHeader: { flexDirection: 'row', justifyContent: 'space-between', alignItems: 'baseline', marginBottom: 8 },
  sectionGap: { marginTop: 24 },
  sectionTitle: { fontSize: 13, fontWeight: '600', textTransform: 'uppercase', letterSpacing: 0.5 },
  headerButton: { fontSize: 17 },
  // Floats over the bottom of the list; the list leaves room for it.
  fab: {
    position: 'absolute',
    right: 16,
    borderRadius: 24,
    paddingHorizontal: 20,
    paddingVertical: 13,
    // A soft shadow in the button's own color, so it lifts off the list in light and dark alike.
    shadowOpacity: 0.35,
    shadowRadius: 8,
    shadowOffset: { width: 0, height: 3 },
    elevation: 4,
  },
  fabText: { fontSize: 17, fontWeight: '600' },
  clearAll: { alignSelf: 'flex-end' },
  clearAllText: { fontSize: 15 },
  empty: { alignItems: 'stretch', gap: 12, paddingTop: 48, paddingHorizontal: 8 },
  emptyTitle: { fontSize: 20, fontWeight: '600', textAlign: 'center' },
  emptyBody: { fontSize: 15, lineHeight: 21, textAlign: 'center', marginBottom: 8 },
});
