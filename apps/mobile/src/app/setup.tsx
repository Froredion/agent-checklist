import { useFocusEffect, useRouter } from 'expo-router';
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { Platform, Pressable, ScrollView, Share, StyleSheet, Text, View } from 'react-native';

import { Button, Notice } from '@/components/ui';
import { atLimit, billingUrl, loadBilling, type Billing } from '@/lib/billing';
import { openLink } from '@/lib/desktop';
import { deviceWord, isComputer } from '@/lib/device';
import { pageWidth } from '@/lib/layout';
import {
  emailPairingLink,
  INSTALL_COMMANDS,
  markSetupSeen,
  pairingCommand,
  pairingLink,
  type InstallPlatform,
  type Pairing,
} from '@/lib/onboarding';
import { pushSupported } from '@/lib/push';
import { useSession } from '@/lib/session';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';

// The desktop app and web build are on the computer showing the QR, so there's nothing for them to scan.
const canScan = Platform.OS !== 'web';

type Computer = { id: string; name: string };
type Progress = { connected: Computer[]; added: Computer | null; hasAlert: boolean };

/**
 * Adding a computer, the first or a later one: get the install command onto it, see the test alert. The command
 * carries a pairing code from this signed-in app, so the computer needs no email and no approval, only a yes to the account it names; if the code can't be
 * had, the plain command and an approve step take over. Each step ticks itself off as it happens (the screen looks
 * every few seconds), so the user can follow along with the computer open. Only a computer that wasn't connected when
 * the screen opened counts, so the steps are the same for the second computer as for the first.
 */
export default function Setup() {
  const c = useColors();
  const router = useRouter();
  const { session, push, retryPush } = useSession();
  const email = session?.user.email ?? 'your email';
  const [platform, setPlatform] = useState<InstallPlatform>(
    isComputer && typeof navigator !== 'undefined' && /Win/i.test(navigator.userAgent) ? 'windows' : 'unix',
  );
  const known = useRef<Set<string> | null>(null);
  const [view, setView] = useState<Progress | null>(null);
  const [pairing, setPairing] = useState<Pairing | null>(null);
  const [pairingLoaded, setPairingLoaded] = useState(false);
  const [emailState, setEmailState] = useState<'idle' | 'sending' | 'sent' | 'failed'>('idle');
  const refreshAt = useRef(0);
  const [billing, setBilling] = useState<Billing | null>(null);

  useEffect(() => {
    loadBilling().then(({ data }) => setBilling(data));
  }, []);

  const loadPairing = useCallback(async () => {
    const { data, error } = await supabase.rpc('get_pairing_code');
    if (!error && data) {
      const p = data as Pairing;
      setPairing(p);
      // The server hands out a new code once this one has under 10 minutes left.
      refreshAt.current = new Date(p.expires_at).getTime() - 10 * 60_000;
    }
    setPairingLoaded(true);
  }, []);

  useEffect(() => {
    if (session) markSetupSeen(session.user.id);
  }, [session]);

  const check = useCallback(async () => {
    const ma = await supabase.from('machines').select('id, name').is('revoked_at', null).order('created_at');
    if (ma.error) {
      setView((v) => v ?? { connected: [], added: null, hasAlert: false });
      return;
    }
    const list = ma.data as Computer[];
    const seen = (known.current ??= new Set(list.map((m) => m.id)));
    const added = list.find((m) => !seen.has(m.id)) ?? null;
    const ev = added ? await supabase.from('events').select('id').eq('machine_id', added.id).limit(1) : null;
    setView({ connected: list.filter((m) => seen.has(m.id)), added, hasAlert: (ev?.data?.length ?? 0) > 0 });
    if (refreshAt.current && Date.now() > refreshAt.current) loadPairing();
  }, [loadPairing]);

  // Look now and every 4 seconds while this screen shows, so steps tick off while the user is at the computer.
  useFocusEffect(
    useCallback(() => {
      check();
      loadPairing();
      const t = setInterval(check, 4_000);
      return () => clearInterval(t);
    }, [check, loadPairing]),
  );

  const connected = view?.connected ?? [];
  const adding = connected.length > 0;
  const computer = view?.added?.name ?? null;
  const hasAlert = view?.hasAlert ?? false;
  const target = adding ? 'the new computer' : 'your computer';
  const pushDone = push.status === 'ready';
  // The phone's own alerts; a computer gets its alerts from the CLI, so the desktop app skips this step. Someone
  // adding another computer has been through it already, unless notifications have stopped working.
  const showPushStep = pushSupported && !isComputer && !(adding && pushDone);
  const installed = computer != null;
  // The computer steps go in order: the first not done is the one to do now. The notifications step stands apart
  // (highlighted until it's done), so a phone with notifications off still moves through the rest.
  const paired = pairing != null;
  const computerSteps = paired ? [installed, hasAlert] : [installed, installed, hasAlert];
  const current = computerSteps.findIndex((done) => !done);
  const allDone = current === -1 && (!showPushStep || pushDone);
  // Free has one computer (docs/PLAN.md §10): say so before the steps, not at the approval that would fail.
  const overLimit = adding && !allDone && atLimit(billing, 'machine', connected.length);
  let n = 0;
  const state = (done: boolean, standalone = false) => {
    const i = n++;
    const active = standalone ? !done : i - (showPushStep ? 1 : 0) === current;
    return { number: i + 1, done, active };
  };

  const command = pairing ? pairingCommand(platform, pairing.code) : INSTALL_COMMANDS[platform];
  // On a phone the link is the thing to send: the page it opens knows the computer's OS. The desktop app is already
  // at a computer, so it shows the command itself.
  const link = pairing && !isComputer ? pairingLink(pairing.code) : null;
  const addAnother = () => {
    if (view?.added) known.current?.add(view.added.id);
    setView((v) => v && { connected: v.added ? [...v.connected, v.added] : v.connected, added: null, hasAlert: false });
    setEmailState('idle');
    loadPairing(); // the last code has been used
  };
  const share = () =>
    Share.share({
      message: link
        ? `Open this on the computer you want to add to Agent Checklist. It works once, for about an hour:\n\n${link}`
        : `Install Agent Checklist on your computer. In a terminal${platform === 'windows' ? ' (PowerShell)' : ''}, run:\n\n` +
          `${command}\n\nOr visit https://agent-checklist.com`,
    }).catch(() => {});
  const emailLink = async () => {
    if (!session) return;
    setEmailState('sending');
    setEmailState((await emailPairingLink(session.access_token)) ? 'sent' : 'failed');
  };

  return (
    <ScrollView
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      contentContainerStyle={[styles.container, pageWidth]}>
      <View style={styles.intro}>
        {view && (
          <Text style={[styles.title, { color: c.text }]}>
            {allDone ? (adding ? `${computer} is connected` : 'You’re all set') : adding ? 'Add another computer' : 'Let’s get you set up'}
          </Text>
        )}
        {view && (
          <Text style={[styles.lead, { color: c.secondary }]}>
            {allDone
              ? `From now on, when a coding agent session on ${computer} finishes, needs you, or fails, you’ll get a ping here.`
              : adding
                ? `Do these steps on the computer you want to add. Its alerts show up here too, under its own name. Already connected: ${connected.map((m) => m.name).join(', ')}.`
                : `Agent Checklist watches Claude Code, Codex, Gemini CLI, opencode and Cursor on your computer and pings this ${deviceWord} when a session finishes or needs you. It takes about a minute.`}
          </Text>
        )}
      </View>

      {overLimit && (
        <View style={styles.limit}>
          <Notice tone="error">
            Without a seat you get 1 computer, and {connected.map((m) => m.name).join(', ')} is connected. Remove it under
            Computers in Settings first{isComputer ? ', or get a seat' : ''}.
          </Notice>
          {isComputer && <Button title="Get a seat" variant="plain" onPress={() => openLink(billingUrl)} />}
        </View>
      )}

      {showPushStep && (
        <Step {...state(pushDone, true)} title={`Allow notifications on this ${deviceWord}`}>
          {push.status === 'error' ? (
            <>
              <Notice tone="error">{push.message}</Notice>
              <Button title="Try again" variant="plain" onPress={retryPush} />
            </>
          ) : (
            <Body>{pushDone ? 'Alerts will come to this phone.' : 'Setting up alerts…'}</Body>
          )}
        </Step>
      )}

      <Step {...state(installed)} title={link ? `Open this link on ${target}` : `Install Agent Checklist on ${target}`}>
        {installed ? (
          <Body>Installed on {computer}.</Body>
        ) : !pairingLoaded ? null : link ? (
          <>
            <Body>
              It shows one command to paste into a terminal. That adds Agent Checklist to your coding agents, once you confirm
              it’s your account.
            </Body>
            <OneLine text={link.replace('https://', '')} />
            <Button title={adding ? 'Send it to the new computer' : 'Send it to my computer'} onPress={share} />
            <Button
              title={emailState === 'sent' ? `Sent to ${email}` : 'Email it to me'}
              variant="plain"
              loading={emailState === 'sending'}
              disabled={emailState === 'sent'}
              onPress={emailLink}
            />
            {emailState === 'failed' && <Notice tone="error">That didn’t send. Wait a minute and try again.</Notice>}
            <Body small>The link works once, for about an hour. Ran the installer without it? Scan the QR code it shows with your camera.</Body>
            {canScan && <Button title="Scan its QR code" variant="plain" onPress={() => router.push('/scan')} />}
            <Button title="Enter its code instead" variant="plain" onPress={() => router.push('/approve')} />
          </>
        ) : (
          <>
            <Body>
              {isComputer
                ? `${adding ? 'On the new computer, open' : 'Open'} a terminal and run this. It installs the small \`agentping\` tool and adds it to the coding agents you have.`
                : `On ${target}, open a terminal and run this. It installs the small \`agentping\` tool and adds it to the coding agents you have.`}
              {paired ? ' It asks you to confirm your account. The command works once, for about an hour.' : ''}
            </Body>
            <View style={[styles.tabs, { backgroundColor: c.border }]}>
              {(['unix', 'windows'] as const).map((p) => (
                <Pressable
                  key={p}
                  onPress={() => setPlatform(p)}
                  accessibilityRole="tab"
                  accessibilityState={{ selected: platform === p }}
                  style={[styles.tab, platform === p && { backgroundColor: c.card }]}>
                  <Text style={[styles.tabText, { color: platform === p ? c.text : c.secondary }]}>
                    {p === 'unix' ? 'macOS & Linux' : 'Windows'}
                  </Text>
                </Pressable>
              ))}
            </View>
            <OneLine text={command} />
            {!isComputer && <Button title={adding ? 'Send it to the new computer' : 'Send it to my computer'} variant="plain" onPress={share} />}
            {!isComputer && (
              <Body small>Sends the command by AirDrop, Messages or email. Or open agent-checklist.com on your computer.</Body>
            )}
          </>
        )}
      </Step>

      {!paired && pairingLoaded && (
        <Step {...state(installed)} title={`Approve ${target}`}>
          {installed ? (
            <Body>{computer} is connected.</Body>
          ) : (
            <>
              <Body>
                When the installer asks for your email, enter <Text style={{ color: c.text, fontWeight: '600' }}>{email}</Text>.
                {isComputer
                  ? ' Then approve it in the Agent Checklist app on your phone, or enter the code it shows here.'
                  : ' This phone gets an “Approve” notification: tap it and check the code matches. Or skip the email and scan the QR code it shows with your camera.'}
              </Body>
              {canScan && <Button title="Scan its QR code" variant="plain" onPress={() => router.push('/scan')} />}
              <Button title="Enter a code instead" variant="plain" onPress={() => router.push('/approve')} />
            </>
          )}
        </Step>
      )}

      <Step {...state(hasAlert)} title="Get your first alert">
        <Body>
          {hasAlert
            ? 'Your first alert arrived. Tap any alert to see what the session said.'
            : 'The installer finishes by sending a test alert. If you skipped it, run `agentping test`.'}
        </Body>
      </Step>

      <View style={styles.footer}>
        {allDone ? (
          <>
            <Button title="Go to my alerts" onPress={() => router.back()} />
            <Button title="Add another computer" variant="plain" onPress={addAnother} />
          </>
        ) : (
          <Button title={adding ? 'Not now' : 'I’ll do this later'} variant="plain" onPress={() => router.back()} />
        )}
        {!allDone && (
          <Body small center>
            You can come back to this from Computers in Settings.
          </Body>
        )}
      </View>
    </ScrollView>
  );
}

/** One line, scrolled sideways: wrapped at the hyphen in agent-checklist.com, it reads as two commands. */
function OneLine({ text }: { text: string }) {
  const c = useColors();
  return (
    <ScrollView
      horizontal
      showsHorizontalScrollIndicator={false}
      style={[styles.command, { backgroundColor: c.background, borderColor: c.border }]}
      contentContainerStyle={styles.commandContent}>
      <Text selectable numberOfLines={1} style={[styles.commandText, { color: c.text }]}>
        {text}
      </Text>
    </ScrollView>
  );
}

function Step({
  number,
  title,
  done,
  active,
  children,
}: {
  number: number;
  title: string;
  done: boolean;
  active: boolean;
  children: ReactNode;
}) {
  const c = useColors();
  return (
    <View
      style={[styles.step, { backgroundColor: c.card }, active && { borderColor: c.tint }, !done && !active && styles.later]}
      accessibilityLabel={`Step ${number}${done ? ', done' : ''}: ${title}`}>
      <View style={styles.stepHeader}>
        <View
          style={[
            styles.badge,
            done ? { backgroundColor: c.tint } : { borderColor: active ? c.tint : c.border, borderWidth: 2 },
          ]}>
          <Text style={[styles.badgeText, { color: done ? c.tintText : active ? c.text : c.secondary }]}>
            {done ? '✓' : number}
          </Text>
        </View>
        <Text style={[styles.stepTitle, { color: c.text }]}>{title}</Text>
      </View>
      <View style={styles.stepBody}>{children}</View>
    </View>
  );
}

function Body({ children, small, center }: { children: ReactNode; small?: boolean; center?: boolean }) {
  const c = useColors();
  return (
    <Text style={[small ? styles.small : styles.body, center && styles.center, { color: c.secondary }]}>{children}</Text>
  );
}

const mono = Platform.select({ ios: 'Menlo', android: 'monospace', default: 'ui-monospace, Menlo, monospace' });

const styles = StyleSheet.create({
  limit: { gap: 8 },
  container: { padding: 20, gap: 14, paddingBottom: 40 },
  intro: { gap: 8, marginBottom: 6 },
  title: { fontSize: 28, fontWeight: '700' },
  lead: { fontSize: 16, lineHeight: 22 },
  step: { borderRadius: 14, padding: 16, gap: 10, borderWidth: 2, borderColor: 'transparent' },
  later: { opacity: 0.6 },
  stepHeader: { flexDirection: 'row', alignItems: 'center', gap: 12 },
  badge: { width: 28, height: 28, borderRadius: 14, alignItems: 'center', justifyContent: 'center' },
  badgeText: { fontSize: 15, fontWeight: '700' },
  stepTitle: { fontSize: 17, fontWeight: '600', flex: 1 },
  stepBody: { gap: 10, paddingLeft: 40 },
  body: { fontSize: 15, lineHeight: 21 },
  small: { fontSize: 13, lineHeight: 18 },
  center: { textAlign: 'center' },
  tabs: { flexDirection: 'row', borderRadius: 9, padding: 2 },
  tab: { flex: 1, borderRadius: 7, paddingVertical: 6, alignItems: 'center' },
  tabText: { fontSize: 13, fontWeight: '600' },
  command: { borderRadius: 10, borderWidth: StyleSheet.hairlineWidth, flexGrow: 0 },
  commandContent: { padding: 12 },
  commandText: { fontFamily: mono, fontSize: 13, lineHeight: 19 },
  footer: { gap: 8, marginTop: 6 },
});
