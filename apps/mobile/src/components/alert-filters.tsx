import { StyleSheet, View } from 'react-native';

import { MachineFilter, machineChoices } from '@/components/machine-filter';
import { ProjectFilter, projectChoices } from '@/components/project-filter';
import { matchesFilter, type AlertEvent, type Machine } from '@/lib/alerts';
import { useColors } from '@/lib/theme';

/** The alert list's and the archive's filters: computers, then the chosen computer's projects, with a line between
 * the two rows when both show, so a wrapped row of projects doesn't run into the computers. */
export function AlertFilters({
  machines,
  events,
  machineId,
  project,
  onMachine,
  onProject,
}: {
  machines: Record<string, Machine>;
  events: AlertEvent[];
  machineId: string | null;
  project: string | null;
  onMachine: (machineId: string | null) => void;
  onProject: (project: string | null) => void;
}) {
  const c = useColors();
  const machineEvents = events.filter((e) => matchesFilter(e, { machineId }));
  const both = machineChoices(machines, events).length > 0 && projectChoices(machineEvents, project).length > 0;
  return (
    <>
      <MachineFilter machines={machines} events={events} selected={machineId} onSelect={onMachine} />
      {both && <View style={[styles.line, { backgroundColor: c.border }]} />}
      <ProjectFilter events={machineEvents} selected={project} onSelect={onProject} />
    </>
  );
}

const styles = StyleSheet.create({
  line: { height: StyleSheet.hairlineWidth, marginVertical: 2 },
});
