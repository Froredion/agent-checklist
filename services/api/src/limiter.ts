// IpLimiter: one Durable Object per IP address, for the routes anyone can call without signing in. Cloudflare's rate
// limit binding can't do this job: each instance counts for itself and they sync in the background, so a limit of 10 a
// minute let through 60 of 60 requests, and 409 in 23 seconds under load (docs/PLAN.md §8). An object handles its
// requests one at a time, so its count is exact. If it can't be reached the request fails rather than going uncounted.

import { DurableObject } from "cloudflare:workers";

const WINDOW_MS = 60_000;

export type LimitedRoute = "device_code" | "pair_preview";

export interface LimiterEnv {
  IP_LIMITER: DurableObjectNamespace<IpLimiter>;
}

export class IpLimiter extends DurableObject {
  // Counts a request against the last minute's for this route. Refused ones don't count, so requests are let through
  // again as soon as the oldest ages out.
  async admit(route: LimitedRoute, limit: number): Promise<boolean> {
    const now = Date.now();
    const recent = ((await this.ctx.storage.get<number[]>(route)) ?? []).filter((t) => t > now - WINDOW_MS);
    if (recent.length >= limit) return false;
    await this.ctx.storage.put(route, [...recent, now]);
    await this.ctx.storage.setAlarm(now + WINDOW_MS);
    return true;
  }

  // Runs a minute after the last counted request, when nothing left in here matters, so an address we saw once
  // doesn't keep storage forever.
  async alarm(): Promise<void> {
    await this.ctx.storage.deleteAll();
  }
}

export async function withinLimit(req: Request, env: LimiterEnv, route: LimitedRoute, limit: number): Promise<boolean> {
  const key = limiterKey(req.headers.get("cf-connecting-ip") ?? "unknown");
  return env.IP_LIMITER.get(env.IP_LIMITER.idFromName(key)).admit(route, limit);
}

// One IPv6 network counts as one address: a single customer usually holds a whole /64, so counting each address would
// let them step around the limit. An address with a dot in it carries an IPv4 one, which is the part that identifies them.
export function limiterKey(ip: string): string {
  if (!ip.includes(":") || ip.includes(".")) return ip;
  const [head, tail = ""] = ip.toLowerCase().split("::");
  const before = head ? head.split(":") : [];
  const after = tail ? tail.split(":") : [];
  const zeros = Array<string>(Math.max(0, 8 - before.length - after.length)).fill("0");
  return [...before, ...zeros, ...after].slice(0, 4).map((g) => g.replace(/^0+(?=.)/, "")).join(":") + "::/64";
}
