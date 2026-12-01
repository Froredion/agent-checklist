import { Redirect, useLocalSearchParams } from 'expo-router';

import { formatUserCode, setPendingApproval } from '@/lib/pending-approval';

/**
 * https://agent-ping.com/activate?code=… when the app is installed: the QR `agentping login` draws, opened by the phone's
 * camera. The alerts list opens Approve from here, so Approve has a screen to go back to, and a signed-out user gets
 * there after signing in. Without the app the same link is the page in apps/web/public/activate.html.
 */
export default function Activate() {
  const { code } = useLocalSearchParams<{ code?: string }>();
  if (typeof code === 'string' && code) setPendingApproval(formatUserCode(code));
  return <Redirect href="/" />;
}
