import { FilterChips } from '@/components/filter-chips';
import { alertProjects, type AlertEvent } from '@/lib/alerts';

/** Most project chips before the rest fold into "+N more". */
const MAX_SHOWN = 6;

/** The projects to choose between, the busiest first: none until there are two, except that the picked one always
 * stays, even when no alert here is from it, so the filter is never on without showing. */
export function projectChoices(events: AlertEvent[], selected: string | null): string[] {
  const projects = alertProjects(events);
  if (selected && !projects.includes(selected)) projects.push(selected);
  return projects.length < 2 && !selected ? [] : projects;
}

/** Narrow a list of alerts to one project (the folder the session ran in). The chips are the projects of `events`,
 * so pass the alerts the other filters left. */
export function ProjectFilter({
  events,
  selected,
  onSelect,
}: {
  events: AlertEvent[];
  selected: string | null;
  onSelect: (project: string | null) => void;
}) {
  const projects = projectChoices(events, selected);
  if (projects.length === 0) return null;

  return (
    <FilterChips
      choices={projects.map((p) => ({ key: p, label: p }))}
      allLabel="All projects"
      selected={selected}
      onSelect={onSelect}
      max={MAX_SHOWN}
    />
  );
}
