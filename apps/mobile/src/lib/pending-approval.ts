/** "abcd1234" / "ABCD-1234" -> "ABCD-1234". */
export function formatUserCode(input: string): string {
  const raw = input.toUpperCase().replace(/[^A-Z0-9]/g, '').slice(0, 8);
  return raw.length > 4 ? `${raw.slice(0, 4)}-${raw.slice(4)}` : raw;
}

/** The code in a QR from `agentping login`, or null for any other QR: the scanner opens nothing else. */
export function codeFromQr(data: string): string | null {
  const match = /^https:\/\/agent-ping\.com\/activate\?code=([A-Za-z0-9]{4}-[A-Za-z0-9]{4})$/.exec(data.trim());
  return match ? formatUserCode(match[1]) : null;
}

// A code from a scanned link, waiting for the alerts list to open Approve. It lives here rather than in the route so it
// outlasts sign-in: someone signed out who scans the QR still lands on Approve afterwards.
let pending: string | null = null;

export function setPendingApproval(code: string): void {
  pending = code;
}

export function takePendingApproval(): string | null {
  const code = pending;
  pending = null;
  return code;
}
