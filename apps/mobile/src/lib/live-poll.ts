import { useFocusEffect } from 'expo-router';
import { useCallback, useRef } from 'react';
import { AppState, Platform } from 'react-native';

import { isLiveUp, LIVE_FALLBACK_MS, LiveKind, subscribeLive } from './live';

/** Keeps a screen current while it's focused, for things that change with no alert to announce them, like a checklist
 * item starting or stopping running. It loads when the server says one of `kinds` changed (src/lib/live.ts). With
 * `enabled`, it also looks every `ms` while the app is in front (the tab showing, on the web): only every few minutes
 * while the live socket is up, as a backstop, and every `ms` when it isn't. */
export function useLivePoll(
  load: () => void,
  ms = 15_000,
  enabled = true,
  kinds: LiveKind[] = ['checklist', 'alerts'],
) {
  const lastLoad = useRef(0);
  const kindsKey = kinds.join(',');
  useFocusEffect(
    useCallback(() => {
      lastLoad.current = Date.now();
      const run = () => {
        lastLoad.current = Date.now();
        load();
      };
      const unsubscribe = enabled ? subscribeLive(kindsKey.split(',') as LiveKind[], run) : () => {};
      const t = enabled
        ? setInterval(() => {
            const showing =
              Platform.OS === 'web' ? document.visibilityState === 'visible' : AppState.currentState === 'active';
            if (!showing) return;
            if (isLiveUp() && Date.now() - lastLoad.current < LIVE_FALLBACK_MS) return;
            run();
          }, ms)
        : undefined;
      return () => {
        unsubscribe();
        if (t) clearInterval(t);
      };
    }, [load, ms, enabled, kindsKey]),
  );
}
