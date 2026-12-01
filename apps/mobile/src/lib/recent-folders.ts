import './local-storage';

// The computer and folders this device last started sessions in, so the next one starts there (docs/PLAN.md §3a).
// Kept on the device only: it's a convenience, and losing it just means picking again.
const MAX_RECENT = 5;
const machineKey = 'agentping.remote_machine';
const foldersKey = (machineId: string) => `agentping.remote_folders.${machineId}`;

export function lastMachine(): string | null {
  try {
    return localStorage.getItem(machineKey);
  } catch {
    return null;
  }
}

/** Most recent first; may name folders the computer no longer allows, so callers filter. */
export function recentFolders(machineId: string): string[] {
  try {
    const list = JSON.parse(localStorage.getItem(foldersKey(machineId)) ?? '[]');
    return Array.isArray(list) ? list.filter((f): f is string => typeof f === 'string') : [];
  } catch {
    return [];
  }
}

export function rememberFolder(machineId: string, folder: string): void {
  try {
    const list = [folder, ...recentFolders(machineId).filter((f) => f !== folder)].slice(0, MAX_RECENT);
    localStorage.setItem(foldersKey(machineId), JSON.stringify(list));
    localStorage.setItem(machineKey, machineId);
  } catch {
    // Not saved: the next session starts in the first folder instead.
  }
}

/**
 * Short names for a computer's folders: the folder's own name, and where that repeats, the project it's in, so
 * ~/code/kita/apps/api and ~/code/pingback/services/api show as "kita › api" and "pingback › api". The project is the
 * first folder after the part of the path the look-alikes share; if that still repeats, the rest of the path shows.
 */
export function folderLabels(paths: string[]): Map<string, string> {
  const split = (p: string) => p.split(/[\\/]/).filter(Boolean);
  const name = (p: string) => split(p).at(-1) ?? p;
  const labels = new Map<string, string>();
  const byName = new Map<string, string[]>();
  for (const p of paths) byName.set(name(p), [...(byName.get(name(p)) ?? []), p]);

  for (const [base, group] of byName) {
    if (group.length === 1) {
      labels.set(group[0], base);
      continue;
    }
    // Drop the folders every look-alike shares, then name each by what's left: its first folder, or all of it.
    const parts = group.map(split);
    let shared = 0;
    while (parts.every((x) => x.length > shared + 1 && x[shared] === parts[0][shared])) shared++;
    const rest = parts.map((x) => x.slice(shared, -1));
    const short = rest.map((r) => (r.length ? `${r[0]} › ${base}` : base));
    group.forEach((p, i) => {
      const unique = short.filter((s) => s === short[i]).length === 1;
      labels.set(p, unique ? short[i] : [...rest[i], base].join(' › '));
    });
  }
  return labels;
}
