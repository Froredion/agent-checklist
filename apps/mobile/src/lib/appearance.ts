// Light, dark, or follow the phone. Saved on this device only; applied app-wide by React Native, so useColors()
// (and the navigation theme) switch without each screen knowing about it.
import './local-storage';
import { useSyncExternalStore } from 'react';
import { Appearance, useColorScheme } from 'react-native';

export type AppearancePref = 'system' | 'light' | 'dark';

const KEY = 'agentping.appearance';

export function getAppearance(): AppearancePref {
  const saved = localStorage.getItem(KEY);
  return saved === 'light' || saved === 'dark' ? saved : 'system';
}

export function setAppearance(pref: AppearancePref): void {
  if (pref === 'system') localStorage.removeItem(KEY);
  else localStorage.setItem(KEY, pref);
  applyAppearance(pref);
}

const listeners = new Set<() => void>();

/** Call once at startup, before the first render, so the app never flashes the wrong theme. */
export function applyAppearance(pref: AppearancePref = getAppearance()): void {
  // React Native on the web has no setColorScheme; useAppScheme applies the choice there.
  Appearance.setColorScheme?.(pref === 'system' ? 'unspecified' : pref);
  listeners.forEach((l) => l());
}

/** The scheme to draw in: the saved choice, else the system's. */
export function useAppScheme(): 'light' | 'dark' {
  const system = useColorScheme();
  const pref = useSyncExternalStore((l) => {
    listeners.add(l);
    return () => listeners.delete(l);
  }, getAppearance);
  return (pref === 'system' ? system : pref) === 'dark' ? 'dark' : 'light';
}
