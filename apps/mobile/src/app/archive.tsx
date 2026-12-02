import { useFocusEffect, useRouter } from 'expo-router';
import { useCallback, useState } from 'react';
import { FlatList, RefreshControl, StyleSheet, Text, View } from 'react-native';

import { AlertRow } from '@/components/alert-row';
import { AlertFilters } from '@/components/alert-filters';
import { SwipeAction } from '@/components/swipe-action';
import { Notice } from '@/components/ui';
import {
  ARCHIVE_DAYS,
  alertTitle,
  filterName,
  loadArchive,
  matchesFilter,
  setArchived,
  showAlertMenu,
  type AlertEvent,
  type Machine,
  rememberMachines,
} from '@/lib/alerts';
import { isComputer } from '@/lib/device';
import { pageWidth } from '@/lib/layout';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';
import { errorText } from '@/lib/errors';

/** Alerts that left the list: handled at the computer, or archived by the user; the latest to leave first. Swipe an
 * archived one to restore it; the server deletes those after ARCHIVE_DAYS. A handled one has nowhere to go back to. */
export default function Archive() {
  const c = useColors();
  const router = useRouter();
  const [events, setEvents] = useState<AlertEvent[]>([]);
  const [machines, setMachines] = useState<Record<string, Machine>>({});
  const [loaded, setLoaded] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const [machineId, setMachineId] = useState<string | null>(null);
  const activeMachine = machineId && machines[machineId] ? machines[machineId] : null;
  const [project, setProject] = useState<string | null>(null);
  const activeMachineId = activeMachine?.id ?? null;
  const shownEvents = events.filter((e) => matchesFilter(e, { machineId: activeMachineId, project }));
  const filteredTo = filterName(activeMachine, project);

  const load = useCallback(async () => {
    const [ev, ma] = await Promise.all([
      loadArchive(),
      supabase.from('machines').select('id, name, platform, last_seen_at, revoked_at'),
    ]);
    if (ev.error || ma.error) {
      setError(errorText("Couldn't load the archive", (ev.error ?? ma.error)!.message));
    } else {
      setError(null);
      setEvents(ev.data!);
      setMachines(Object.fromEntries(rememberMachines(ma.data as Machine[]).map((m) => [m.id, m])));
    }
    setNow(Date.now());
    setLoaded(true);
  }, []);

  useFocusEffect(
    useCallback(() => {
      load();
    }, [load]),
  );

  const restore = useCallback(
    async (id: string) => {
      setEvents((list) => list.filter((e) => e.id !== id));
      const failed = await setArchived([id], false);
      if (failed) {
        setError(errorText("Couldn't restore", failed));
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

  return (
    <FlatList
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      contentContainerStyle={[styles.list, pageWidth]}
      data={shownEvents}
      keyExtractor={(e) => e.id}
      renderItem={({ item }) => {
        const open = () => router.push({ pathname: '/alert/[id]', params: { id: item.id } });
        // A handled alert would stay here whether archived or not, so only one still open can be restored.
        if (item.resolved_at) return <AlertRow event={item} machine={machines[item.machine_id]} now={now} onPress={open} />;
        return (
          <SwipeAction label="Restore" tone="restore" onAction={() => restore(item.id)}>
            <AlertRow
              event={item}
              machine={machines[item.machine_id]}
              now={now}
              hoverAction={isComputer ? { label: 'Restore', onPress: () => restore(item.id) } : undefined}
              onPress={open}
              onLongPress={() => showAlertMenu(alertTitle(item), true, open, () => restore(item.id))}
            />
          </SwipeAction>
        );
      }}
      ItemSeparatorComponent={() => <View style={styles.separator} />}
      refreshControl={<RefreshControl refreshing={refreshing} onRefresh={onRefresh} />}
      ListHeaderComponent={
        <View style={styles.header}>
          {error && <Notice tone="error">{error}</Notice>}
          <Text style={[styles.note, { color: c.secondary }]}>
            Alerts you handled at the computer, and ones you archived. Archived alerts are deleted {ARCHIVE_DAYS} days
            after you archive them. {isComputer
              ? 'Point at one to restore it.'
              : 'Swipe one left or hold it to restore it.'}
          </Text>
          <AlertFilters
            machines={machines}
            events={events}
            machineId={activeMachineId}
            project={project}
            onMachine={setMachineId}
            onProject={setProject}
          />
        </View>
      }
      ListEmptyComponent={
        loaded ? (
          <Text style={[styles.empty, { color: c.secondary }]}>
            {filteredTo ? `Nothing handled or archived from ${filteredTo}.` : 'Nothing handled or archived yet.'}
          </Text>
        ) : undefined
      }
    />
  );
}

const styles = StyleSheet.create({
  list: { padding: 16, flexGrow: 1 },
  header: { gap: 10, marginBottom: 12 },
  note: { fontSize: 14, lineHeight: 19 },
  separator: { height: 10 },
  empty: { fontSize: 16, textAlign: 'center', paddingTop: 40 },
});
