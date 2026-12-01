// UserHub: one Durable Object per user (docs/PLAN.md §2, §8). It rate limits alerts per machine and per user, and
// holds alerts for rules.hold_s (0 by default) before sending them, so one the user resolves at the keyboard
// meanwhile never goes out (§3). It also holds the user's live update sockets (src/live.ts, §8).

import { DurableObject } from "cloudflare:workers";

import { HEARS, LIVE_KINDS, LiveKind } from "./live";
import { claim, deliverOrRetry, Delivery, MachineEnv } from "./machine";

/** Kept on each socket, so it survives the hub hibernating between messages. */
interface LiveSocket { kind: "app" | "machine"; id: string; machine?: string; relayedAt: number }

// A client tells the others what it changed (it wrote straight to the database) at most this often; more is dropped.
const RELAY_EVERY_MS = 1000;

interface Held { delivery: Delivery; due: number }

// Fair use (§8, §10): enough for anyone running sessions by hand, low enough that a script stuck in a loop can't
// flood an inbox or a phone.
const PER_MACHINE_H = 120;
const PER_USER_H = 600;
const HOUR = 3600_000;

export class UserHub extends DurableObject<MachineEnv> {
  constructor(ctx: DurableObjectState, env: MachineEnv) {
    super(ctx, env);
    // Clients ping to keep their connection (and the networks between) open. Answered without waking the hub, so an idle
    // socket costs nothing.
    ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair("ping", "pong"));
  }

  // A live update socket, already authenticated by the Worker (src/live.ts), which sets the x-live-* headers itself.
  async fetch(req: Request): Promise<Response> {
    const kind = req.headers.get("x-live-kind") === "machine" ? "machine" : "app";
    const { 0: client, 1: server } = new WebSocketPair();
    const id = crypto.randomUUID();
    this.ctx.acceptWebSocket(server, [kind]);
    const machine = kind === "machine" ? req.headers.get("x-live-machine") ?? undefined : undefined;
    server.serializeAttachment({ kind, id, machine, relayedAt: 0 } satisfies LiveSocket);
    server.send(JSON.stringify({ type: "hello", id }));
    const headers = new Headers();
    const protocol = req.headers.get("x-live-protocol");
    if (protocol) headers.set("sec-websocket-protocol", protocol);
    return new Response(null, { status: 101, webSocket: client, headers });
  }

  /** Tells every connected client that hears of one of `what`, except the one that made the change: an app's socket
   * id, or a computer's token hash (it knows what it just sent). */
  async changed(what: LiveKind[], except: string | null = null, exceptMachine: string | null = null): Promise<number> {
    let told = 0;
    for (const ws of this.ctx.getWebSockets()) {
      const s = ws.deserializeAttachment() as LiveSocket | null;
      if (!s || s.id === except || (exceptMachine && s.machine === exceptMachine)) continue;
      const heard = what.filter((k) => HEARS[s.kind].includes(k));
      if (heard.length === 0) continue;
      try {
        ws.send(JSON.stringify({ type: "changed", what: heard }));
        told++;
      } catch {
        // Closed meanwhile; webSocketClose cleans up.
      }
    }
    return told;
  }

  // An app changed something by writing to the database itself, or a computer's watcher changed something only it knows
  // (which sessions are running): tell the user's other clients. A computer can only tell the apps.
  async webSocketMessage(ws: WebSocket, message: string | ArrayBuffer): Promise<void> {
    if (typeof message !== "string" || message.length > 512) return;
    const s = ws.deserializeAttachment() as LiveSocket | null;
    if (!s) return;
    let msg: { type?: unknown; what?: unknown };
    try {
      msg = JSON.parse(message);
    } catch {
      return;
    }
    if (msg.type !== "changed" || !Array.isArray(msg.what)) return;
    const what = LIVE_KINDS.filter((k) => (msg.what as unknown[]).includes(k)
      && (s.kind === "app" || HEARS.app.includes(k)));
    const now = Date.now();
    if (what.length === 0 || now - s.relayedAt < RELAY_EVERY_MS) return;
    ws.serializeAttachment({ ...s, relayedAt: now } satisfies LiveSocket);
    if (s.kind === "machine") {
      for (const other of this.ctx.getWebSockets("app")) {
        try {
          other.send(JSON.stringify({ type: "changed", what }));
        } catch {
          // closed meanwhile
        }
      }
    } else {
      await this.changed(what, s.id);
    }
  }

  async webSocketClose(ws: WebSocket, code: number, reason: string): Promise<void> {
    try {
      ws.close(code === 1005 || code === 1006 ? 1000 : code, reason);
    } catch {
      // already closed
    }
  }

  async webSocketError(ws: WebSocket): Promise<void> {
    try {
      ws.close(1011, "error");
    } catch {
      // already closed
    }
  }

  // Counts an alert against the last hour's for its machine (keyed by its token's hash) and for the user, and says
  // whether it may be sent. Limited alerts don't count, so sending resumes as soon as the hour's oldest ages out.
  async admit(machine: string, limits: { machine?: number; user?: number } = {}): Promise<boolean> {
    const now = Date.now();
    const recent = async (key: string) =>
      ((await this.ctx.storage.get<number[]>(key)) ?? []).filter((t) => t > now - HOUR);
    const [byMachine, byUser] = await Promise.all([recent(`rate:m:${machine}`), recent("rate:user")]);
    if (byMachine.length >= (limits.machine ?? PER_MACHINE_H) || byUser.length >= (limits.user ?? PER_USER_H)) {
      return false;
    }
    await this.ctx.storage.put({ [`rate:m:${machine}`]: [...byMachine, now], "rate:user": [...byUser, now] });
    return true;
  }

  async hold(delivery: Delivery, seconds: number): Promise<void> {
    const due = Date.now() + seconds * 1000;
    await this.ctx.storage.put<Held>(`held:${delivery.event_id}`, { delivery, due });
    const alarm = await this.ctx.storage.getAlarm();
    if (alarm === null || alarm > due) await this.ctx.storage.setAlarm(due);
  }

  // Sends what's due unless it was resolved meanwhile (or, without a seat, the free alerts ran out). A throw makes
  // Cloudflare retry the alarm, so the held items are only deleted once they've been handled.
  async alarm(): Promise<void> {
    const held = await this.ctx.storage.list<Held>({ prefix: "held:" });
    const now = Date.now();
    const due = [...held.values()].filter((h) => h.due <= now);
    if (due.length) {
      for (const d of await claim(this.env, due.map((h) => h.delivery))) {
        await deliverOrRetry(this.env, d);
        await this.ctx.storage.delete(`held:${d.event_id}`);
      }
      await this.ctx.storage.delete(due.map((h) => `held:${h.delivery.event_id}`));
    }
    const next = [...held.values()].filter((h) => h.due > now).reduce((min, h) => Math.min(min, h.due), Infinity);
    if (next !== Infinity) await this.ctx.storage.setAlarm(next);
  }
}
