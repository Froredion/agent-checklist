/** Turns the raw errors fetch, Supabase and Android/iOS produce into something a person can act on. A raw message
 * like `java.net.UnknownHostException: Unable to resolve host "…supabase.co"` only means "you're offline". */

const KINDS: { test: RegExp; text: string }[] = [
  {
    // fetch on Android (UnknownHost, ConnectException, SocketTimeout), iOS ("Network request failed", NSURLError),
    // and supabase-js's own wrapper for both.
    test: /fetch failed|network request failed|failed to fetch|unknownhost|unable to resolve host|no address associated|connectexception|failed to connect|sockettimeout|timed? ?out|econn|enotfound|nsurlerrordomain|internet connection appears to be offline|AuthRetryableFetchError/i,
    text: 'No internet connection. Check Wi-Fi or mobile data, then try again.',
  },
  {
    test: /rate limit|too many requests|\b429\b|you can only request this after|over_email_send_rate_limit/i,
    text: 'Too many tries. Wait a minute, then try again.',
  },
  {
    test: /jwt expired|invalid jwt|refresh token|session (not found|missing)|session_ended|not_authenticated/i,
    text: 'You were signed out. Sign in again.',
  },
  {
    test: /\b5\d\d\b|internal server error|service unavailable|bad gateway|upstream/i,
    text: 'Agent Checklist is having trouble right now. Try again in a minute.',
  },
];

/** The friendly text for a known kind of error, or null. */
export function knownError(message: string): string | null {
  return KINDS.find((k) => k.test.test(message))?.text ?? null;
}

/** "Couldn't load alerts. No internet connection…" for a known error, else "Couldn't load alerts: <message>". */
export function errorText(action: string, message: string): string {
  const known = knownError(message);
  return known ? `${action}. ${known}` : `${action}: ${message}`;
}
