import { useEffect, useState } from 'react';
import { Image, KeyboardAvoidingView, Platform, ScrollView, StyleSheet, Text, View } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';

import { Button, Field, Notice } from '@/components/ui';
import { supabase } from '@/lib/supabase';
import { useColors } from '@/lib/theme';
import { knownError } from '@/lib/errors';

const RESEND_SECONDS = 60;

// App Review can't read emailed codes, so this one account signs in with a password typed in the code field
// (given to Apple in the review notes). No code is emailed to it.
const REVIEW_EMAIL = 'review@agent-ping.com';

export default function SignIn() {
  const c = useColors();
  const insets = useSafeAreaInsets();
  const [step, setStep] = useState<'email' | 'code'>('email');
  const [email, setEmail] = useState('');
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [cooldown, setCooldown] = useState(0);

  useEffect(() => {
    if (cooldown <= 0) return;
    const t = setTimeout(() => setCooldown((s) => s - 1), 1000);
    return () => clearTimeout(t);
  }, [cooldown]);

  const trimmedEmail = email.trim().toLowerCase();
  const validEmail = /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmedEmail);
  const isReview = trimmedEmail === REVIEW_EMAIL;
  const cleanCode = isReview ? code.trim() : code.replace(/\D/g, '');

  async function sendCode() {
    if (trimmedEmail === REVIEW_EMAIL) {
      setStep('code');
      setCode('');
      return;
    }
    setBusy(true);
    setError(null);
    const { error: err } = await supabase.auth.signInWithOtp({
      email: trimmedEmail,
      options: { shouldCreateUser: true },
    });
    setBusy(false);
    if (err) {
      setError(knownError(err.message) ?? err.message);
      return;
    }
    setStep('code');
    setCode('');
    setCooldown(RESEND_SECONDS);
  }

  async function verify() {
    setBusy(true);
    setError(null);
    const { error: err } = isReview
      ? await supabase.auth.signInWithPassword({ email: trimmedEmail, password: cleanCode })
      : await supabase.auth.verifyOtp({ email: trimmedEmail, token: cleanCode, type: 'email' });
    setBusy(false);
    // On success onAuthStateChange flips the session and the router leaves this screen.
    if (err) {
      setError(knownError(err.message) ??
        (err.message.includes('expired') || err.message.includes('invalid') ? 'That code is wrong or has expired.' : err.message));
    }
  }

  return (
    <KeyboardAvoidingView style={{ flex: 1, backgroundColor: c.background }} behavior={Platform.OS === 'ios' ? 'padding' : undefined}>
      <ScrollView
        keyboardShouldPersistTaps="handled"
        contentContainerStyle={[styles.container, { paddingTop: insets.top + 64, paddingBottom: insets.bottom + 24 }]}>
        <View style={styles.hero}>
          <Image source={require('../../assets/ios-light.png')} style={styles.logo} accessibilityIgnoresInvertColors />
          <Text style={[styles.title, { color: c.text }]}>Agent Checklist</Text>
          <Text style={[styles.subtitle, { color: c.secondary }]}>
            Get a ping when a Claude Code, Codex, Gemini CLI, opencode or Cursor session on your computer finishes, needs you, or fails.
          </Text>
        </View>

        {step === 'email' ? (
          <View style={styles.form}>
            <Field
              label="Email"
              value={email}
              onChangeText={setEmail}
              placeholder="you@example.com"
              autoCapitalize="none"
              autoCorrect={false}
              autoComplete="email"
              keyboardType="email-address"
              textContentType="emailAddress"
              returnKeyType="send"
              onSubmitEditing={() => validEmail && !busy && sendCode()}
              autoFocus
            />
            <Button title="Email me a code" onPress={sendCode} disabled={!validEmail} loading={busy} />
          </View>
        ) : (
          <View style={styles.form}>
            <Text style={[styles.sent, { color: c.secondary }]}>
              {isReview ? 'Enter the review password for ' : 'We sent a code to '}
              <Text style={{ color: c.text, fontWeight: '600' }}>{trimmedEmail}</Text>.
            </Text>
            <Field
              label={isReview ? 'Password' : 'Code'}
              value={code}
              onChangeText={setCode}
              placeholder={isReview ? '' : '123456'}
              keyboardType={isReview ? 'default' : 'number-pad'}
              autoComplete={isReview ? 'password' : 'one-time-code'}
              textContentType={isReview ? 'password' : 'oneTimeCode'}
              secureTextEntry={isReview}
              autoCapitalize="none"
              maxLength={isReview ? 72 : 10}
              returnKeyType="done"
              onSubmitEditing={() => cleanCode.length >= 6 && !busy && verify()}
              style={isReview ? undefined : styles.codeInput}
              autoFocus
            />
            <Button title="Sign in" onPress={verify} disabled={cleanCode.length < 6} loading={busy} />
            {!isReview && (
              <Button
                title={cooldown > 0 ? `Resend code in ${cooldown}s` : 'Resend code'}
                variant="plain"
                onPress={sendCode}
                disabled={cooldown > 0 || busy}
              />
            )}
            <Button
              title="Use a different email"
              variant="plain"
              onPress={() => {
                setStep('email');
                setError(null);
              }}
            />
          </View>
        )}

        {error && <Notice tone="error">{error}</Notice>}
      </ScrollView>
    </KeyboardAvoidingView>
  );
}

const styles = StyleSheet.create({
  container: { paddingHorizontal: 24, gap: 28, flexGrow: 1 },
  hero: { alignItems: 'center', gap: 10 },
  logo: { width: 76, height: 76, borderRadius: 18 },
  title: { fontSize: 32, fontWeight: '700' },
  subtitle: { fontSize: 16, lineHeight: 22, textAlign: 'center' },
  form: { gap: 14 },
  sent: { fontSize: 15, lineHeight: 21 },
  codeInput: { fontSize: 24, letterSpacing: 6, textAlign: 'center', fontVariant: ['tabular-nums'] },
});
