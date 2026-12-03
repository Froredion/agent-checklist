<div align="center">

<a href="https://agent-checklist.com"><img src="apps/web/public/og.png" alt="Agent Checklist: know what every agent is doing" width="720"></a>

<h1>Agent Checklist</h1>

<p><strong>Start a long task, walk away, and get pinged when your coding agent finishes, fails or needs you.</strong></p>

<p>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache 2.0"></a>
  <a href="https://github.com/Froredion/agent-checklist/actions/workflows/cli-linux.yml"><img src="https://github.com/Froredion/agent-checklist/actions/workflows/cli-linux.yml/badge.svg" alt="CLI on Linux"></a>
  <a href="https://github.com/Froredion/agent-checklist/actions/workflows/cli-windows.yml"><img src="https://github.com/Froredion/agent-checklist/actions/workflows/cli-windows.yml/badge.svg" alt="CLI on Windows"></a>
</p>

<p>
  <a href="https://agent-checklist.com">Website</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#self-hosting">Self-hosting</a> ·
  <a href="docs/PLAN.md">Design doc</a> ·
  <a href="https://agent-checklist.com/support">Support</a>
</p>

</div>

## What is Agent Checklist?

Agent Checklist connects Claude Code, Codex, Gemini CLI, opencode, Cursor and any shell command to your phone, desktop and
inbox. It runs from a single
CLI, needs no changes to how you work, and names the computer, project and session in every alert, so you know which
agent is calling.

| | Alert | When |
|---|---|---|
| ✅ | **Finished** | The turn is over, ready for you to review |
| ⏳ | **Needs you** | A permission prompt, a question or a plan is waiting on you |
| ❌ | **Failed** | A command run through `agentping run` exited non-zero |

<p align="center">
  Watch it: <a href="apps/web/public/video/checklist-landscape.mp4">the checklist</a> ·
  <a href="apps/web/public/video/names-landscape.mp4">session names</a> ·
  <a href="apps/web/public/video/demo-landscape.mp4">alerts</a> (20 s each)
</p>

<p align="center">
  <img src="docs/app-store/screenshots/iphone-6.9/1-alerts.png" alt="The alerts list in the phone app" width="260">
  &nbsp;&nbsp;
  <img src="docs/app-store/screenshots/iphone-6.9/2-detail.png" alt="An alert's detail page in the phone app" width="260">
</p>

## Quick start

**macOS and Linux**

```bash
curl -fsSL https://agent-checklist.com/install.sh | sh
```

**Windows (PowerShell)**

```powershell
irm https://agent-checklist.com/install.ps1 | iex
```

The installer checks the download's checksum, installs `agentping`, asks you to approve the computer with a short code,
adds the hooks and sends a test alert. Run the same command on every computer you use.

It connects every coding agent it finds: Claude Code, Codex, Gemini CLI, opencode, and Cursor (the `cursor-agent` CLI and
the editor's agent). Cursor has no hook for an approval it waits on, so it sends "finished" and "failed" but not "needs
you", and Gemini CLI runs hooks only in folders you've trusted. [The docs](https://docs.agent-checklist.com) list what each
one supports.

To read the script before running it:

```bash
curl -fsSL https://agent-checklist.com/install.sh -o install.sh && less install.sh && sh install.sh
```

Then wrap anything else that takes a while:

```bash
agentping run -- npm run test:e2e
```

> [!NOTE]
> The iPhone and Android apps aren't in the App Store or Google Play yet. Until they are, alerts reach you as desktop
> notifications, in the desktop app, or by email.

## Features

- **Catches what hooks miss.** Hooks are the main signal. A background watcher, `agentping watch`, reads session logs as
  a backup, and the server drops duplicates.
- **Clears itself.** Answer the prompt or send the next message at the computer, and the alert clears from your phone.
- **Never slows your agent.** Hooks write to a local spool and return at once. Alerts queued while you're offline go out
  when you're back.
- **Jumps back to the session.** Alerts link to a Remote Control session by themselves, or to your own viewer, phone app
  or terminal page with `agentping config set session-link "https://viewer.example/s/{session_id}"`. Tools can also pass
  their own link in `AGENTPING_SESSION_LINK`. [How to reply from your phone](https://docs.agent-checklist.com/remote-link).
- **Tells sessions apart.** Alerts name the app and tab ("Claude Code in iTerm, window 1, tab 2"), and you can add a note
  to a session that appears on all its alerts.
- **One revocable token per computer.** Approve a computer from the browser or your phone. Remove it in the app and its
  token stops working.
- **Keeps itself current.** The CLI installs signed releases by itself. Turn that off with
  `agentping config set auto-update off`.
- **Diagnoses itself.** `agentping doctor` checks everything alerts need and says what to fix.

## Where it runs

| | macOS | Windows | Linux |
|---|---|---|---|
| CLI, hooks and watcher | ✅ | ✅ | ✅ |
| Desktop notifications | ✅ | ✅ | ✅ (`notify-send`) |
| Desktop app with a menu bar or tray count | ✅ | ✅ | |

| Tool | How it's connected | Alerts |
|---|---|---|
| Claude Code (terminal and desktop app) | Hooks, added by `agentping install` | Finished, needs you |
| Codex | `notify` and hooks, added by `agentping install` | Finished, needs you (trust the hooks in Codex's `/hooks`) |
| Any shell command | `agentping run -- CMD` | Finished, failed |

| Destination | Notes |
|---|---|
| Phone app (iPhone, Android) | Push, with alert history. Store release pending. |
| Desktop | A local notification, plus the optional desktop app. On macOS and Windows, clicking the notification goes back to the session. |
| Email | Off by default, turned on in the app's Settings. Needs a seat. |

## How it works

```mermaid
flowchart TD
  subgraph computer["Your computer"]
    tools["Claude Code, Codex, Gemini CLI, opencode, Cursor, agentping run"] -->|hooks| cli["agentping<br/>hooks, watcher, local spool"]
    logs["Session logs"] --> cli
    cli --> local["Desktop notification"]
  end

  subgraph cloud["Cloudflare"]
    worker["Worker<br/>HTTP API and delivery"] <--> hub["UserHub Durable Object<br/>rate limits"]
    worker -.->|failed sends| queue["Retry queue"]
  end

  cli -->|machine token| worker
  worker <-->|PostgREST RPCs| db[("Supabase<br/>Auth + Postgres with RLS")]
  worker --> expo["Expo Push"] --> phone["iPhone and Android apps"]
  worker --> email["Cloudflare Email Service"] --> inbox["Inbox"]
  db --> apps["Phone and desktop apps<br/>alert history"]
```

1. A hook fires, or the watcher spots something the hooks missed. The CLI shows a desktop notification and writes the event
   to a local spool, and the tool carries on immediately.
2. A detached `agentping flush` sends the event with the computer's own token.
3. The Worker records the event in Postgres, where plan limits are enforced, and checks rate limits in a per-user Durable
   Object. It then sends push and email, and failed sends retry with backoff through a queue.
4. When you answer at the computer, a resolve event marks the alert handled, and a silent push removes the notification
   from your phone.

The full design, including what each signal can and can't detect, is in [docs/PLAN.md](docs/PLAN.md).

## Privacy and security

**Your code and full conversations don't leave your machine.** An alert carries:

- the computer's name, the project folder's name, the tool and the duration
- the session's title, or the start of your first prompt if it has none
- what the session is waiting on, such as its question or up to 200 characters of the command it wants to run

Common secrets are removed from that text before it's sent, though no filter catches everything. To send neither of the
last two items:

```bash
agentping config set alert-details off
```

Row-level security guards every table. Alerts only go to verified destinations. Release manifests are signed and the
CLI checks them before it updates. More in the [privacy policy](https://agent-checklist.com/privacy).

### Reporting a vulnerability

Please email [support@agent-ping.com](mailto:support@agent-ping.com) instead of opening a public issue.

## Self-hosting

> [!WARNING]
> Self-hosting is possible but not yet a polished path, and nobody has run a full deployment outside agent-checklist.com.
> Expect to edit configuration and to find rough edges. Issues and fixes are welcome.

You'll need accounts with Cloudflare and Supabase, plus a domain onboarded to Cloudflare Email Service if you want email.
[Expo](https://expo.dev) is needed if you build your own phone app. Stripe is optional: without it, the billing routes
answer `503`.

**1. Database.** Create a Supabase project and apply the migrations:

```bash
npx supabase link --project-ref YOUR-PROJECT-REF
```

```bash
npx supabase db push --linked
```

Then set up Auth's SMTP, and paste `supabase/templates/sign_in_code.html` into the Magic link and Confirm signup
templates.

**2. API.** Point the `[vars]` section and the KV namespace ID in `services/api/wrangler.toml` at your own resources, then,
from `services/api`:

```bash
npx wrangler kv namespace create RECEIVERS
```

```bash
npx wrangler queues create pingback-deliver-retry
```

```bash
npx wrangler secret put SUPABASE_SECRET_KEY
```

```bash
npx wrangler secret put UNSUBSCRIBE_SECRET
```

```bash
npx wrangler deploy
```

**3. Web pages.** `agentping login` sends people to `/activate` on the site in `APP_URL`. Set your Supabase project and
Worker URL in `apps/web/public/config.js` and your domain in `apps/web/wrangler.toml`, then run `npx wrangler deploy` from
`apps/web`.

**4. CLI.** Build it, point it at your Worker and turn off auto-update, which installs official builds from agent-ping.com:

```bash
cd cli && go build -o agentping .
```

```bash
AGENTPING_URL=https://your-worker.example.workers.dev ./agentping login
```

```bash
./agentping config set auto-update off
```

```bash
./agentping install
```

**5. Lift the Free plan's limits (optional).** Without a seat, an account gets one computer, one phone, 250 push alerts a
day, no email alerts and 7 days of history. To lift these without setting up Stripe, give each person a free seat in the
Supabase SQL editor. You can do this before they sign up:

```sql
select grant_comp('you@example.com', 'self-hosted');
```

**6. Phone app (optional).** Copy `apps/mobile/.env.example` to `.env`, fill in your Supabase URL and publishable key, and
build under your own EAS project and app ID.

## Development

| Path | What it is | Stack |
|---|---|---|
| [`cli/`](cli) | `agentping`: login, hooks, watcher, spool, self-update | Go |
| [`services/api/`](services/api) | HTTP API, per-user hub, delivery and billing | Cloudflare Workers, TypeScript |
| [`supabase/`](supabase) | Schema, row-level security, RPCs and pgTAP tests | Postgres |
| [`apps/mobile/`](apps/mobile) | iPhone and Android app, and the web build behind the desktop app | Expo |
| [`apps/desktop/`](apps/desktop) | macOS and Windows app | Tauri 2 |
| [`apps/web/`](apps/web) | Landing page, `/activate`, billing, install scripts | Static files on Cloudflare Workers |

Internal names such as the `pingback-api` Worker and the Go module predate the product name. Users never see them.

You'll need Go, Node.js and Docker. The desktop app also needs Rust, and the phone app needs Xcode or the Android SDK.

Start the local database:

```bash
npx supabase start -x realtime,storage-api,imgproxy,studio,edge-runtime,logflare,vector,supavisor,postgres-meta
```

Install the Worker's dependencies, which the API and CLI end-to-end tests both use:

```bash
npm --prefix services/api install
```

Run the tests. None of them send real email or touch your real coding agents' config.

| Test | Command |
|---|---|
| Database (pgTAP) | `npx supabase test db` |
| API against local Supabase | `npm --prefix services/api run test:phase1` |
| CLI units | `cd cli && go test ./...` |
| CLI end to end | `cd cli && node test/e2e.mjs` |
| Gemini CLI and opencode, for real | `cd cli && node test/other-tools.mjs` (stand-in model servers, no accounts needed) |

GitHub Actions also tests the CLI on [Linux](.github/workflows/cli-linux.yml) and
[Windows](.github/workflows/cli-windows.yml), and builds the [Windows desktop app](.github/workflows/desktop-windows.yml).

## Contributing

Bug reports and pull requests are welcome. For anything larger than a small fix:

1. Read the relevant section of [docs/PLAN.md](docs/PLAN.md), which records how the system is designed and why.
2. Open an issue to talk it through.
3. Add schema changes as new files in `supabase/migrations/`. Don't edit existing migrations.
4. Add tests for what you change, and include how you checked it in the pull request.

## License

[Apache License 2.0](LICENSE).
