import { useFocusEffect, useRouter } from 'expo-router';
import { useCallback, useState } from 'react';
import { Pressable, ScrollView, StyleSheet, Switch, Text, View } from 'react-native';

import { ComputerAccessSection } from '@/components/computer-access';
import { Button, Notice, Row, Section } from '@/components/ui';
import { machineDetail, type Machine } from '@/lib/alerts';
import { getAppearance, setAppearance, type AppearancePref } from '@/lib/appearance';
import { atLimit, billingUrl, loadBilling, planText, type Billing } from '@/lib/billing';
import { confirm } from '@/lib/confirm';
import { openLink } from '@/lib/desktop';
import { deviceWord, isComputer } from '@/lib/device';
import { thisChannelId } from '@/lib/push';
import { useSession } from '@/lib/session';
import { endOtherSignIns, endSignIn, loadSignIns, signInDetail, signInOrigin, signInTitle, type SignIn } from '@/lib/sign-ins';
import { pageWidth } from '@/lib/layout';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';
import { errorText } from '@/lib/errors';

const APPEARANCES: { value: AppearancePref; label: string }[] = [
  { value: 'system', label: `Same as ${deviceWord}` },
  { value: 'light', label: 'Light' },
  { value: 'dark', label: 'Dark' },
];

type Phone = { id: string; name: string };

export default function Settings() {
  const c = useColors();
  const router = useRouter();
  const { session, push, retryPush, signOut } = useSession();
  const [machines, setMachines] = useState<Machine[] | null>(null);
  const [phones, setPhones] = useState<Phone[] | null>(null);
  const [signIns, setSignIns] = useState<SignIn[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [signingOut, setSigningOut] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [appearance, setAppearanceState] = useState<AppearancePref>(getAppearance);
  const [emailOn, setEmailOn] = useState<boolean | null>(null);
  const [billing, setBilling] = useState<Billing | null>(null);
  const [eventTypes, setEventTypes] = useState<string[] | null>(null);

  function chooseAppearance(pref: AppearancePref) {
    setAppearanceState(pref);
    setAppearance(pref);
  }

  const reloadPhones = useCallback(() => {
    supabase
      .from('channels')
      .select('id, name')
      .eq('kind', 'expo')
      .is('disabled_at', null)
      .order('created_at', { ascending: true })
      .then(({ data, error: err }) => {
        if (err) setError(errorText("Couldn't load phones", err.message));
        else setPhones(data as Phone[]);
      });
  }, []);

  // Missing on a server from before sign-ins were listed: then the section just isn't shown.
  const reloadSignIns = useCallback(() => {
    loadSignIns().then(({ data }) => setSignIns(data));
  }, []);

  useFocusEffect(
    useCallback(() => {
      reloadPhones();
      reloadSignIns();
      supabase
        .from('machines')
        .select('id, name, platform, last_seen_at, revoked_at, remote_folders')
        .order('created_at', { ascending: true })
        .then(({ data, error: err }) => {
          if (err) setError(errorText("Couldn't load computers", err.message));
          else {
            setError(null);
            setMachines(data as Machine[]);
          }
        });
      // The plan, and whether email alerts are on: they're off by default and come with a seat.
      loadBilling().then(({ data, error: err }) => {
        if (err || !data) return setError(errorText("Couldn't load your plan", err ?? 'no data'));
        setBilling(data);
        setEmailOn(data.email_on);
      });
      supabase
        .from('rules')
        .select('event_types')
        .single()
        .then(({ data, error: err }) => {
          if (err) setError(errorText("Couldn't load your alert settings", err.message));
          else setEventTypes(data.event_types as string[]);
        });
    }, [reloadPhones, reloadSignIns]),
  );

  // Off, they're still recorded and listed, just not sent (ingest_event); a question or failure always is.
  async function toggleFinished(on: boolean) {
    const before = eventTypes ?? [];
    const next = on ? [...before.filter((t) => t !== 'finished'), 'finished'] : before.filter((t) => t !== 'finished');
    setEventTypes(next);
    const { error: err } = await supabase
      .from('rules')
      .update({ event_types: next })
      .eq('user_id', session?.user.id ?? '');
    if (err) {
      setEventTypes(before);
      setError(errorText(`Couldn't turn finished alerts ${on ? 'on' : 'off'}`, err.message));
    }
  }

  async function toggleEmail(on: boolean) {
    setEmailOn(on);
    const { error: err } = await supabase.rpc('set_email_alerts', { p_on: on });
    if (err) {
      setEmailOn(!on);
      setError(errorText(`Couldn't turn email alerts ${on ? 'on' : 'off'}`, err.message));
    }
  }

  // For a phone that's lost or replaced. If this phone was refused for having too many, it gets the free place now.
  function confirmRemovePhone(p: Phone) {
    confirm(
      `Remove “${p.name}”?`,
      'It stops getting alerts. If Agent Checklist is opened on it while signed in, it connects again.',
      'Remove',
      async () => {
        const { error: err } = await supabase.from('channels').delete().eq('id', p.id);
        if (err) return setError(errorText(`Couldn't remove ${p.name}`, err.message));
        setPhones((list) => list?.filter((x) => x.id !== p.id) ?? null);
        if (push.status === 'error') retryPush();
      },
    );
  }

  // Ends the sign-in on the server: that device's token is refused from then on (check_session), and a phone stops
  // getting alerts.
  function confirmEndSignIn(s: SignIn) {
    const title = signInTitle(s);
    confirm(
      `Sign out “${title}”?`,
      `${signInOrigin(s)} It loses access at once, and needs a new code from your email to sign in again.`,
      'Sign out',
      async () => {
        const err = await endSignIn(s.id);
        if (err) return setError(errorText(`Couldn't sign out ${title}`, err));
        reloadSignIns();
        reloadPhones();
      },
    );
  }

  function confirmEndOthers() {
    confirm(
      'Sign out everywhere else?',
      `Every other phone, computer and browser signed in as ${session?.user.email ?? 'you'} is signed out, and other phones stop getting alerts. Computers connected with agentping stay connected.`,
      'Sign out the others',
      async () => {
        const err = await endOtherSignIns();
        if (err) return setError(errorText("Couldn't sign out the other devices", err));
        reloadSignIns();
        reloadPhones();
        // This phone's own alerts were set up before its sign-in was recorded: set them up again.
        retryPush();
      },
    );
  }

  function confirmSignOut() {
    const message = isComputer
      ? 'Alerts stop showing in this app until you sign in again. Notifications from agentping on this computer go on.'
      : 'This phone stops getting alerts until you sign in again.';
    confirm('Sign out?', message, 'Sign out', async () => {
      setSigningOut(true);
      await signOut();
    });
  }

  // delete_account removes the user and cascades to their computers, alerts and channels; then sign out here.
  function confirmDelete() {
    confirm(
      'Delete your account?',
      'Your computers are disconnected and your alerts and settings are deleted. This can’t be undone.',
      'Delete account',
      async () => {
        setDeleting(true);
        const { error: err } = await supabase.rpc('delete_account');
        if (err) {
          setDeleting(false);
          setError(errorText("Couldn't delete your account", err.message));
          return;
        }
        await signOut();
      },
    );
  }

  const pushDetail =
    push.status === 'ready'
      ? `Alerts on as “${push.deviceName}”`
      : push.status === 'working'
        ? 'Setting up…'
        : push.status === 'error'
          ? push.message
          : isComputer
            ? 'Notifications here come from agentping'
            : 'Not set up';

  return (
    <ScrollView
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      contentContainerStyle={[styles.container, pageWidth]}>
      <Section title="Account">
        <Row title={session?.user.email ?? 'Signed in'} detail="Signed in" />
        <Row title={`This ${deviceWord}`} detail={pushDetail} last />
      </Section>

      <Section title="Plan">
        <Row {...(billing ? planText(billing) : { title: 'Loading…' })} last={!isComputer || !billing} />
        {isComputer && billing && (
          <Row
            title={billing.has_seat ? 'Manage billing' : 'Get a seat'}
            detail="agent-checklist.com"
            accent
            onPress={() => openLink(billingUrl)}
            last
          />
        )}
      </Section>

      <Section title="Alerts">
        <View style={styles.option}>
          <View style={styles.switchText}>
            <Text style={[styles.optionLabel, { color: c.text }]}>When a session finishes</Text>
            <Text style={[styles.switchDetail, { color: c.secondary }]}>
              {eventTypes?.includes('finished') === false
                ? 'Only listed here. You still get told when one needs you or fails.'
                : 'Notifies you each time. You always get told when one needs you or fails.'}
            </Text>
          </View>
          <Switch
            value={eventTypes?.includes('finished') ?? true}
            disabled={eventTypes == null}
            onValueChange={toggleFinished}
            trackColor={{ true: c.tint }}
            accessibilityLabel="Alerts when a session finishes"
          />
        </View>
      </Section>

      <Section title="Email alerts">
        <View style={styles.option}>
          <View style={styles.switchText}>
            <Text style={[styles.optionLabel, { color: c.text }]}>Also email me</Text>
            <Text style={[styles.switchDetail, { color: c.secondary }]} numberOfLines={1}>
              {billing && !billing.has_seat ? 'Comes with a paid seat' : (session?.user.email ?? 'Your account email')}
            </Text>
          </View>
          <Switch
            value={emailOn ?? false}
            disabled={emailOn == null || !billing?.has_seat}
            onValueChange={toggleEmail}
            trackColor={{ true: c.tint }}
            accessibilityLabel="Email alerts"
          />
        </View>
      </Section>

      <Section title="Computers">
        {machines == null ? (
          <Row title="Loading…" last />
        ) : (
          <>
            {machines.map((m) => (
              <Row
                key={m.id}
                title={m.name}
                detail={machineDetail(m)}
                onPress={() => router.push(`/computer/${m.id}`)}
                accessibilityHint="Rename or remove this computer"
              />
            ))}
            {machines.some((m) => m.remote_folders != null && !m.revoked_at) && (
              <Row
                title="Start a session"
                detail="Send a prompt to Claude Code on a computer"
                accent
                onPress={() => router.push('/new-session')}
              />
            )}
            <Row
              title={machines.length === 0 ? 'Add your first computer' : 'Add another computer'}
              detail={
                atLimit(billing, 'machine', machines.filter((m) => !m.revoked_at).length)
                  ? `Without a seat you get 1 computer. Remove the one you have first${isComputer ? ', or get a seat' : ''}.`
                  : 'Run one command on it, then approve it'
              }
              accent
              onPress={() => router.push('/setup')}
              last
            />
          </>
        )}
      </Section>

      <ComputerAccessSection />

      <Section title="Phones">
        {(phones ?? []).map((p) => {
          const here = p.id === thisChannelId();
          return (
            <Row
              key={p.id}
              title={p.name}
              detail={here ? 'This phone' : 'Gets your alerts'}
              onPress={here ? undefined : () => confirmRemovePhone(p)}
              accessibilityHint={here ? undefined : 'Remove this phone'}
            />
          );
        })}
        <Row
          title="Add a phone"
          detail={
            atLimit(billing, 'phone', phones?.length ?? 0)
              ? `Without a seat you get alerts on 1 phone. Remove the one you have first${isComputer ? ', or get a seat' : ''}.`
              : `Install Agent Checklist on it and sign in as ${session?.user.email ?? 'you'}`
          }
          last
        />
      </Section>

      {signIns && signIns.length > 0 && (
        <Section title="Where you’re signed in">
          {signIns.map((s, i) => (
            <Row
              key={s.id}
              title={signInTitle(s)}
              detail={signInDetail(s)}
              onPress={s.current ? undefined : () => confirmEndSignIn(s)}
              accessibilityHint={s.current ? undefined : 'Sign this device out'}
              last={signIns.length === 1 && i === 0}
            />
          ))}
          {signIns.length > 1 && <Row title="Sign out everywhere else" accent onPress={confirmEndOthers} last />}
        </Section>
      )}
      {error && <Notice tone="error">{error}</Notice>}

      <Section title="Appearance">
        {APPEARANCES.map((a, i) => (
          <Pressable
            key={a.value}
            onPress={() => chooseAppearance(a.value)}
            accessibilityRole="radio"
            accessibilityState={{ selected: appearance === a.value }}
            style={({ pressed }) => [
              styles.option,
              pressed && { backgroundColor: c.border },
              i < APPEARANCES.length - 1 && { borderBottomColor: c.border, borderBottomWidth: StyleSheet.hairlineWidth },
            ]}>
            <Text style={[styles.optionLabel, { color: c.text }]}>{a.label}</Text>
            {appearance === a.value && <View style={[styles.selected, { backgroundColor: c.tint }]} />}
          </Pressable>
        ))}
      </Section>

      <Button title="Sign out" variant="destructive" onPress={confirmSignOut} loading={signingOut} />
      <Button title="Delete account" variant="plain" onPress={confirmDelete} loading={deleting} />
      <Text style={[styles.footer, { color: c.secondary }]}>
        Agent Checklist ·{' '}
        <Text style={{ color: c.tint }} onPress={() => openLink('https://agent-checklist.com/privacy')}>
          Privacy
        </Text>{' '}
        ·{' '}
        <Text style={{ color: c.tint }} onPress={() => openLink('https://agent-checklist.com/support')}>
          Support
        </Text>
      </Text>
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  container: { padding: 16, gap: 22 },
  footer: { fontSize: 13, textAlign: 'center' },
  option: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 16,
    paddingVertical: 13,
  },
  optionLabel: { fontSize: 16 },
  switchText: { flex: 1, marginRight: 12 },
  switchDetail: { fontSize: 13, marginTop: 2 },
  selected: { width: 10, height: 10, borderRadius: 5 },
});
