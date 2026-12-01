import { useLocalSearchParams } from 'expo-router';
import { useEffect, useMemo, useRef, useState } from 'react';
import { ScrollView, StyleSheet, Text } from 'react-native';

import { Picker } from '@/components/picker';
import { Button, Field, Notice, Row, Section } from '@/components/ui';
import { openSessionLink } from '@/lib/alerts';
import { errorText } from '@/lib/errors';
import { pageWidth } from '@/lib/layout';
import { isLiveUp, subscribeLive } from '@/lib/live';
import { folderLabels, lastMachine, recentFolders, rememberFolder } from '@/lib/recent-folders';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';

type RemoteMachine = { id: string; name: string; remote_folders: string[] };
type Sent = { id: string; machine: string; link: string | null; error: string | null; waitedS: number };

const POLL_MS = 2000;
// With the live socket up the computer's report arrives as a hint (src/lib/live.ts); this is only the backstop.
const LIVE_POLL_MS = 6000;
const GIVE_UP_S = 120;

/**
 * Start a new Claude Code session on one of your computers (docs/PLAN.md §3a). Only computers that turned remote
 * prompts on (`agentping config set remote-prompts on`) are listed, with the folders they allow. The computer starts the
 * session with Remote Control on and reports its claude.ai link, which this screen then opens.
 */
export default function NewSessionScreen() {
  const c = useColors();
  const { machine: wanted } = useLocalSearchParams<{ machine?: string }>();
  const [machines, setMachines] = useState<RemoteMachine[] | null>(null);
  const [machineId, setMachineId] = useState<string | null>(null);
  const [folder, setFolder] = useState<string | null>(null);
  const [prompt, setPrompt] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sent, setSent] = useState<Sent | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    supabase
      .from('machines')
      .select('id, name, remote_folders')
      .is('revoked_at', null)
      .not('remote_folders', 'is', null)
      .order('created_at')
      .then(({ data, error: err }) => {
        if (err) return setError(errorText("Couldn't load your computers", err.message));
        const list = (data ?? []) as RemoteMachine[];
        setMachines(list);
        // The computer the alert list asked for, else the one used last on this device, else the first.
        const saved = lastMachine();
        const first = list.find((m) => m.id === wanted) ?? list.find((m) => m.id === saved) ?? list[0];
        if (first) choose(first);
      });
    return () => {
      if (timer.current) clearTimeout(timer.current);
    };
  }, [wanted]);

  const machine = machines?.find((m) => m.id === machineId) ?? null;
  const labels = useMemo(() => folderLabels(machine?.remote_folders ?? []), [machine]);
  // Read again whenever the computer changes or a session starts.
  const recent = useMemo(
    () => (machine ? recentFolders(machine.id).filter((f) => machine.remote_folders.includes(f)) : []),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [machine, sent?.id],
  );

  /** Switch computer, starting in the folder last used there. */
  function choose(m: RemoteMachine) {
    setMachineId(m.id);
    setFolder(recentFolders(m.id).find((f) => m.remote_folders.includes(f)) ?? m.remote_folders[0] ?? null);
  }

  // Until the computer reports the session's link, or why it couldn't start it.
  const pending = sent != null && !sent.link && !sent.error && sent.waitedS < GIVE_UP_S;
  const [nudge, setNudge] = useState(0);
  const lastNudge = useRef(0);
  useEffect(() => (pending ? subscribeLive(['prompts'], () => setNudge((n) => n + 1)) : undefined), [pending]);
  useEffect(() => {
    if (!pending || !sent) return;
    const wait = nudge !== lastNudge.current ? 0 : isLiveUp() ? LIVE_POLL_MS : POLL_MS;
    lastNudge.current = nudge;
    const asked = Date.now();
    timer.current = setTimeout(async () => {
      const { data } = await supabase.from('remote_prompts').select('link, error').eq('id', sent.id).maybeSingle();
      const waited = (Date.now() - asked) / 1000;
      setSent({ ...sent, link: data?.link ?? null, error: data?.error ?? null, waitedS: sent.waitedS + waited });
    }, wait);
    return () => {
      if (timer.current) clearTimeout(timer.current);
    };
  }, [pending, sent, nudge]);

  async function send() {
    if (!machine || !folder || !prompt.trim()) return;
    setBusy(true);
    setError(null);
    const { data, error: err } = await supabase.rpc('send_remote_prompt', {
      p_machine_id: machine.id,
      p_folder: folder,
      p_prompt: prompt.trim(),
    });
    setBusy(false);
    if (err) return setError(errorText("Couldn't send the prompt", err.message));
    rememberFolder(machine.id, folder);
    const s = { id: data as string, machine: machine.name, link: null, error: null, waitedS: 0 };
    setSent(s);
    setPrompt('');
  }

  if (machines && machines.length === 0) {
    return (
      <ScrollView style={{ backgroundColor: c.background }} contentContainerStyle={[styles.container, pageWidth]}>
        <Notice>
          None of your computers takes prompts yet. It’s off unless you turn it on, on the computer itself:
          {'\n\n'}agentping config set remote-prompts on{'\n'}agentping config add remote-folder ~/code/my-app
          {'\n\n'}Sessions start in Claude Code with Remote Control on, so you can follow them in the Claude app.
        </Notice>
      </ScrollView>
    );
  }

  return (
    <ScrollView
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerStyle={[styles.container, pageWidth]}>
      {machines && machines.length > 1 && (
        <Picker
          title="Computer"
          options={machines.map((m) => ({ key: m.id, title: m.name }))}
          selected={machineId}
          searchPlaceholder="Search computers"
          onSelect={(id) => {
            const m = machines.find((x) => x.id === id);
            if (m) choose(m);
          }}
        />
      )}
      {machine &&
        (machine.remote_folders.length === 0 ? (
          <Section title={`Folder on ${machine.name}`}>
            <Row title="No folders yet" detail="agentping config add remote-folder PATH, on the computer" last />
          </Section>
        ) : (
          <Picker
            title={machines && machines.length > 1 ? 'Folder' : `Folder on ${machine.name}`}
            options={machine.remote_folders.map((f) => ({ key: f, title: labels.get(f) ?? f, detail: f }))}
            selected={folder}
            recent={recent}
            allTitle="All folders"
            searchPlaceholder="Search folders"
            onSelect={setFolder}
          />
        ))}
      {machine && (
        <>
          <Field
            label="Prompt"
            value={prompt}
            onChangeText={setPrompt}
            multiline
            maxLength={20000}
            placeholder="What should Claude do?"
            style={styles.prompt}
            textAlignVertical="top"
          />
          <Button
            title="Start session"
            onPress={send}
            loading={busy}
            disabled={!folder || !prompt.trim() || pending}
          />
          <Text style={[styles.hint, { color: c.secondary }]}>
            Claude Code starts in that folder on {machine.name}, with its own permission settings, and Remote Control on.
          </Text>
        </>
      )}
      {sent && <Status sent={sent} />}
      {error && <Notice tone="error">{error}</Notice>}
    </ScrollView>
  );
}

function Status({ sent }: { sent: Sent }) {
  if (sent.link) {
    return (
      <>
        <Notice>Started on {sent.machine}.</Notice>
        <Button title="Open session" variant="plain" onPress={() => openSessionLink(sent.link!).catch(() => {})} />
      </>
    );
  }
  if (sent.error) return <Notice tone="error">{sent.error}</Notice>;
  if (sent.waitedS >= GIVE_UP_S) {
    return (
      <Notice tone="error">
        {sent.machine} hasn’t started it. Is it awake, with agentping watch running? A prompt it doesn’t pick up within 10
        minutes is dropped.
      </Notice>
    );
  }
  return <Notice>Starting on {sent.machine}…</Notice>;
}

const styles = StyleSheet.create({
  container: { padding: 16, gap: 16 },
  prompt: { minHeight: 140 },
  hint: { fontSize: 13, lineHeight: 18 },
});
