// Expo push (docs/PLAN.md §4.4). One request carries a message per device; Expo answers with one ticket per message,
// in order, and DeviceNotRegistered means the app was uninstalled or the token rotated. Expo being down, rate
// limiting or unreachable is worth a retry; everything else isn't.

export interface PushMessage {
  to: string;
  title?: string;
  body?: string;
  data?: Record<string, unknown>;
  silent?: boolean;                              // no banner or sound: wakes the app in the background to run its task
}

export interface PushOutcome {
  delivered: number;
  dead: string[];                                // tokens to stop sending to
  rejected: string[];                            // per-message errors from Expo, such as InvalidCredentials
  retry: string[];                               // tokens worth trying again later: Expo was down or rate limited
  error?: { status: number; detail: string };    // the whole request failed
}

export async function sendExpoPush(url: string, messages: PushMessage[]): Promise<PushOutcome> {
  if (messages.length === 0) return { delivered: 0, dead: [], rejected: [], retry: [] };
  const all = messages.map((m) => m.to);
  let res: Response;
  try {
    res = await fetch(url, {
    method: "POST",
    headers: { "content-type": "application/json", accept: "application/json" },
      body: JSON.stringify(messages.map(({ silent, ...m }) => silent
        // iOS only delivers a background push without title, body and sound, at normal priority.
        ? { to: m.to, data: m.data, _contentAvailable: true, priority: "normal" }
        // Agent Checklist's own sound: iOS plays the default sound when the app predates the file, and Android takes the
        // sound from the "alerts" channel (an app that predates it falls back to Expo's "Miscellaneous" channel).
        : { ...m, sound: "agentping.wav", priority: "high", channelId: "alerts" })),
    });
  } catch (err) {
    return { delivered: 0, dead: [], rejected: [], retry: all, error: { status: 0, detail: String(err) } };
  }
  if (!res.ok) {
    const transient = res.status >= 500 || res.status === 429;
    return { delivered: 0, dead: [], rejected: [], retry: transient ? all : [],
             error: { status: res.status, detail: await res.text() } };
  }

  const { data: tickets = [] } = (await res.json()) as {
    data?: { status: string; message?: string; details?: { error?: string } }[];
  };
  return {
    delivered: tickets.filter((t) => t.status === "ok").length,
    dead: tickets.flatMap((t, i) => (t.details?.error === "DeviceNotRegistered" ? [messages[i].to] : [])),
    rejected: tickets.filter((t) => t.status !== "ok").map((t) => t.details?.error ?? t.message ?? "unknown"),
    retry: tickets.flatMap((t, i) => (t.details?.error === "MessageRateExceeded" ? [messages[i].to] : [])),
  };
}
