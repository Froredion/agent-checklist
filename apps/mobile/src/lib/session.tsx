import type { Session } from '@supabase/supabase-js';
import { createContext, use, useCallback, useEffect, useRef, useState, type PropsWithChildren } from 'react';

import { PushSetupError, pushSupported, registerThisDevice, unregisterThisDevice } from './push';
import { registerSignIn } from './sign-ins';
import { supabase } from './supabase';
import { errorText } from './errors';

export type PushState =
  | { status: 'idle' }
  | { status: 'working' }
  | { status: 'ready'; deviceName: string }
  | { status: 'error'; message: string };

type SessionContext = {
  session: Session | null;
  isLoading: boolean;
  push: PushState;
  retryPush: () => void;
  signOut: () => Promise<void>;
};

const Context = createContext<SessionContext | null>(null);

export function useSession(): SessionContext {
  const value = use(Context);
  if (!value) throw new Error('useSession must be used inside <SessionProvider>');
  return value;
}

export function SessionProvider({ children }: PropsWithChildren) {
  const [session, setSession] = useState<Session | null>(null);
  const [isLoading, setLoading] = useState(true);
  // The outcome of the last registration, tagged with the user it was for. While a user has no outcome yet,
  // registration is in flight; with no user, there's nothing to register.
  const [outcome, setOutcome] = useState<{ userId: string; state: PushState } | null>(null);
  const registeredFor = useRef<string | null>(null);

  useEffect(() => {
    supabase.auth
      .getSession()
      .then(({ data }) => setSession(data.session))
      .finally(() => setLoading(false));
    const { data } = supabase.auth.onAuthStateChange((_event, next) => setSession(next));
    return () => data.subscription.unsubscribe();
  }, []);

  const userId = session?.user.id ?? null;

  const register = useCallback((forUser: string) => {
    registerThisDevice()
      .then(({ name }) => {
        setOutcome({ userId: forUser, state: { status: 'ready', deviceName: name } });
        // Again, now that this phone has a push channel to link the sign-in to.
        void registerSignIn();
      })
      .catch((e: unknown) => {
        console.warn('Push setup failed:', e);
        setOutcome({
          userId: forUser,
          state: {
            status: 'error',
            message: e instanceof PushSetupError ? e.message : errorText("Couldn't set up alerts", (e as Error).message),
          },
        });
      });
  }, []);

  // Describe this sign-in to the server once per app start, so Settings on any device can list it (sign-ins.ts).
  useEffect(() => {
    if (userId) void registerSignIn();
  }, [userId]);

  // Re-register once per signed-in user per app start; the RPC is idempotent.
  useEffect(() => {
    if (!userId || !pushSupported) {
      registeredFor.current = null;
      return;
    }
    if (registeredFor.current === userId) return;
    registeredFor.current = userId;
    register(userId);
  }, [userId, register]);

  const retryPush = useCallback(() => {
    if (!userId || !pushSupported) return;
    setOutcome(null);
    register(userId);
  }, [userId, register]);

  const push: PushState = !userId || !pushSupported
    ? { status: 'idle' }
    : outcome?.userId === userId
      ? outcome.state
      : { status: 'working' };

  const signOut = useCallback(async () => {
    await unregisterThisDevice();
    // 'local' signs out this phone only; the default ('global') would also end the user's other sessions.
    await supabase.auth.signOut({ scope: 'local' });
    setOutcome(null);
  }, []);

  return (
    <Context.Provider value={{ session, isLoading, push, retryPush, signOut }}>{children}</Context.Provider>
  );
}
