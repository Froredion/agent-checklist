import { FilterChips } from '@/components/filter-chips';
import type { AlertEvent, Machine } from '@/lib/alerts';

/** The computers to choose between: none until there are two. A removed computer stays while it still has alerts
 * to find. */
export function machineChoices(machines: Record<string, Machine>, events: AlertEvent[]): Machine[] {
  const choices = Object.values(machines)
    .filter((m) => !m.revoked_at || events.some((e) => e.machine_id === m.id))
    .sort((a, b) => a.name.localeCompare(b.name));
  return choices.length < 2 ? [] : choices;
}

/** Narrow a list of alerts to one computer. Shows nothing until there are at least two to choose between. */
export function MachineFilter({
  machines,
  events,
  selected,
  onSelect,
}: {
  machines: Record<string, Machine>;
  events: AlertEvent[];
  selected: string | null;
  onSelect: (machineId: string | null) => void;
}) {
  const choices = machineChoices(machines, events);
  if (choices.length === 0) return null;

  return (
    <FilterChips
      choices={choices.map((m) => ({ key: m.id, label: m.name }))}
      allLabel="All computers"
      selected={selected}
      onSelect={onSelect}
    />
  );
}
