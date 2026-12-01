import { useLocalSearchParams, useRouter } from 'expo-router';
import { useEffect, useState } from 'react';
import { ScrollView, StyleSheet, Text, View } from 'react-native';

import { Button, Field, Notice } from '@/components/ui';
import { isComputer } from '@/lib/device';
import { pageWidth } from '@/lib/layout';
import { formatUserCode } from '@/lib/pending-approval';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';
import { errorText } from '@/lib/errors';

function approveErrorMessage(message: string): string {
  switch (message) {
    case 'invalid_or_expired_code':
      return "That code doesn't match a waiting computer, or it expired. Run `agentping login` again and enter the new code.";
    case 'machine_limit_reached':
      return (
        'Without a seat an account gets 1 computer, and you have one connected already. ' +
        `Remove it under Computers in Settings first${isComputer ? ', or get a seat at agent-ping.com/billing' : ''}.`
      );
    case 'too_many_attempts':
      return 'Too many wrong codes. Wait ten minutes, then try again.';
    case 'not_authenticated':
      return 'You were signed out. Sign in again.';
    default:
      return errorText("Couldn't approve", message);
  }
}

// What the server knows about the computer behind a code (device_code_info): the name it gave, and where and when it
// asked. Shown before Approve, so a request that came out of nowhere looks like one.
type Asking = { hostname: string | null; platform: string; requested_from: string | null; age_s: number };

const PLATFORMS: Record<string, string> = { darwin: 'Mac', windows: 'Windows PC', linux: 'Linux computer' };

function ago(seconds: number): string {
  if (seconds < 60) return 'just now';
  const minutes = Math.round(seconds / 60);
  return `${minutes} minute${minutes === 1 ? '' : 's'} ago`;
}

export default function Approve() {
  const c = useColors();
  const router = useRouter();
  // Set when the "Approve a new computer?" notification, a link or a scanned QR opened this screen. Only the code is
  // taken from it: anyone can make such a link, so the computer's name comes from the server (asking, below).
  const params = useLocalSearchParams<{ code?: string }>();
  const prefilled = typeof params.code === 'string';
  const [code, setCode] = useState(() => formatUserCode(params.code ?? ''));
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [approved, setApproved] = useState<string | null>(null);

  // Kept with the code it answers, so an answer for a code since edited is never shown.
  const [looked, setLooked] = useState<{ code: string; asking: Asking | 'none' } | null>(null);

  const complete = /^[A-Z0-9]{4}-[A-Z0-9]{4}$/.test(code);

  const asking = complete && looked?.code === code ? looked.asking : null;

  useEffect(() => {
    if (!complete) return;
    let stale = false;
    supabase.rpc('device_code_info', { p_user_code: code }).then(({ data, error: err }) => {
      if (stale) return;
      // A server from before this lookup existed has no such function: approve as before, without the details.
      if (err) {
        if (err.message === 'too_many_attempts') setError(approveErrorMessage(err.message));
        return;
      }
      setLooked({ code, asking: (data as Asking | null) ?? 'none' });
    });
    return () => {
      stale = true;
    };
  }, [code, complete]);

  async function approve() {
    setBusy(true);
    setError(null);
    const { data, error: err } = await supabase.rpc('approve_device_code', {
      p_user_code: code,
      p_machine_name: name.trim() || null,
    });
    setBusy(false);
    if (err) {
      setError(approveErrorMessage(err.message));
      return;
    }
    const approvedName = (data as { machine_name?: string } | null)?.machine_name ?? 'Your computer';
    setApproved(approvedName);
  }

  return (
    <ScrollView
      style={{ backgroundColor: c.background }}
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerStyle={[styles.container, pageWidth]}>
      {approved ? (
        <>
          <Text style={[styles.done, { color: c.text }]}>✅ {approved} is connected</Text>
          <Text style={[styles.body, { color: c.secondary }]}>
            `agentping login` on that computer finishes in a few seconds. Its alerts will show up here.
          </Text>
          <Button title="Done" onPress={() => router.back()} />
        </>
      ) : (
        <>
          <Text style={[styles.body, { color: c.secondary }]}>
            {prefilled
              ? 'A computer is asking to send alerts to your account. Approve only if you just ran `agentping login` on it yourself and this code matches the one in its terminal.'
              : 'Enter the code your computer shows. To get one, run the install command on it, or `agentping login` if it’s already installed.'}
          </Text>
          {prefilled && (
            <Notice tone="error">
              Didn’t just run it? Someone else may be trying to connect their computer to your account. Go back
              without approving.
            </Notice>
          )}
          <Field
            label="Code"
            value={code}
            onChangeText={(t) => setCode(formatUserCode(t))}
            placeholder="ABCD-1234"
            autoCapitalize="characters"
            autoCorrect={false}
            maxLength={9}
            style={styles.codeInput}
            autoFocus={!prefilled}
          />
          {asking === 'none' && (
            <Notice tone="error">
              No computer is waiting with that code. Check it against the terminal, or run `agentping login` again.
            </Notice>
          )}
          {asking && asking !== 'none' && (
            <View style={[styles.asking, { borderColor: c.border }]}>
              <Text style={[styles.askingTitle, { color: c.text }]}>
                {PLATFORMS[asking.platform] ?? 'Computer'}
                {asking.hostname ? ` calling itself “${asking.hostname}”` : ''}
              </Text>
              <Text style={[styles.body, { color: c.secondary }]}>
                Asked {ago(asking.age_s)}
                {asking.requested_from ? ` from ${asking.requested_from}` : ''}. The name is whatever that computer
                says it is.
              </Text>
            </View>
          )}
          <Field
            label="Computer name (optional)"
            value={name}
            onChangeText={setName}
            placeholder="Uses the computer's hostname"
            autoCorrect={false}
            maxLength={64}
            returnKeyType="done"
            onSubmitEditing={() => complete && !busy && approve()}
          />
          <Button title="Approve" onPress={approve} disabled={!complete || asking === 'none'} loading={busy} />
          {error && <Notice tone="error">{error}</Notice>}
        </>
      )}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  container: { padding: 20, gap: 16 },
  body: { fontSize: 15, lineHeight: 21 },
  done: { fontSize: 22, fontWeight: '700' },
  asking: { borderWidth: StyleSheet.hairlineWidth, borderRadius: 12, padding: 14, gap: 4 },
  askingTitle: { fontSize: 16, fontWeight: '600' },
  codeInput: { fontSize: 24, letterSpacing: 4, textAlign: 'center', fontVariant: ['tabular-nums'] },
});
