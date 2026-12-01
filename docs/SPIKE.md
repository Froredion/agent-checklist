# Phase 0 spike: session event → Worker → phone

**Removed on 2026-11-20.** The spike's routes (`/v1/receivers`, `/v1/events` with the shared `SPIKE_TOKEN`) and its KV
store are no longer in the Worker; this page is history. The CLI and machine tokens replaced all of it, and `hooks/` was deleted from the repo.

Goal: prove the loop end to end before building real auth, the CLI and billing (see [PLAN.md](PLAN.md)).

```
Claude Code Stop/Notification hook ─┐
Codex notify ───────────────────────┼─► hooks/pingback-notify.sh ─► POST /v1/events ─► Expo Push ─► phone
pingback-notify.sh cmd finished ────┘                          (services/api Worker)      (apps/mobile)
```

Spike shortcuts (all replaced in Phase 1): one shared `SPIKE_TOKEN` instead of per-machine tokens,
receivers stored in KV instead of Supabase, no Durable Object, no desktop receiver, macOS/Linux hook only.

## What's verified locally

- `services/api`: `npm run test:e2e` runs the Worker under `wrangler dev` against a mock Expo Push server
  and checks auth, receiver registration, input validation, notification text, dedupe, and pruning of
  `DeviceNotRegistered` tokens.
- `hooks/pingback-notify.sh`: tested against a recording server for a Claude Stop (duration taken from the
  transcript), a re-entrant Stop (skipped), a Notification, a Codex `agent-turn-complete`, a non-turn Codex
  event (skipped) and a plain command.
- `hooks/install.sh`: run twice against a throwaway `$HOME`; it keeps existing hooks and settings and doesn't
  duplicate its own entries.
- `apps/mobile`: type-checks and passes `expo-doctor`. **Not yet run on a device.**
- **Deployed** to https://pingback-api.ericksontalaue.workers.dev (Superbullet Studios account). `/health` is up,
  requests without the token get 401, and an event to a fake push token went through the real Expo Push API,
  came back `DeviceNotRegistered`, and the receiver was pruned.
- KV listings are eventually consistent: a newly registered phone can take up to ~60s before events reach it.
  That's acceptable for the spike; Phase 1 moves receivers to Postgres + the Durable Object.

- Email: the Worker also sends each alert through Cloudflare Email Service from `alerts@agent-ping.com` (domain
  onboarded; bounce MX, SPF and `p=reject` DMARC records are live) to one address in the `ALERT_EMAIL` secret. With
  the secret unset it sends no email. Phase 1 replaces this with the user's verified email channels.

Step 1 below is done. The token is in the Worker secret and in `apps/mobile/.env` (gitignored).

## Run it for real

### 1. Deploy the Worker
```bash
cd services/api
npm install
npx wrangler login
npx wrangler kv namespace create RECEIVERS     # paste the id into wrangler.toml
openssl rand -hex 32                           # copy this; it is your SPIKE_TOKEN
npx wrangler secret put SPIKE_TOKEN
npx wrangler deploy                            # note the https://pingback-api.<you>.workers.dev URL
```

### 2. Put the app on your phone
Push needs a physical device and a development build. Expo Go isn't enough.
```bash
cd apps/mobile
cp .env.example .env                           # fill in the Worker URL and SPIKE_TOKEN
npx eas-cli@latest login
npx eas-cli@latest init                        # adds the EAS projectId push tokens need
npx eas-cli@latest build --profile development --platform ios      # or android
npx expo start --dev-client
```
- **iOS:** needs a paid Apple Developer account. Register your phone (`eas device:create`) before building, and
  say yes when EAS offers to generate an APNs key.
- **Android:** needs FCM v1 credentials uploaded to EAS (`eas credentials`).

Open the app, allow notifications, tap **Register this device**.

### 3. Hook up your machine
```bash
PINGBACK_URL=https://pingback-api.<you>.workers.dev PINGBACK_TOKEN=<SPIKE_TOKEN> ./hooks/install.sh
```
This writes `~/.config/pingback/config` (mode 600), adds Stop + Notification hooks to `~/.claude/settings.json`,
sets `notify` in `~/.codex/config.toml`, and sends a test notification. Backups are saved as `*.pingback.bak`.
Optional config: `PINGBACK_MACHINE="Work MacBook"`, `PINGBACK_MIN_DURATION=30`, `PINGBACK_SESSION_LABEL=off`
(don't send the session title or first prompt), `PINGBACK_DEBUG=1`
(logs each send to `~/.config/pingback/hook.log`).

Quick manual test:
```bash
curl -X POST https://pingback-api.<you>.workers.dev/v1/events \
  -H "authorization: Bearer <SPIKE_TOKEN>" -H 'content-type: application/json' \
  -d '{"tool":"claude","type":"finished","machine":"MacBook","project":"demo","duration_s":125}'
```

## Things the spike should answer
- Event → phone latency (target < 2s p95).
- Whether the Claude `Stop` hook fires reliably across a day of real use, including in SDK/headless sessions
  (they only load user-level hooks if their setting sources include `user`).
- Whether Codex's `notify` payload has a usable session id for dedupe, and how noisy per-turn alerts feel.
- What the minimum-duration default should be.
