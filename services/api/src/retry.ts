// Delivery retries (docs/PLAN.md §8). Alerts are sent straight away; a channel whose send failed (Email Service or
// Expo down, Expo rate limiting) goes on the `pingback-deliver-retry` queue and is tried again with backoff: 30s,
// 2m, 8m, 32m, then an hour. Each try is a new message holding only the channels still failing, so a channel that
// got the alert never gets it twice. An alert the user handled meanwhile isn't retried.

import type { Channel, Delivery, MachineEnv } from "./machine";
import { deliver } from "./machine";
import { rpc } from "./supabase";

export interface RetryEnv {
  RETRY?: Queue<Retry>;
  RETRY_DELAY_S?: string;                        // the first delay; tests shorten it
}

export interface Retry { delivery: Delivery; attempt: number }

const MAX_ATTEMPTS = 5;

// Queues the delivery's channels for another try; returns how many were queued.
export async function retryLater(env: RetryEnv, delivery: Delivery, attempt: number): Promise<number> {
  if (!env.RETRY || attempt > MAX_ATTEMPTS) {
    if (delivery.channels.length) console.error("delivery gave up", delivery.event_id, kinds(delivery.channels));
    return 0;
  }
  const first = Number(env.RETRY_DELAY_S) > 0 ? Number(env.RETRY_DELAY_S) : 30;
  await env.RETRY.send({ delivery, attempt }, { delaySeconds: Math.min(first * 4 ** (attempt - 1), 3600) });
  return delivery.channels.length;
}

export async function handleRetries(batch: MessageBatch<Retry>, env: MachineEnv): Promise<void> {
  const open = new Set(await rpc<string[]>(env, "unresolved_events",
    { p_ids: batch.messages.map((m) => m.body.delivery.event_id) }));
  for (const msg of batch.messages) {
    const { delivery, attempt } = msg.body;
    if (open.has(delivery.event_id)) {
      const { failed } = await deliver(env, delivery);
      await retryLater(env, { ...delivery, channels: failed }, attempt + 1);
    }
    msg.ack();
  }
}

function kinds(channels: Channel[]): string {
  return channels.map((c) => c.kind).join(", ");
}
