// Device-code login for the CLI (like `gh auth login`, RFC 8628): the CLI gets a code pair, the human approves the
// short user_code in the browser (approve_device_code, as themselves), and the CLI polls for its machine token.
// Only the token's hash is stored. The CLI makes the token and sends it with every poll, so a poll whose reply was lost
// can be repeated; older clients get one made here. A machine_key (a hash of the computer's hardware id) makes signing
// in again from the same computer reuse its machine.

import { signedInUser } from "./billing";
import { buildPairEmail, EmailEnv, sendEmail } from "./email";
import { LimiterEnv, withinLimit } from "./limiter";
import { sendExpoPush } from "./push";
import { insert, rpc, SupabaseEnv, SupabaseError } from "./supabase";
import { bytea, clean, cleanHostname, json, randomBase62, readJson, sha256 } from "./util";

export interface DeviceEnv extends SupabaseEnv, LimiterEnv {
  APP_URL: string;
  EXPO_PUSH_URL: string;
}

const PER_IP_PER_MINUTE = 10;
const PLATFORMS = ["darwin", "windows", "linux"];
const CODE_TTL_S = 900;
const POLL_INTERVAL_S = 5;
// No 0/O or 1/I, so the code survives being read aloud or typed from a phone.
const USER_CODE_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";

export const MACHINE_TOKEN_PREFIX = "pb_m_";
const CLIENT_TOKEN = /^pb_m_[0-9A-Za-z]{40,64}$/;

export async function handleDeviceCode(req: Request, env: DeviceEnv): Promise<Response> {
  if (!(await withinLimit(req, env, "device_code", PER_IP_PER_MINUTE))) return json({ error: "slow_down" }, 429);

  const body = (await readJson(req)) ?? {};
  const platform = clean(body.platform, 16);
  if (!PLATFORMS.includes(platform)) return json({ error: "invalid_platform" }, 400);
  const hostname = cleanHostname(body.hostname) || null;
  const from = requestedFrom(req);
  const machineKey = clean(body.machine_key, 128);

  const deviceCode = randomBase62(32);
  const deviceCodeHash = bytea(await sha256(deviceCode));
  // user_code is unique; retry the rare collision.
  for (let attempt = 0; attempt < 3; attempt++) {
    const userCode = newUserCode();
    try {
      await insert(env, "device_codes", {
        device_code_hash: deviceCodeHash, user_code: userCode, hostname, platform, requested_from: from,
        machine_key: machineKey.length >= 16 ? machineKey : null,
        expires_at: new Date(Date.now() + CODE_TTL_S * 1000).toISOString(),
      });
    } catch (err) {
      if (err instanceof SupabaseError && err.status === 409) continue;
      throw err;
    }
    const pairCode = clean(body.pair_code, 16);
    const paired = pairCode ? await redeemPairingCode(env, pairCode, deviceCodeHash, hostname) : null;
    const email = clean(body.email, 254);
    if (!pairCode && email.includes("@")) await askToApprove(env, deviceCodeHash, email, userCode, hostname, from);
    const activate = `${env.APP_URL.replace(/\/$/, "")}/activate`;
    return json({
      device_code: deviceCode,
      user_code: userCode,
      verification_uri: activate,
      verification_uri_complete: `${activate}?code=${userCode}`,
      expires_in: CODE_TTL_S,
      interval: POLL_INTERVAL_S,
      ...(paired ? { paired: true, email: paired.email } : {}),
    });
  }
  return json({ error: "try_again" }, 503);
}

// The app's one-link way to add a computer: a good pairing code approves this device code at once, and the account's
// phones hear about it. A bad one, or any failure here, leaves the device code waiting, so the CLI can still ask for
// approval the usual way.
async function redeemPairingCode(env: DeviceEnv, code: string, deviceCodeHash: string, hostname: string | null)
  : Promise<{ email: string } | null> {
  try {
    const result = await rpc<{ status: string; email?: string; machine_name?: string; tokens?: string[] }>(
      env, "redeem_pairing_code", { p_code: code, p_device_code_hash: deviceCodeHash });
    if (result.status !== "approved") return null;
    const name = result.machine_name ?? hostname ?? "A computer";
    await sendExpoPush(env.EXPO_PUSH_URL, (result.tokens ?? []).map((to) => ({
      to, title: `${name} connected`, body: "Not you? Remove it under Computers in Settings.",
      data: { kind: "connected" },
    }))).catch((err) => console.error("connected push failed", err));
    return { email: result.email ?? "" };
  } catch (err) {
    console.error("pairing failed", err);
    return null;
  }
}

// Which account a pairing link would connect this computer to, so the CLI can ask before spending it. Someone else's
// link would otherwise send this computer's alerts to them. Limited like /v1/device/code, since a guess is a guess, but
// apart from it, so that looking doesn't use up what signing in needs.
export async function handlePairPreview(req: Request, env: DeviceEnv): Promise<Response> {
  if (!(await withinLimit(req, env, "pair_preview", PER_IP_PER_MINUTE))) return json({ error: "slow_down" }, 429);
  const code = clean((await readJson(req))?.pair_code, 16);
  const email = code ? await rpc<string | null>(env, "pairing_code_account", { p_code: code }) : null;
  return email ? json({ email }) : json({ error: "invalid_code" }, 404);
}

// Emails the signed-in user their own pairing link, to open on the computer they're adding.
export async function handlePairEmail(req: Request, env: DeviceEnv & EmailEnv): Promise<Response> {
  const user = await signedInUser(req, env);
  if (!user) return json({ error: "not_signed_in" }, 401);
  const claim = await rpc<{ code: string; email: string } | null>(env, "claim_pairing_email", { p_uid: user.id });
  if (!claim) return json({ error: "slow_down" }, 429);
  const link = `${env.APP_URL.replace(/\/$/, "")}/add#${claim.code}`;
  const sent = await sendEmail(env, claim.email, buildPairEmail(link));
  return sent ? json({ sent: true }) : json({ error: "email_failed" }, 502);
}

export async function handleDeviceToken(req: Request, env: DeviceEnv): Promise<Response> {
  const body = await readJson(req);
  const deviceCode = typeof body?.device_code === "string" ? body.device_code : "";
  if (!deviceCode) return json({ error: "invalid_request" }, 400);

  const token = typeof body?.token === "string" && CLIENT_TOKEN.test(body.token)
    ? body.token : MACHINE_TOKEN_PREFIX + randomBase62(32);
  const result = await rpc<{ status: string; machine_id?: string; machine_name?: string }>(env, "consume_device_code", {
    p_device_code_hash: bytea(await sha256(deviceCode)),
    p_token_hash: bytea(await sha256(token)),
    p_token_prefix: token.slice(0, 12),
  });

  switch (result.status) {
    case "approved":
      return json({ access_token: token, token_type: "bearer", machine_id: result.machine_id,
                    machine_name: result.machine_name });
    case "pending":
      return json({ error: "authorization_pending" }, 400);
    case "denied":
      return json({ error: "access_denied" }, 400);
    default: // expired, or already exchanged for a token
      return json({ error: "expired_token" }, 400);
  }
}

// Roughly where a request came from ("Manila, PH"), for the approve screen: a stranger asking from another country
// shows. Cloudflare's guess from the IP address; null when it has none.
function requestedFrom(req: Request): string | null {
  const cf = (req as { cf?: { city?: unknown; country?: unknown } }).cf;
  const parts = [cf?.city, cf?.country].map((v) => clean(v, 40)).filter(Boolean);
  return parts.length ? parts.join(", ").slice(0, 80) : null;
}

// "Approve a new computer?" on the account's phones; tapping it opens Approve with the code filled in. The title is
// ours and the computer's name is quoted in the body, because whoever asks chooses that name. The reply never says
// whether the email has an account, and a failure here never stops the browser route from working.
async function askToApprove(env: DeviceEnv, deviceCodeHash: string, email: string, userCode: string,
                            hostname: string | null, from: string | null): Promise<void> {
  try {
    const tokens = await rpc<string[]>(env, "device_code_approvers", { p_device_code_hash: deviceCodeHash, p_email: email });
    const who = `${hostname ? `A computer calling itself "${hostname}"` : "A computer"}${from ? ` (${from})` : ""}`;
    await sendExpoPush(env.EXPO_PUSH_URL, (tokens ?? []).map((to) => ({
      to, title: "Approve a new computer?",
      body: `${who} is asking to connect, code ${userCode}. Only approve if you just ran agentping login yourself.`,
      data: { kind: "approve", user_code: userCode, hostname },
    })));
  } catch (err) {
    console.error("approval push failed", err);
  }
}

function newUserCode(): string {
  const chars = [...crypto.getRandomValues(new Uint8Array(8))].map((b) => USER_CODE_ALPHABET[b & 31]);
  return `${chars.slice(0, 4).join("")}-${chars.slice(4).join("")}`;
}
