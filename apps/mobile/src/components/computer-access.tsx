// Settings → "Control of this computer", in the desktop app only (docs/PLAN.md §3a). Sessions started from the phone
// use computer use, and what that may do here is set at the computer: macOS grants Accessibility and Screen Recording
// in System Settings, and Windows asks through UAC before agentping runs as administrator. The phone has no part in
// it, so neither does this screen on a phone.
import { useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { StyleSheet, Switch, Text, View } from 'react-native';

import { Notice, Row, Section } from '@/components/ui';
import {
  askNative,
  computerAccess,
  inDesktopApp,
  openPrivacySettings,
  setRemotePrompts,
  setRunAsAdmin,
  type ComputerAccess,
} from '@/lib/desktop';
import { useColors } from '@/lib/theme';

const ADMIN_WARNING =
  'Sessions you start from your phone will run as administrator on this PC, so they can use installers, Task ' +
  'Manager and admin windows. Anyone who can sign in to your Agent Checklist account could run prompts here with admin ' +
  'rights. Windows will ask you to confirm.';

export function ComputerAccessSection() {
  if (!inDesktopApp) return null;
  return <AccessSection />;
}

function AccessSection() {
  const c = useColors();
  const [access, setAccess] = useState<ComputerAccess | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<string | null>(null);

  const refresh = useCallback(async (request = false) => {
    try {
      const a = await computerAccess(request);
      setAccess(a);
      setError(a.error ?? null);
    } catch (e) {
      setError(String(e));
    }
  }, []);

  // Granting happens in System Settings, so look again every few seconds while this screen is open.
  useFocusEffect(
    useCallback(() => {
      refresh();
      const t = setInterval(() => refresh(), 4000);
      return () => clearInterval(t);
    }, [refresh])
  );

  async function grant(pane: 'accessibility' | 'screen_recording') {
    // The first ask puts agentping in the list (macOS shows its own prompt too); then the list itself.
    await refresh(true);
    await openPrivacySettings(pane).catch((e) => setError(String(e)));
  }

  async function toggleAdmin(on: boolean) {
    if (on && !(await askNative('Run as administrator?', ADMIN_WARNING, 'Continue'))) return;
    setBusy(true);
    try {
      await setRunAsAdmin(on);
      setError(null);
    } catch (e) {
      setError(String(e));
    }
    await refresh();
    setBusy(false);
  }

  // Remote prompts: on or off, and the folders sessions may start in. agentping prints a warning (a line starting
  // with "!") when Claude Code hasn't been told to trust a folder; that one is worth showing.
  async function remote(action: 'on' | 'off' | 'add' | 'remove', folder?: string) {
    setBusy(true);
    try {
      const out = await setRemotePrompts(action, folder);
      const warning = out
        .split('\n')
        .filter((l, i, all) => l.startsWith('!') || (i > 0 && all[i - 1].startsWith('!') && l.startsWith('  ')))
        .map((l) => l.replace(/^[! ]+/, ''))
        .join(' ');
      setNote(warning || null);
      setError(null);
    } catch (e) {
      setError(String(e));
    }
    await refresh();
    setBusy(false);
  }

  async function toggleRemote(on: boolean) {
    await remote(on ? 'on' : 'off'); // the app asks first (lib.rs)
  }

  async function addFolder() {
    await remote('add'); // the app shows the folder picker (lib.rs)
  }

  async function removeFolder(folder: string) {
    if (await askNative('Remove this folder?', `Your phone won't be able to start sessions in ${folder}.`, 'Remove')) {
      await remote('remove', folder);
    }
  }

  const mac = access?.platform === 'darwin';
  const windows = access?.platform === 'windows';
  const state = (v?: boolean) => (v == null ? 'Checking…' : v ? 'On' : 'Off: click to turn on for agentping');

  return (
    <Section title="Control of this computer">
      <View style={styles.intro}>
        <Text style={[styles.introText, { color: c.secondary }]}>
          {mac
            ? 'Sessions you start from your phone can see the screen and use the mouse and keyboard here once agentping has these. Only you, at this Mac, can turn them on.'
            : windows
              ? 'Sessions you start from your phone use the mouse and keyboard here. Windows keeps them out of admin windows unless agentping runs as administrator, which only you, at this PC, can turn on.'
              : 'Checking what sessions from your phone can do here…'}
        </Text>
      </View>
      <View style={styles.option}>
        <View style={styles.switchText}>
          <Text style={[styles.optionLabel, { color: c.text }]}>Start sessions from your phone</Text>
          <Text style={[styles.switchDetail, { color: c.secondary }]}>
            {access == null
              ? 'Checking…'
              : access.remote_prompts
                ? 'On, in the folders below, with Remote Control'
                : 'Off. Only you, at this computer, can turn it on'}
          </Text>
        </View>
        <Switch
          value={access?.remote_prompts ?? false}
          disabled={busy || access == null}
          onValueChange={toggleRemote}
          trackColor={{ true: c.tint }}
          accessibilityLabel="Start sessions from your phone"
        />
      </View>
      {access?.remote_prompts && (
        <>
          {(access.remote_folders ?? []).map((f) => (
            <Row key={f} title={folderName(f)} detail={f} onPress={() => removeFolder(f)} accessibilityHint="Remove this folder" />
          ))}
          <Row
            title="Add a folder…"
            detail={access.remote_folders?.length ? undefined : 'Sessions start only in folders you add here'}
            accent
            onPress={busy ? undefined : addFolder}
          />
        </>
      )}
      {note && <Notice>{note}</Notice>}
      {mac && (
        <>
          <Row
            title="Accessibility (mouse and keyboard)"
            detail={state(access.accessibility)}
            onPress={access.accessibility === false ? () => grant('accessibility') : undefined}
          />
          <Row
            title="Screen Recording (seeing the screen)"
            detail={state(access.screen_recording)}
            onPress={access.screen_recording === false ? () => grant('screen_recording') : undefined}
            last={!error}
          />
        </>
      )}
      {windows && (
        <View style={styles.option}>
          <View style={styles.switchText}>
            <Text style={[styles.optionLabel, { color: c.text }]}>Run as administrator</Text>
            <Text style={[styles.switchDetail, { color: c.secondary }]}>
              {access.can_run_as_admin === false
                ? "This Windows account isn't an administrator"
                : access.run_as_admin
                  ? 'Sessions from your phone can use admin windows'
                  : 'Off. Windows will ask you to confirm'}
            </Text>
          </View>
          <Switch
            value={access.run_as_admin ?? false}
            disabled={busy || access.can_run_as_admin === false}
            onValueChange={toggleAdmin}
            trackColor={{ true: c.tint }}
            accessibilityLabel="Run as administrator"
          />
        </View>
      )}
      {error && <Notice tone="error">{error}</Notice>}
    </Section>
  );
}

function folderName(path: string): string {
  const parts = path.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

const styles = StyleSheet.create({
  intro: { paddingHorizontal: 16, paddingVertical: 12, gap: 6 },
  introText: { fontSize: 13 },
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
});
