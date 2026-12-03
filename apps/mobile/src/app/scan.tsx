import { CameraView, useCameraPermissions } from 'expo-camera';
import { useRouter } from 'expo-router';
import { useRef, useState } from 'react';
import { Linking, ScrollView, StyleSheet, Text, View } from 'react-native';

import { Button, Notice } from '@/components/ui';
import { codeFromQr } from '@/lib/pending-approval';
import { useColors } from '@/lib/theme';

/** Scan the QR `agentping login` draws, for people who look for a scanner in the app rather than using the camera. */
export default function Scan() {
  const c = useColors();
  const router = useRouter();
  const [permission, requestPermission] = useCameraPermissions();
  const [wrongCode, setWrongCode] = useState(false);
  // The camera reports the same code many times a second, and this must act on it once.
  const done = useRef(false);

  const onScanned = ({ data }: { data: string }) => {
    if (done.current) return;
    const code = codeFromQr(data);
    if (!code) {
      setWrongCode(true);
      return;
    }
    done.current = true;
    router.replace({ pathname: '/approve', params: { code } });
  };

  if (!permission) return <View style={[styles.page, { backgroundColor: c.background }]} />;

  if (!permission.granted) {
    return (
      <ScrollView
        style={{ backgroundColor: c.background }}
        contentInsetAdjustmentBehavior="automatic"
        contentContainerStyle={styles.below}>
        <Text style={[styles.body, { color: c.secondary }]}>
          Agent Checklist uses the camera only to read the QR code your computer shows. You can also enter the code by hand.
        </Text>
        {permission.canAskAgain ? (
          <Button title="Allow the camera" onPress={requestPermission} />
        ) : (
          <Button title="Open Settings" onPress={() => Linking.openSettings()} />
        )}
        <Button title="Enter the code instead" variant="plain" onPress={() => router.replace('/approve')} />
      </ScrollView>
    );
  }

  return (
    <ScrollView style={{ backgroundColor: c.background }} contentInsetAdjustmentBehavior="automatic">
      <CameraView
        style={styles.camera}
        facing="back"
        barcodeScannerSettings={{ barcodeTypes: ['qr'] }}
        onBarcodeScanned={onScanned}
      />
      <View style={styles.below}>
        {wrongCode ? (
          <Notice tone="error">That isn’t an Agent Checklist code. Point the camera at the one in your terminal.</Notice>
        ) : (
          <Text style={[styles.body, { color: c.secondary }]}>
            Point the camera at the QR code in your terminal. To get one, run the install command, or `agentping login` if
            it’s already installed.
          </Text>
        )}
        <Button title="Enter the code instead" variant="plain" onPress={() => router.replace('/approve')} />
      </View>
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  page: { flex: 1 },
  camera: { width: '100%', aspectRatio: 1 },
  below: { padding: 20, gap: 16 },
  body: { fontSize: 15, lineHeight: 21 },
});
