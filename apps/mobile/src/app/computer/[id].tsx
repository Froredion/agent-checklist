import { useLocalSearchParams, useRouter } from 'expo-router';
import { useEffect, useState } from 'react';
import { ScrollView, StyleSheet } from 'react-native';

import { Button, Field, Notice, Row, Section } from '@/components/ui';
import { machineDetail, type Machine } from '@/lib/alerts';
import { confirm } from '@/lib/confirm';
import { errorText } from '@/lib/errors';
import { pageWidth } from '@/lib/layout';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';

/** One connected computer: give it a name you'll recognize in alerts, or remove it. */
export default function ComputerScreen() {
  const c = useColors();
  const router = useRouter();
  const { id } = useLocalSearchParams<{ id: string }>();
  const [machine, setMachine] = useState<Machine | null>(null);
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    supabase
      .from('machines')
      .select('id, name, platform, last_seen_at, revoked_at, remote_folders')
      .eq('id', id)
      .maybeSingle()
      .then(({ data, error: err }) => {
        if (err) return setError(errorText("Couldn't load this computer", err.message));
        setMachine(data as Machine | null);
        setName((data as Machine | null)?.name ?? '');
      });
  }, [id]);

  const trimmed = name.trim();
  const changed = machine != null && trimmed.length > 0 && trimmed !== machine.name;

  async function save() {
    setBusy(true);
    setError(null);
    const { error: err } = await supabase.from('machines').update({ name: trimmed }).eq('id', id);
    setBusy(false);
    if (err) setError(errorText("Couldn't rename this computer", err.message));
    else router.back();
  }

  // Deleting cascades to the computer's alerts; its token stops working at once.
  function confirmRemove() {
    if (!machine) return;
    confirm(
      `Remove “${machine.name}”?`,
      'It stops sending alerts, and its alerts are deleted. Run `agentping login` on it to connect it again.',
      'Remove',
      async () => {
        const { error: err } = await supabase.from('machines').delete().eq('id', id);
        if (err) setError(errorText(`Couldn't remove ${machine.name}`, err.message));
        else router.back();
      },
    );
  }

  return (
    <ScrollView
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerStyle={[styles.container, pageWidth]}>
      {machine && (
        <>
          <Section>
            <Row title={machine.name} detail={machineDetail(machine)} last />
          </Section>
          <Field
            label="Name in your alerts"
            value={name}
            onChangeText={setName}
            autoCorrect={false}
            maxLength={64}
            returnKeyType="done"
            onSubmitEditing={() => changed && !busy && save()}
          />
          <Button title="Save name" onPress={save} disabled={!changed} loading={busy} />
          {machine.remote_folders != null && !machine.revoked_at && (
            <Button
              title="Start a session on it"
              variant="plain"
              onPress={() => router.push({ pathname: '/new-session', params: { machine: machine.id } })}
            />
          )}
          <Button title="Remove this computer" variant="destructive" onPress={confirmRemove} />
        </>
      )}
      {error && <Notice tone="error">{error}</Notice>}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  container: { padding: 16, gap: 16 },
});
