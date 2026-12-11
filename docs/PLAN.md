# Pingback — System Design Plan

> "Pingback" was the working name, then **Agent Ping** (agent-ping.com, 2026-11-06). Since 2026-12-03 the product is
> **Agent Checklist** (agent-checklist.com; the repo is Froredion/agent-checklist), because the checklist is what people
> use it for. The CLI stays `agentping`. agent-ping.com keeps serving `/dl`, the install scripts, `/.well-known`,
> `/activate`, `/add`, `/open`, `/invite` and `/billing` for installed apps and CLIs, and its other pages redirect.
> Internal names keep "Agent Ping" where something looks them up: the desktop app's bundle (`Agent Ping.app`, Tauri
> `productName`), the notifier's folder, the keychain service, bundle IDs. The `pingback-api` Worker and its queue keep
> the older name; users never see them.

Get told when an AI coding session (Claude Code, Codex, or any long-running command) finishes or needs your input,
by **email** first, then native **iOS / Android apps** with push notifications, then desktop and iMessage.
WhatsApp was dropped on 2026-11-02 (per-message cost and Meta verification for little gain over app push); §4.2 is
kept for reference.

Open source. Hosted version is $6/mo (or $60/yr) to cover infra, with a usable free tier.

---

## 1. Requirements

### Functional
| # | Requirement | Notes |
|---|---|---|
| F1 | **Name machines** | Defaults to hostname. Rename in the app (Settings → Computers), or `agentping login --name "Work VM"`; signing in again keeps a name set in the app. Shown in every message. |
| F2 | **Authentication** | Humans: magic link / OAuth. Machines: scoped, revocable tokens via device-code flow. |
| F3 | **One-liner install** | `curl … \| sh` (macOS/Linux), `irm … \| iex` (Windows). Logs in, registers machine, wires up hooks. |
| F4 | **Billing** | Free: 1 computer, 1 phone, 250 push alerts a day; a $6/seat/mo through Stripe. Organizations buy seats and assign them; a person on their own is an organization of one (§10). |
| F5 | **Notify on session events** | `finished`, `needs_input`, `failed`, with machine name, project, duration and **which session**: its title and a short id, since several sessions often run in one project on one machine. |
| F6 | **Channels, phase 1–2** | Email (Cloudflare Email Service), WhatsApp (Meta Cloud API), iMessage (sent from the user's own Mac). |
| F7 | **Channels, phase 4** | Native apps: iOS + Android (Expo push), macOS + Windows (Tauri), optional `agentping listen` for Linux. |
| F8 | **Landing page + dashboard** | Machines, channels, rules, billing. |

### Non-functional
- **Security:** many tenants, strict isolation (RLS), hashed tokens, minimal payloads, **every destination verified
  before we send to it** (no using us to spam other people).
- **Scale:** ≥10k concurrent users at launch, room to go viral (100k+) without changing the architecture.
- **Latency:** event → WhatsApp/iMessage < 3s p95; email is best effort (usually seconds).
- **Cost:** per-message channels (WhatsApp, email) must stay well inside $6/user/mo; the free tier must be cheap to give away.

### Out of scope
- Controlling the machine remotely from any channel (replying to an alert does nothing). The one exception is §3a:
  starting a new Claude Code session from the app, on a computer that turned it on.
- Streaming session output or transcripts.

---

## 2. Architecture

```
 SOURCE MACHINE                                CLOUDFLARE                                      DESTINATIONS
 ┌──────────────────────────┐                 ┌──────────────────────────────────┐
 │ Claude Code Stop /       │                 │ Worker: api.pingback.dev         │
 │   Notification hook      │──┐              │  POST /v1/events                 │
 │ Codex notify             │  │  HTTPS +     │  /v1/device/*, /v1/channels/*    │
 │ agentping run -- <cmd>  │  ├─ machine ───►│  Stripe + WhatsApp webhooks      │
 │ agentping watch (backup)│  │  token       └──────────────┬───────────────────┘
 └───────────▲──────────────┘──┘                             │
             │                                               ▼
             │ response: "deliver iMessage    ┌──────────────────────────────────┐            ┌───────────────────┐
             │ locally to +63…"               │ Durable Object  (1 per user)     │──Queue───► │ Email Service     │──► inbox
             │                                │  - token→user cache              │  (retries) │ (send_email bind.)│
 ┌───────────┴──────────────┐                 │  - entitlement + quota cache     │            ├───────────────────┤
 │ macOS only: osascript →  │                 │  - rate limit + dedupe + rules   │──Queue───► │ WhatsApp Cloud API│──► WhatsApp
 │ Messages.app → iMessage  │──────────────────────────────────────────────────────────────── ├───────────────────┤
 └──────────────────────────┘                 │  - fan-out to verified channels  │  (phase 4) │ APNs / FCM / WS   │──► apps
                                              └──────────────┬───────────────────┘            └───────────────────┘
                                                             │ (cold path only)
                                                             ▼
                                              ┌──────────────────────────────────┐
                                              │ Supabase: Auth + Postgres (RLS)  │◄── Hyperdrive
                                              └──────────────────────────────────┘

 Cloudflare Pages: landing page + dashboard (React)      R2 (+CDN): install scripts, CLI binaries (later: app updates)
```

### Components
| Component | Tech | Responsibility |
|---|---|---|
| `cli` | Go (single static binary) | login, register, rename, hook install, `run`, `watch`, `doctor`, **local iMessage delivery** |
| `api` | Cloudflare Worker (TypeScript, Hono) | Public HTTP API, auth, channel verification, Stripe + WhatsApp webhooks |
| `UserHub` DO | Durable Object | Per-user hot state, rules, dedupe, quotas, fan-out |
| `deliver` consumers | Cloudflare Queues | Email and WhatsApp sends with retries; disable bouncing / opted-out destinations |
| `web` | React + Vite on Cloudflare Pages | Landing, dashboard, `/activate`, channel verification pages, billing |
| DB | Supabase Postgres | Source of truth: users, machines, channels, subscriptions, usage, events |
| *(phase 4)* `mobile` | Expo (React Native) | Push receiver for iOS/Android. Phase 0 spike already exists in `apps/mobile`. |
| `desktop` | Tauri 2 around `mobile`'s web build | The alerts app on macOS/Windows: history, archive, notes, a menu bar / tray count (§4.4) |

### Is R2 needed?
Only for distribution, later: for now the installers and CLI binaries are static assets of the agent-ping.com Worker
(`/install.sh`, `/install.ps1`, `/dl/`, built by `cli/release.sh`; each file must stay under 25 MiB). R2 takes over
when releases need versions kept side by side, or for Tauri updates.
No user data goes in R2. GitHub Releases works as a fallback mirror.

---

## 3. Detecting "session finished" — and how reliable it is

### Signals
| Source | Mechanism | Events |
|---|---|---|
| Claude Code | `Stop` hook | `finished` (end of each turn) |
| Claude Code | `PermissionRequest` hook | `needs_input` (approval, `AskUserQuestion`, `ExitPlanMode`) |
| Claude Code | `Notification` hook | `needs_input` (other prompts; `permission_prompt` is skipped as a repeat) |
| Codex CLI | `notify = [...]` in `~/.codex/config.toml` | `finished` (`agent-turn-complete` only) |
| Codex CLI | `PermissionRequest` hook in `~/.codex/hooks.json` | `needs_input` (approvals) |
| Any command | `agentping run -- <cmd>` | `finished` / `failed` from the exit code |
| Backup | `agentping watch` (local daemon) | Tails session logs; catches what hooks miss |

### Known gaps
**Claude Code**
- `Stop` is **documented not to fire on a user interrupt** (Esc / Ctrl+C). Usually fine: the user is present.
- There are **reports of `Stop` firing intermittently** in some sessions, and of user-level hooks not firing when
  `claude` is launched from the home directory.
- **SDK / headless sessions** (Agent SDK, orchestrators) only load user-level hooks if their `settingSources`
  include `user`. Many don't, so hooks in `~/.claude/settings.json` are silently skipped there.
- If the process is killed or the machine sleeps, nothing fires.

- **The Claude desktop app runs no `Notification` hook** for its own prompts (checked 2026-11-04: an
  `AskUserQuestion` waited 88s and nothing fired). It does run `Stop`, the resolve hooks and `PermissionRequest`
  (verified the same day: an `AskUserQuestion` alerted at once), so approvals, questions and plans reach the phone.
  `agentping watch` sends the same question about 20s later as a backup, deduped by the server.

**Codex**
- `notify` only supports `agent-turn-complete`. **Approval prompts are not sent to `notify`**, and Codex doesn't
  write them to its session log. Since 0.164, Codex has Claude-style hooks (`hooks.json`, no feature flag) with a
  `PermissionRequest` event (`session_id`, `turn_id`, `tool_name`, `tool_input` with a `description` phrased as
  the question), which `agentping install` uses. **Codex runs a new or changed hook only after the user trusts it**
  in `/hooks`; agentping doesn't do that for them.
- `notify` also reports Codex's own side threads (titling a session: "Generate a concise, single-line task
  title…"), which Codex never saves. The hook skips a thread with no `rollout-*<thread id>.jsonl` (2026-11-04).
- The event set and config keys have changed between builds; pin behaviour per detected version.

### Design response
1. **Hooks are the primary signal.** Fast, no daemon.
2. **`agentping watch` is the backup** (started by `agentping install`, `--no-watch` to skip; built 2026-11-04). A
   user-level daemon (launchd agent `com.agentping.watch` / systemd user unit `agentping-watch` / the Windows Run key)
   polls `~/.claude/projects/*/*.jsonl` and `~/.codex/sessions/**/rollout-*.jsonl` written in the last day every 5s.
   When a turn has ended (Claude: an assistant `end_turn` after the last prompt; Codex: `task_complete` for the
   latest `task_started`) and the file has been quiet for 20s, it sends `finished` with **the same session and turn
   ids as the hook** (Claude: the last prompt's timestamp; Codex: `session_meta.id` and `turn_id`, checked against a
   real `notify` call), so the server's dedupe drops the second one. A new prompt in a session it alerted for
   resolves it, which is the only resolve Codex gets. It skips interrupts, Agent SDK sessions (`entrypoint` sdk-*,
   orchestrators end many turns nobody waits on), subagent transcripts and logs already quiet when it started.
   Its state is in `watch.json` next to config.json; one watcher per user, enforced by listening on
   127.0.0.1:47621, where `doctor` and `watch --stop` also reach it. It also sends `needs_input` for a Claude
   `AskUserQuestion` or `ExitPlanMode` call with no result after 20s quiet, and resolves it once answered: the
   only "needs you" signal from the desktop app. Any other call with no result may be running, so only the
   `PermissionRequest` hook reports approvals. Hook and watcher key a question as
   `needs:<prompt time>:<hash of tool + question>`, since the hook runs before the call reaches the transcript.
   **Codex doesn't log approval prompts**; those come only from its hook. Log formats aren't a stable API:
   covered by fixture tests in `cli/watch_test.go`.
3. **Dedupe on the server** by `(machine_id, tool, session_id, turn_id)` within 10 minutes.
4. **`agentping doctor`** (built 2026-11-04) checks sign-in, that the server knows the token (a no-op resolve),
   the Claude hooks and that the binary they call still exists, Codex notify, the watcher, and the spool backlog,
   one line each with the command that fixes it; `--test` also sends a test alert. Exits 1 when a check fails.
   Codex allows one `notify` program: when another is set, `agentping install` chains it
   (`agentping hook codex --chain <program...>` runs it with the same JSON) and `uninstall` puts it back.
5. **Noise control** matters more now that messages land in WhatsApp and inboxes: quiet hours, per-project mute, and
   per-channel event types (e.g. WhatsApp only for `needs_input` and `failed`). Turns of any length alert by default
   (2026-11-07, was 30s, then 2s in the CLI only): a turn that ends quickly looks like one still running, so skipping
   it leaves you waiting on a finished session. `rules.min_duration_s` and the CLI's `min_duration_s` both default to 0
   and can still set a minimum, and either one drops the alert.

   **Finished alerts can be turned off** (2026-11-06): Settings → Alerts in the app takes `finished` out of
   `rules.event_types`. Such an alert isn't sent and uses no free alert, but it's still recorded, so it shows in the list
   and still resolves the session's older alerts (which also clears them from the phones). `agentping run` and
   `agentping test` (tool `cmd`) ignore the setting: they are the user asking for that one alert. The CLI shows its own
   notification before the alert is sent, so each `/v1/events` reply carries `finished_off` and the CLI keeps it (a
   `finished-off` file next to config.json); a change in the app reaches the computer from the alert after next.

   **The app's list puts what needs the user first**: "Needs attention" (`needs_input`, then `failed`), then "Finished",
   each newest first. It loads open `needs_input`/`failed` alerts separately from the newest 50, so a
   run of finished alerts can't push a question off the list.

   **Handled alerts are in the Archive (2026-11-10).** The list used to end with a "Handled" section, but it sat under
   everything else and only held what fit in the newest 50, so a handled "needs you" looked deleted. Now the list holds
   open alerts only, and the Archive screen shows the newest 100 of both kinds, the latest to leave the list first:
   ones the user archived (`archived_at`, deleted 7 days later, restorable) and ones handled at the computer or replaced
   by a newer alert (`resolved_at`, kept as long as history is: 7 days free, 60 with a seat). The app only changes what it
   reads: resolving doesn't set `archived_at`, so a handled alert keeps its full history time, and `agentping watch`'s
   "cleared" check (an archive) is untouched. A handled alert has no Restore or Archive, and Clear all leaves them alone.

### Telling sessions apart (2026-11-03)
People run several sessions at once, often in different apps. Alerts are keyed by `session_id`, and the hook also
reports **where** the session runs, read from the environment it inherits from the terminal:
- **App**: the macOS bundle id (`__CFBundleIdentifier`) first, since it tells Cursor from VS Code (both set
  `TERM_PROGRAM=vscode`), then `TERM_PROGRAM`, then `WT_SESSION` (Windows Terminal). `CLAUDE_CODE_ENTRYPOINT`
  marks the Claude desktop app.
- **Tab**: a short, human hint where the terminal gives one: iTerm's `ITERM_SESSION_ID` (window/tab), tmux's
  session:window.pane, kitty and WezTerm window/pane ids; otherwise the TTY (`ttys004`).

Alerts show it on one line, labelled **App**: `Claude Code in iTerm (window 1, tab 2)`. The tab hint is also what
the desktop app (phase 4) can use to bring that tab to the front.

### Clearing alerts already handled (2026-11-03)
An alert for something the user already dealt with at the keyboard is noise. Two parts:
1. **Resolve signals.** The hook remembers sessions it alerted for (a marker file per session). On Claude Code's
   `UserPromptSubmit`, `PostToolUse` and `SessionEnd` it sends `POST /v1/sessions/resolve` for that session, only
   when a marker exists, so the common case costs no network call. A `finished` for a session also resolves its
   earlier `needs_input` alerts (the prompt was answered). Codex's `PostToolUse` and `UserPromptSubmit` hooks
   do the same once trusted; `agentping watch` also resolves on a new user message in its session log.
2. **Hold before sending.** Accepted alerts can wait `rules.hold_s` seconds in the user's `UserHub` Durable Object,
   which sends them from an alarm unless they were resolved meanwhile. The default was 30; since 2026-11-05 it's 0
   (send at once, migration `20261105030000_send_at_once.sql`): waiting on every alert cost more than the odd ping
   for a prompt answered at once, now that the phone removes a handled alert's notification itself (below). Email
   can't be unsent, so a user who wants email may still want a hold; no screen sets it yet.

Resolved alerts keep `events.resolved_at`; the app shows them as handled (in the Archive) and removes their delivered
notifications from the phone when it opens. **Clearing without opening the app (2026-11-04):** whenever alerts are
resolved (a resolve call, or a `finished` that resolves the session's `needs_input`), the Worker sends the user's
phones a silent push (`_contentAvailable`, no title or body, `data: {kind: "clear", event_ids}`), and the app
dismisses those notifications (`UIBackgroundModes: remote-notification`). On iOS that's native
(`apps/mobile/modules/clear-notifications`, an AppDelegate subscriber), since a background wake may not get the JS
running: a dev build away from Metro never does (2026-11-05; builds, not yet verified on a phone: the Simulator
doesn't run the silent-push handler for `simctl push`). Android uses a JS background task (expo-task-manager).
iOS rate-limits background pushes and skips them for a force-quit app, so opening the app stays the fallback. Later: skip
sending when the machine reports recent keyboard activity (macOS HID idle time).

**Archiving clears notifications everywhere (2026-11-06).** Archiving an alert (Clear all, Archive these, a swipe, the
alert page) used to only set `archived_at`, so its notifications stayed on every device. Now:
1. **The phone that archived** removes them at once. Clear all removes every alert notification on it, and archives
   everything up to the newest alert on screen, not just the 50 in the list.
2. **Other phones** get the silent clear push above: the app calls `POST /v1/alerts/cleared` (signed-in user) after its
   own write, and the phone that archived is left out, since iOS rations background pushes. So that a push iOS dropped doesn't
   leave one behind for good, whenever the list loads the app asks about what's showing and removes anything no longer open.
3. **Computers** ask: while a notification shows, `agentping watch` posts its sessions to `/v1/sessions/cleared` every 15 s
   (every 2 minutes once the newest is over an hour old, since most sit untouched). A session counts as cleared when its
   newest alert from that machine is archived, and only an archive newer than the notification counts: a notification
   shows before its alert reaches the server. Records in `showing/` now last 7 days so old notifications can be removed;
   a tab in front still only counts for the first 24 hours. Linux can't remove a notification once shown (notify-send).

Restoring an alert doesn't bring its notification back.

**Stale "finished" alerts (2026-11-05).** Resolving on the next prompt left an alert open when the user only looked at
the result, or never went back, so it sat on the phone and the computer for good. Two more things resolve now
(migration `20261105060000_stale_alerts.sql`; `events.resolved_by` is `computer` or `newer`):
1. **A newer alert from the session** resolves its older open ones (`ingest_event`), so the phone keeps one per session;
   the silent clear push takes the rest away. A `finished` after a `needs_input` still counts as answered at the computer.
2. **Looking at the session on the computer** (`cli/looked.go`, run by `agentping watch`). While a notification shows,
   its session has a record in `showing/`. The session is resolved when its notification is clicked (macOS: the
   notifier creates `<id>.clicked`; Windows: `agentping focus`), or on macOS when its tab is in front for two checks in
   a row (5 s apart) and the keyboard or mouse was used after the alert came in, so a tab left in front by someone who
   walked away doesn't count; nor does a locked screen. Idle time comes from `ioreg` (HIDIdleTime), the frontmost
   app from `lsappinfo`, and iTerm's current session or Terminal's selected tab from the notifier
   (`AgentPingNotify front`, started through `open` so the Automation permission is Agent Ping's, the one a click
   already uses). tmux sessions match when their pane is the active one of an attached session. Other apps (VS Code,
   Cursor, the Claude desktop app) can't say which tab is in front, so only a click counts there. Records are dropped
   after a day.
Opening an alert on the phone doesn't resolve it (user's call): the computer's notification is the reminder to go
back to the session.

**Sessions in a VM panel (2026-11-08).** The person's browser is on another computer, so nothing on the VM can see them
look at a session, and a tab in front or a focused input proves nothing (browsers restore tabs, a chat focuses its input by
itself). So the panel's chat (vm-workspace-template, superbullet-vms-panel) calls its machine's `POST
/api/session-alerts/:id/clear` when the person presses the chat input, types in it or sends a message, and the machine runs
`agentping hook <tool> resolve` with the tool's own session id, not the panel's. A panel's Agent SDK session ends after
every turn (`SessionEnd`, reason `other`), which used to delete the marker before that reason was checked, so nothing could
clear the alert afterwards, not even the next prompt. The marker now stays, so `claude -p` sessions leave one behind.

### Links back to the session (2026-11-04)
Each alert can carry `events.link`. By default the hook sets it from the session's environment, in one of two forms:
- `https://claude.ai/code/session_…` for a Remote Control session (`CLAUDE_CODE_BRIDGE_SESSION_ID`) or a cloud one
  (`CLAUDE_CODE_REMOTE_SESSION_ID`; Claude Code's `cse_` ids become `session_`). Opens anywhere, the phone included.
- `claude://code/continue?session=local_…` for a Claude desktop app session (`CLAUDE_CODE_HOST_SESSION_ID`). Only
  opens on the computer with the app. Mail apps drop non-http links, so emails point at
  `agent-ping.com/open#<link>`, a page that hands it to the app; on the phone the app offers the share sheet instead.

Plain terminal sessions and Codex have no address to link to (the desktop app's `claude://resume?session=<uuid>`
imports a CLI session into the app, which is a different thing from going back to it).

**Links of the user's own (2026-11-04).** Someone may view sessions in another tool: a web UI that serves Claude Code
or Codex sessions, another desktop client. `agentping config set session-link TEMPLATE` (per computer, in
config.json) fills `{session_id}`, `{project}` and `{tool}` (path-escaped) into every alert from a session on that
computer, Codex included, and wins over Claude's own link. The CLI applies it when spooling, so hooks and
`agentping watch` both send it, and refuses a template without `{session_id}` or one that doesn't make a valid link.
Server, database (migration `20261104020000_custom_session_links.sql`), `/open` and the CLI share one rule: ≤ 500
chars, a lower-case `scheme://`, no whitespace, control characters, `"<>\` or backtick, and not `javascript`,
`vbscript`, `data`, `file`, `blob` or `about`. http(s) links go straight there from email and the app. Other app
links go through `agent-ping.com/open` in email (http(s) never does, so it's no open redirect). Anyone can make a link
to that page, so since 2026-11-06 only `claude://code/continue` opens by itself; any other link is shown and waits for a
click, and `ms-*` and `search*` handlers are refused there. The phone tries to open them and shares them to the computer if no app takes them. `claude://code/continue` is always shared, since
it only means something on the computer.

**Any way of reaching a session (2026-11-06).** People reach sessions from a phone in many ways (Remote Control, Codex
in the ChatGPT app, a hosted web UI, a wrapper or phone app, SSH), so Agent Ping doesn't learn each one; it takes a link
from whatever knows it. `withSessionLink` (`cli/sessionlink.go`) picks, in order: `AGENTPING_SESSION_LINK` or `agentping run
--link`, the session's live `claude.ai` link, the tool's template (`config set session-link --tool claude|codex|cmd`), the
computer's template, then the desktop app's link. This reverses the rule above that a template wins over Remote Control:
being on Remote Control is chosen per session. `{session_id}` is now optional, because SSH and one-page setups have one
address; a template with it still gives no link on an alert with no session. `agentping watch` runs as a service
without the session's environment, so an alert only it catches skips the passed link. Needs no server change: the link
rule above already allows all of these. OpenAI documents no per-thread Codex address, so those alerts have no link.

**Open in an app on a computer (2026-11-21)**: an alert's link has to be a web address, because phones and email open
it, but a computer may have an app that shows the same pages (the VM panel's Mac app, EricksonVMs, takes
`vmpanel://m/<machine>/session/<id>`). `agentping config set open-in-app https://panel.example vmpanel://` maps the
address to the app's link on that computer only (`cli/openinapp.go`, `open_in_app` in config.json): the longest address
that the link is under wins, and what follows it is added to the app's link. It applies where a click would have opened
the web link: another computer's alert (`cli/elsewhere.go`), this computer's own alert when no terminal or app comes
forward instead, and Open session in the desktop app, which asks `agentping app-link URL` through its `open_in_app`
command and opens the result from Rust, so the page's own opener scope stays at http(s) and `claude://`. The alert is
unchanged, so nothing reaches the server and phones never see the app's link. The app's link must be a scheme ending in
`/` that isn't http(s) or one that runs code. The panel's Mac app sets this itself at every launch, and moves it when
its panel address changes; Agent Ping knows nothing about the panel.

**The desktop app's Remote Control switch (2026-11-07).** That switch doesn't set `CLAUDE_CODE_BRIDGE_SESSION_ID` (only the
terminal's Remote Control does), so those alerts carried `claude://`, which a phone can't open. Claude Code does write
the id as `bridgeSessionId` in `<config dir>/sessions/<pid>.json`, beside the `sessionId` hooks receive, and sets it to
null when the switch goes off. Not a documented interface, so if it moves, alerts quietly fall back to `claude://`.
`withSessionLink` reads that file for Claude alerts, so `agentping watch` gets the link too, and puts it after the
variables and before the templates, as for any live remote link. `claude.ai` opens in a browser on a computer, so a
desktop-app session keeps `claude://` for this computer's notification (`Event.LocalLink`, never sent): the alert's
`link` is for other devices, and clicking the Mac or Windows notification still opens the app. Verified on the user's iPhone on 2026-11-08: with the
switch on, tapping the alert opened the session.
The desktop app (0.2.6) opens such a link in the Claude desktop app when that is installed: `claude://code/session_…` is
Claude's own deep link for a remote session (it opens the local session when it runs on that computer, else a view of it),
found in its bundle (`claudeURLHandler`). The app checks for `Claude.app` in either Applications folder on macOS, or a
`claude://` handler in the registry on Windows; without one, the link opens in the browser as before.

### Session names from a panel (2026-11-07)
CloudCLI (vm-workspace, the VM panel) keeps session names in its own database, not the session's log, so alerts used to
say something different from the panel. On a computer with `~/.cloudcli/auth.db`, the CLI now names an alert what the
panel calls the session (`cli/panelname.go`, in `cleaned`, so hooks and `agentping watch` both get it); nothing to set up,
and no change to the panel. That includes a name the panel defaulted to the first prompt, because the point is that
the two match. Everywhere else, and for a session the panel doesn't know, names come from the log as before. It reads
through the `sqlite3` command rather than building a database engine into every install, so a computer without that
command (Windows, as a rule) keeps the names from the log.

### Filtering by computer (2026-11-07)
The alert list and the archive have one chip per computer once there are two to choose between. The filter isn't saved:
left on from last time, it would hide another computer's question. Clear all follows the filter. The list asks for that
computer's newest 50 as well, so a busier computer can't push a quieter one's alerts off the end.

### Filtering by project (2026-11-12)
A second row of chips under the computers narrows the list and the archive to one project, which is the name of the
folder the session ran in (`events.project`), so the same repo on two computers is one project. For Claude Code that is
the folder the session **started** in (its transcript's first `cwd`, else `CLAUDE_PROJECT_DIR`), not where it is now:
Claude's Bash tool keeps a `cd`, so a turn that ended in `apps/mobile` used to file its alert and checklist item under a
project called "mobile" (2026-11-24, `claudeProjectDir`). Codex's cwd never moves. The chips are the
projects of the alerts on screen for the chosen computer, the one with the most alerts first; past six, the rest fold
into "+N more". The two filters combine ("pingback on Studio PC"), Clear all follows both, and neither is saved. The
list asks for the project's newest 50 too. JS only (`components/project-filter.tsx`, `AlertFilter` in `lib/alerts.ts`);
no migration and no Worker change. With both rows, the first chips read "All computers" and "All projects", and a
hairline sits between the rows (`components/alert-filters.tsx`).

### Session notes (2026-11-04)
Automatic labels (a `/rename` title, an auto title, the first prompt) often don't say what a session is *for*. The
user can write that themselves: on an alert's page in the app, a **Note** field ("What's this session for?", ≤ 200
chars). It belongs to the session (machine + tool + session id, table `session_notes`), not to the one alert, so it
persists: every earlier and later alert from that session shows it on its own line under the session's name (app
list, push as `📝 …`, email as a Note row). The session keeps its automatic name as the title: tried with the note
as the name, the user found that wasn't what they wanted (2026-11-04). Maybe later: "use as name" as an option. `set_session_note(event_id, note)` is the only way in; `ingest_event` copies the note onto
`events.session_note` and returns it so the Worker doesn't look it up again. Notes are purged 30 days after their
session's last alert is gone. Later: set it from the session itself (`agentping note "…"` or a Claude Code `/note`
command), which needs the CLI to know which session it runs in.

### Running as administrator on Windows (2026-11-11)
Windows doesn't let a program click or type into a window that runs with more rights than it has (UIPI). The watcher
runs as the user, so a session it starts for a remote prompt (§3a) can't use an installer, Task Manager or an admin
terminal through computer use. `agentping config set run-as-admin on` (Windows only, off by default) swaps the Run
key for a scheduled task, `AgentPingWatch`, that starts `conhost --headless agentping.exe watch --detach` at the
user's sign-in with `RunLevel HighestAvailable` and `LogonType InteractiveToken` (their desktop, no stored password),
no time limit (the default stops a task after 72 hours), normal priority (the default, below normal, would pass to
every session). Every session the watcher starts is elevated too.
- Creating or deleting the task needs an admin, so a non-elevated `agentping` starts a copy of itself through UAC
  (`ShellExecuteEx` "runas") as `agentping admin-task create|delete SID FILE`, waits for it, and reads its error from
  FILE. Windows asks once; after that nothing does. The copy refuses to act unless it runs as the account that asked
  (an admin's password typed for a standard account would make it someone else); a standard account is refused up front.
- The setting is the task itself, not config.json: that file is the user's to write, and only an admin can make the
  task. `config` and `doctor` show it.
- Anything that starts the watcher while the task exists (`watch --detach`, `watch --install`, `agentping update`)
  starts it with `schtasks /run`, so it comes back elevated; the task's own `watch --detach` is elevated and starts
  it the usual way. A self-update inside the watcher starts the new binary as its child, elevated too.
  `watch --uninstall` and `config set run-as-admin off` delete the task (off puts the Run key back).
- What it can't do: Windows' own "Allow this app?" prompt shows on the secure desktop, which no program can reach.
  Turning that off (`PromptOnSecureDesktop`) is a system security setting; we don't.
- The risk, said when it's turned on: anyone who can sign in to the account can run prompts with admin rights, and
  anything running as the user can get admin through it (the elevated sessions read the user's own Claude settings
  and hooks). UAC isn't a boundary for an admin account anyway, but this makes it a remote one.
- If Windows is set to elevate without asking (`ConsentPromptBehaviorAdmin` 0), no UAC prompt stands between a remote
  session and `run-as-admin on`, so the elevated step asks in a message box of its own. A program without admin
  rights can't click a window of one with them (UIPI), so only a person at the PC can say yes.
- macOS and Linux have nothing like it: root would run outside the user's GUI session.

### Control of the computer, set up from the desktop app (2026-11-11)
These settings are made at the computer, never from the phone: Settings in the **desktop app** (and only there; the
phone app and the browser don't show it) has a "Control of this computer" section (`components/computer-access.tsx`),
which runs the CLI through Tauri commands (`computer_access`, `set_run_as_admin`, `open_privacy_settings`).
- **macOS:** computer use needs Accessibility and Screen Recording, which macOS grants to the app responsible for a
  process. Sessions from the phone run under launchd → `agentping watch` → `agentping remote-session` → `claude`, so
  that's `agentping`. Waiting for "the first time a session uses it" doesn't work: that's when the person is away, and
  the prompt sits on a screen nobody is at (computer use can't click it). `agentping access [--request] [--json]` asks
  the watcher (control commands `access` / `request-access`), which runs the notifier app's `access` /
  `request-access` as its child, so the answer is agentping's and not the terminal's. Checked on this Mac: run from a
  shell under the Claude app it says Screen Recording ✓ (the Claude app's grant); the same check from a watcher under
  launchd says ✗. The section shows both, a click has macOS ask (which puts agentping in the list) and opens that
  list in System Settings, and it looks again every 4 s, so the row turns On once it's switched on. Turning them on
  takes the user's password or Touch ID in System Settings. Not yet tried: a real grant with a release build (signed,
  so it should survive updates) and whether a running watcher's new sessions see it without a restart.
- **Windows:** a "Run as administrator" switch (`agentping config set run-as-admin on|off`), after the desktop app's own
  confirmation with the warning; UAC then asks. Off when the Windows account isn't an administrator.
- Tested in a browser against local Supabase with a stand-in for the Tauri bridge (both platforms' flows); the real
  app on either platform not yet.
- Tested: unit test of the task XML, and `cli-windows.yml` runs on/off for real on the runner (already elevated, so
  no UAC). Not yet tried on a PC: the UAC prompt, `schtasks /run` from a non-elevated process, the task at sign-in,
  and computer use in an admin window from a remote session.

---

## 3a. Remote prompts: starting a session from the app (2026-11-11)

The app can start a new Claude Code session on one of your computers: pick the computer and folder, type the prompt,
and the computer starts it with Remote Control on, so it can be followed and answered in the Claude app or on claude.ai.
Its alerts come like any other session's. Answering a running session is Remote Control's job, not ours.

**Off by default, on the computer.** `agentping config set remote-prompts on` (asks y/N, with a warning: anyone who
can sign in to the Agent Ping account could run prompts there) and `agentping config add remote-folder PATH`. The
watcher reports the folders with every poll; the server only accepts a prompt for a listed folder on a computer that
reported some, and the computer checks the folder again before starting. Turning it off tells the server at the next
poll (even after a watcher restart: `remote/on` marks that the server was told).

**Why not the Claude desktop app.** Its `claude://code/new?q=…&folder=…` link (tried 2026-11-11) only fills in the
prompt; someone has to press Enter at the computer, and it asks to allow the folder. Nothing outside can make it send.
So the session is the CLI's: `agentping remote-session ID` (detached from the watcher, so an update doesn't end it)
runs `claude --remote-control NAME` in a pseudo terminal nobody sees (creack/pty; ConPTY on Windows), and:
- takes the PATH of a login shell, since launchd and systemd give the watcher a bare one, and drops the variables that
  mark it as a child of another Claude session (`CLAUDE_CODE_CHILD_SESSION` turns transcript saving off);
- waits for `~/.claude/sessions/<pid>.json` to show a `bridgeSessionId` and `status: idle`, and the screen to be quiet,
  then **pastes** the prompt (bracketed paste) and presses Enter, retrying Enter twice. A prompt given as an argument
  goes to the model before MCP servers connect, so the first turn had no computer use (tried); pasting also keeps the
  prompt out of `ps` and away from cmd.exe's quoting;
- answers Claude Code's folder trust question ahead of time (2026-11-20): `config add remote-folder` and the session
  itself set `hasTrustDialogAccepted` on the folder's entry in `~/.claude.json`, changing nothing else, because listing
  a folder already says sessions may run there unattended. Only for listed folders; never makes the file, and gives up
  if it can't parse it or Claude Code saved it meanwhile;
- reports the claude.ai link, or why it couldn't start: the folder trust question (only when the step above failed),
  not signed in, no Remote Control, exited, nothing after 90 s;
- ends the session after 12 h with nothing drawn on screen.

**Computer use.** Turning it on installs Froredion/computer-use-mcp (public) where the VM panel's installer puts it,
`~/.computer-use-mcp`, from GitHub's tarball, built with npm, with the commit in `.commit` so both installers agree.
Remote sessions get it through `--mcp-config` as `computer-use-mcp`, so the user's own sessions don't; a computer that
already registered it for every session (the panel does) gets no second copy. Needs Node.js; without it sessions start
without computer use. `config set remote-computer-use off` skips it. On macOS the first use asks for Accessibility and
Screen Recording for the process tree under the watcher.

**Server.** Migration `20261111000000_remote_prompts.sql`: `machines.remote_folders` (null = off; the app can read it,
only the watcher sets it), `remote_prompts` (the sender reads its own), `send_remote_prompt` (60 an hour per user),
`claim_remote_prompts` (the poll: reports folders, hands over up to 5 prompts, **wipes their text**, marks ones older
than 10 minutes as missed) and `report_remote_prompt` (link must be claude.ai). Worker: `POST /v1/prompts/poll` and
`/v1/prompts/report`, machine token. The watcher polls every 5 s, only while it's on.

**Whose computer it is (2026-11-20).** Remote prompts are a choice made for one account. `agentping login` turns them
off when the server answers with a different computer id than before (another account, or a computer removed and
added again; the same account signing in again keeps its id), and says so. In the desktop app, turning them on and
choosing a folder are asked by the app itself (`remote_prompts` in `lib.rs` shows the dialog and the folder picker),
not by the page: the page holds the account's sign-in, so a script in it could otherwise turn them on for any folder
and start a session there. The poll no longer hands over a prompt for a folder the computer has stopped allowing.

**App.** Settings → Computers → "Start a session" (shown when a computer has it on), and a button on that computer's
page: `src/app/new-session.tsx` picks the computer and folder, sends, and polls the row until it has a link (Open
session) or an error.

## 3b. The checklist (2026-11-23)
A list per project of what the user's sessions are working on, so they can run many at once and see what's done.
Each item gathers every session working on one thing: a feature, a fix, a piece of work.

- **Only the AI puts work on the list** (user's call, 2026-11-23, migration `20261123030000_checklist_ai_only.sql`): a
  session never makes an item by itself. The first version gave every named session an item (named after it when no AI
  answered), which filled the list with one item per session, most not worth tracking. Now the computer's own Claude
  Code or Codex **reads the session's conversation** from its log there (`cli/checklist_session.go`: the person's
  prompts and the assistant's replies, no tool calls or output, secrets redacted, each message cut at 1,500 characters,
  the first prompt plus as much of the latest exchange as fits 16,000) and answers one of: an open item's id (same work,
  e.g. two sessions on one task), `new` with a title and description, or `skip` for a session that isn't a piece of work
  (a question, a lookup, a one-off chore, too little to tell; "when unsure, skip"). It runs on the person's **default
  model** (user's call: not Haiku): Claude Code with no settings loaded wouldn't know it, so the CLI passes the `model`
  from `~/.claude/settings.json` when there is one, else Claude Code's own default; Codex uses its config's. Measured on
  7 real sessions on the Mac Mini: 3–5 s each, a short "VM agent not responding" chat skipped, the rest given items whose
  descriptions came from the conversation. Nothing is filed without that answer: the Worker claims only for a CLI that
  sends `X-Agentping-Checklist: local`; a CLI whose AI is missing or fails sends nothing (the claim lapses in 2 minutes
  and the next alert tries again); an answer with neither item nor title (CLI 10bd292 when its AI failed) counts as
  `skip`. A skipped session is marked `skipped_at` and asked about again on its next alert, since a session that started
  as a question often turns into work a turn later (until 2026-11-24 it waited 30 minutes, which kept real work off the
  list; migration `20261124100000_checklist_skip_resort_at_once.sql`). A sort that failed (no AI answered) still waits 30
  minutes, so a broken AI isn't asked every turn; the daily allowance bounds the rest. Unfiled sessions are deleted after a
  day.
- **Work waiting on a decision is work** (user's call, 2026-11-26). A session where the person asked for something and
  the assistant stopped to ask them to choose (or to approve a plan) was skipped: Claude Code asks through the
  `AskUserQuestion` and `ExitPlanMode` tools, and the digest left out every tool call, so the AI saw a prompt with no
  reply ("too little to tell"). The digest now includes those two calls (each question with its option labels, the
  plan) and the person's answers ("(answer) …", "(approved the plan)"); answers aren't prompts, so turn ids and prompt
  counts don't change. The sort prompt says such a session is the work asked for (an open item or `new`, not done, its
  description may say what's still to decide); a question the person asks without asking for the work done stays
  `skip`. Once they choose and the work goes on, the review after a later finished turn may rewrite the item's
  description to the choice (`description` with `work: "same"` in `/v1/checklist/suggest` →
  `checklist_describe_from_machine`, migration `20261126010000_checklist_review_description.sql`; open items only, not a
  move's). Codex asks in plain text, which the digest already had. Real Claude Code, by hand: `AGENTPING_REAL_SORT=decisions
  go test -run TestSortDecisionsWithRealAI` and `AGENTPING_REAL_REVIEW=1 go test -run TestReviewDescribesTheDecisionWithRealAI`.
- **Added by hand from the CLI** (user's ask, 2026-11-26), for when the automatic sort didn't file a piece of work:
  `agentping checklist list [--all|--project P]` and `agentping checklist add "TITLE" [--description D] [--move]
  [--no-session] [--project P] [--json]` (`cli/checklist_cmd.go`), through machine-token routes `/v1/checklist/items` and
  `/v1/checklist/add` (`services/api/src/checklist_cli.ts`), migration `20261126020000_checklist_from_cli.sql`. Made for
  an AI session the person asks to "add this to the checklist": inside Claude Code or Codex it finds its own session
  (`CLAUDE_CODE_SESSION_ID` / `CODEX_THREAD_ID`) and puts it on the item, and `agentping checklist --help` tells it to
  list first and join an existing item rather than duplicate. An open item of the project with the same title is reused;
  a session the server knows keeps its own project; a session already on another item stays unless `--move` (then
  `checklist_move_from_machine`, as the review's "moved on"); filing supersedes like the AI's. At most 60 new items an
  hour per account (the AI's count too). Still nothing but the person checks items off.
- **Filled by the person's own AI, checked by the person** (user's call, 2026-11-23: no API key of ours). The sorting
  runs on the computer the session ran on, with the Claude Code (or Codex) the person already uses, on their own
  subscription: no key, no cost to us, and nothing goes to an AI company through us. A CLI that can sort sends
  `X-Agentping-Checklist: local` with `/v1/events`; for a session not filed yet, the Worker claims it (`checklist_claim`)
  and puts a `checklist` job in the reply: the session's label and summary, and the project's open items (each with up
  to 5 of its sessions' labels). The CLI's detached flush, after it has sent every alert, asks the AI which item the
  session belongs to (the same feature, or one so close a person would check them off together) or what to call a new
  item (2 to 8 words), and posts the answer to `/v1/checklist/file` (`checklist_file_from_machine`: only that computer's
  own sessions). Structured output limits the answer to the offered item ids or `new`. Only the open items of the same
  project (`events.project`, the folder name) are offered; a checked item never gets new sessions. (`cli/checklist.go`,
  `services/api/src/checklist.ts`.)
- **Combining items that already exist** (migration `20261123010000_checklist_merge.sql`): the same AI call also compares
  the project's open items with each other and lists groups that are duplicates (`duplicates` in the answer, asked only
  when 2+ items are open), sent with the answer as `merges`. `checklist_merge_from_machine` folds each group into its
  oldest item (which keeps its place) under the AI's combined title, moving the sessions; only open items of the sorted
  session's project, all the computer's account's. This catches items made before the computer's AI sorted anything
  (older CLIs name an item after its session) and two sessions sorted at the same moment. Measured on this Mac with
  Haiku: the field named `merge` after `item` merged real duplicates 3 of 5 times; renamed `duplicates`, so it comes
  first in the answer and the AI compares before it files, 5 of 5, with no false merges in 5 runs of distinct items.
  Effort `medium` didn't help. Merging needs a new session in the project to happen; nothing re-sorts on its own.
- **How the CLI asks without leaving traces:** `claude -p [--model <the person's>] --tools "" --setting-sources ""
  --no-session-persistence --strict-mcp-config --disable-slash-commands --json-schema …` (no settings means none of the
  person's hooks run, so no alert about it; nothing is saved, so the watcher never sees it), else `codex exec --ephemeral
  -s read-only --output-schema …`; the session's own tool first. Both run in `<config>/checklist/work` with
  `AGENTPING_INTERNAL=1`, which makes `agentping hook` ignore anything that still slips through. `--bare` can't be used:
  it turns off the subscription sign-in. Measured on this Mac: about 3 s and $0.0005 (list price, on the person's plan)
  for Claude with Haiku (the first version; it now uses the default model, 3–5 s), 6 s for Codex. The AI run times out
  after 4 minutes. `agentping config set checklist-ai off` stops it (no header, so nothing goes on the list from that
  computer).
- **Without an AI:** an older CLI, a computer with neither tool, a failed or unusable answer, or past 100 sessions an
  account a day (`checklist_ai_per_day`, so a runaway loop can't use up the person's allowance): nothing goes on the
  list (until 2026-11-23 the session got an item named after its label). A computer that never answers leaves the claim
  to lapse after 2 minutes; the session's next alert tries again.
- **Descriptions** (2026-11-23, migration `20261123020000_checklist_descriptions.sql`): a 2–8 word title often isn't
  enough to remember the work, so the same AI answer carries `description`, one or two sentences on what the item is and
  why (not what the session did). A new item gets it; a session joining an item may rewrite it as the work moves on (an
  empty one leaves it alone); a merge takes the group's. Open items are offered to the AI with their descriptions, which
  also helps it tell them apart. The database tidies it to one line of at most 300 characters. An item without one
  (older CLI, no AI answer) shows the newest summary among its sessions' alerts (`my_checklist`'s `summary`). Shown in
  two lines under the title on the list (not for checked items) and in full on the item's page. Measured with Haiku:
  same ~3 s, and the sentences read like "Gives each checklist item a short description so developers can recall what it
  covers at a glance."
- **Starting over:** "Clear checklist" at the bottom of the list (`clear_my_checklist`, signed-in person only) deletes
  every item of theirs, checked or not, and every session. Alerts stay. A session is filed afresh, by the computer's AI
  where its CLI sorts, on its next alert; sessions that never alert again don't come back.
- **Only the person checks items off.** `set_checklist_item_checked` needs a signed-in user (`auth.uid()`); nothing a
  machine token reaches can set `checked_at`, and the AI never does (it may only suggest, below).
- **"Looks done" suggestions** (user's call, 2026-11-24, migration `20261124020000_checklist_done_suggestions.sql`): the
  AI may say an item looks finished, never check it. The sort's answer carries `done` and `done_reason` for the item it
  files the session under, and a later `finished` alert from a session already on an open item gives a CLI that sends
  `X-Agentping-Checklist-Review: done` a `kind: "review"` job (the item and the session); its AI reads the conversation
  again and answers done or not with one sentence, posted to `/v1/checklist/suggest`. At most one review per session
  every 3 minutes and 200 a day per account (`checklist_reviews`), on the person's own AI as for sorting (measured: ~3 s
  with the default model, right on a finished and an unfinished made-up session). Stored on the item as
  `done_suggested_at` + `done_reason`; the newest judgment wins, so "not done" clears it, and so does a `needs_input` or
  `failed` alert from any of its sessions. The app shows a green ring and "Looks done" on the row and the reason on the
  item's page with Check off and "Not yet" (`dismiss_checklist_suggestion`); checking or unchecking clears it. It judges
  the item from one session's conversation, so another session still working on the same item isn't taken into account
  beyond its alerts. A turn inside the 3 minutes after a review isn't reviewed, even if it's the last.
- **Running** (user's ask, 2026-11-24, migration `20261124090000_checklist_running.sql`): "Looks done" alone says
  nothing about a session that's still working, so each item shows whether one of its current sessions is in the middle
  of a turn ("● Running for 12m" on the row, per session on the item's page), and a running item hides "Looks done" (the
  stored suggestion comes back, or is replaced by the turn's review, once it stops). `agentping watch` decides
  (`cli/running.go`): Claude Code writes `status` (`busy`, `waiting` on a permission prompt or question, `idle`) into
  `<config>/sessions/<pid>.json`, which beats the log during a long, silent tool call, so it decides whenever that pid is
  alive (and the log was written in the last 30 min, against a wedged process or a reused pid); a file whose process is
  gone means a crash, not work. Codex, and Claude Code without the field, go by the log: a turn started and not ended,
  not interrupted (`[Request interrupted by user…]`, `turn_aborted`), not waiting on a question, and written in the last
  3 min. A Claude Code session also counts while it waits on background work it started (2026-11-24, user's ask): a
  subagent run in the background, a background shell command, a monitor. Its turn ends and its status goes `idle`, but
  the task's `<task-notification>` starts the next turn. The log says what started (the tool result's
  `backgroundTaskId`, a monitor's `taskId`, an Agent's `async_launched` `agentId`) and what ended (the notification's
  `<task-id>` with a `<status>`, queued the moment it ends; or TaskStop). It counts only while the process that started
  it is alive (and started before the task, so a resumed session doesn't inherit old ones), and for at most 2 hours, so a
  dev server left in the background can't keep a session running for good; persistent monitors don't count. The turn's
  "finished" alert ends "running" on the server, so the watcher reports again 15 s after a session switches to waiting on
  its background work. The watcher posts the whole set to `POST /v1/sessions/running` (`report_running_from_machine`, at most 200)
  when it changes and every 60 s while it isn't empty; the server keeps one row per running session
  (`session_running`) and counts it for 150 s, so a sleeping computer or a stopped watcher stops showing running by
  itself, and an alert from the session after the report (its turn ended or it needs the person) ends it at once.
  `my_checklist` adds `running_since` to each item (earliest of its current sessions) and each current session. The app
  polls every 15 s while the checklist or an item page is in front (phones; on a computer the home screen already
  reloads that often). Checked on this Mac's real sessions: the three that were writing showed running, two `waiting`
  and one `idle` didn't. A session not yet filed can't show (it has no item until its first alert is sorted).
- **The person's note** (user's ask, 2026-11-24, migration `20261124030000_checklist_item_notes.sql`): a note of their
  own on each item, up to 1,000 characters with line breaks, written on the item's page (saved on leaving the field,
  `set_checklist_item_note`, signed-in person only; empty clears it). The list shows its first two lines under the
  title. The description is the AI's; the note is the person's: what's left, what to wait for, how to test. The AI
  reads it (`note` on each open item of a sorting job and on a review job's item; the prompts tell it the note outranks
  the description and that a condition in it must be met before "looks done") but nothing a machine token reaches can
  write it. Merging keeps every distinct note, the kept item's first, cut at 1,000 characters. Needs the migration, a
  CLI release for the AI to read it (older CLIs ignore the field), and the app (JS only); the Worker passes it through
  unchanged.
- **Tags** (user's ask, 2026-11-24, migration `20261124110000_checklist_tags.sql`): what an item is waiting for, from a
  fixed set: `verify` (built, the person still has to try it), `release` (done in code, not shipped), `waiting` (blocked
  on someone else). Chips on the item page, a short line on the list row. Both the person and the computer's AI set them;
  `checklist_items.tags` maps a tag to `ai` / `person` / `off` (the person took it off). The AI only says which apply now
  (`tags` in its sort and review answers, sent to `/v1/checklist/file` and `/v1/checklist/suggest`, applied by
  `checklist_tags_from_machine`): those go on as `ai`, its own others come off, and `person`/`off` never change, so the
  person's choice always wins and the AI needn't know the current tags. Only on open items. The person's taps go through
  `set_checklist_item_tag`. An older CLI sends no `tags` and leaves an item's alone. Merging keeps the kept item's tags
  only. Same day, the "Check off" button became **Mark done** (checked: **Reopen**; "Not yet" on a suggestion: **Still
  working**), since "check off" wasn't clear.
- **Order:** open items oldest first (after any the person ranked, see Item priority), checked ones at the bottom (oldest first too). Projects are alphabetical (2026-11-24,
  user's call: ordering by the oldest open item made projects jump whenever one was checked off), unless dragged.
- **Removal:** `purge_old_events` deletes items checked over 4 days ago, with their sessions. Unchecking within the 4
  days keeps them. Open items stay until checked. Items outlive their alerts (Free keeps alerts 7 days). The person
  can remove checked items at once (2026-11-23, user's call): Remove on a checked row or "Remove now" on its page, or
  "Remove N checked items" under the list (`remove_checked_items`, migration `20261123040000`; open items can't go this way).
- **Undo** (2026-11-24): Cmd+Z / Ctrl+Z on the web and in the desktop app undoes the last check, uncheck, Remove or
  Clear checklist, newest first; an Undo bar shows on every platform while a removal can still be undone. Removal and
  Clear wait 10 s in the app before calling the server (the items are only hidden meantime), because the server deletes
  for good; they're sent at once if the page closes. Kept for the app's lifetime, not across reloads
  (`src/lib/checklist-undo.ts`; JS only, no migration). Since 2026-11-24 (user's report) it also undoes an item's
  rename, note and archiving or restoring its alerts on the item page, and redoes with Cmd+Shift+Z / Ctrl+Shift+Z /
  Ctrl+Y; a new action empties the redo list, and a failed undo stays to be tried again. One list for the whole app, so
  Cmd+Z on one item's page can undo something done on another's. Undoing a rename leaves the title marked as the
  person's, so the AI still won't retitle it. Inside a text field the field's own undo and redo apply.
  Phones have no Cmd+Z, so since 2026-11-26 (user's report: a mistaken tap on a checkbox couldn't be got back) the Undo
  bar (`components/undo-bar.tsx`) floats at the bottom of the list and the item page for 8 s after every change, not
  only removals, with Undo, then Redo after an undo; and "Undo: <what>" / "Redo" stay under the list for as long as
  there is something to undo. Moving a project undoes too.
- **Search** (2026-11-27, user's ask): a field at the top of the checklist (`components/checklist-search.tsx`) keeps
  only items where every word appears in the title, note, description or newest summary, project, tags, session names
  or computers, ignoring case and accents (`searchChecklist`). Cmd+F / Ctrl+F on the web and in the desktop app jumps
  to it instead of the page's find; Escape clears it, then leaves it. While searching nothing can be dragged (rank
  badges keep their places in the whole project) and the buttons under the list hide. On a phone: the keyboard's Search
  key, ✕ to clear, and dragging the list hides the keyboard. JS only, no migration.
- **What's skipped:** sessions with no label (the user turned labels off) until an alert carries one, and `agentping
  run` commands.
- **Data:** `checklist_items` (user, project, title, `checked_at`) and `checklist_sessions` (machine + tool + session
  id, the item, the project, the label), no client access; the app reads `my_checklist()` (items with their sessions, computer
  names and each session's newest alert, to open it). Migration `20261123000000_checklist.sql`. The privacy page says
  the computer's own AI tool reads the session's name and summary and the project's open items.
- **App:** the checklist is the home screen (user's call, 2026-11-23). A switch at the top of it flips to the alert
  list ("Alerts (9)" counts open alerts); the app always opens on the checklist, and a tapped notification opens its
  alert on top either way. Both views keep the push and free-alerts notices, and with no computer both show "Set up a
  computer". The alert list keeps its filters, Clear all and the desktop's two panes; the checklist is one column
  (`components/checklist-view.tsx`, `components/view-switch.tsx`; JS only). A round checkbox per item; the row says how
  many alerts it has and whether a session needs you or failed.
- **Zooming in on an item** (`src/app/item/[id].tsx`): tapping an item opens its page with the open alerts from its
  sessions, newest first (`checklist_item_alerts`, up to 200), each opening like it does from the list. Handled and
  archived ones are behind "Show N handled or archived", marked as such (2026-11-24, user's report: every turn of a
  session leaves a handled alert, so the page looked full of duplicates; JS only). Open alerts archive there as on the
  list (swipe, hold, hover; "Archive N open alerts" under them) and archived ones restore. Then
  its sessions; and Check off / Not done yet. Alerts are deleted on their own schedule (7 days on Free, 60 days with a
  seat), so an old item can have sessions and no alerts left; the page says so. The home screen stays the `index` route, so notifications, the
  desktop badge, setup and pending approvals work as before.
- **A newer alert on an item replaces older "finished" ones from other sessions** (user's ask, 2026-11-24, migration
  `20261124060000_checklist_supersede.sql`). A newer alert from the same session already resolved its older ones (§3),
  but work often carries on in a new session ("let's continue our windows installer plan"), and the first session's
  "finished" alert stayed open beside the new one's. Sessions on one item are the same work by the AI's judgment, so
  the item's newest alert stands for it: `checklist_supersede_from_machine` resolves (`resolved_by` `newer`) the item's
  open `finished` alerts from other sessions that are older than this session's newest alert on the item. "Needs you"
  and "failed" from another session stay (that session is still waiting); archived ones are left alone. Replaced alerts
  go to the Archive like any handled alert, so a wrong guess is a tap away (the user keeps finished alerts around in
  case of a misclick). The Worker calls it after recording an alert (in `waitUntil`, after the reply), after a session
  is filed (`/v1/checklist/file`) and after one moves (`/v1/checklist/suggest`), and sends the silent clear push for
  what it resolved (`src/clear.ts`). Only sessions the AI filed take part: a skipped session, or one on a computer whose
  CLI doesn't sort, replaces nothing.
- **Project priority** (2026-11-24, user's ask): by default projects are alphabetical (until 2026-11-24 the one with the oldest open item came first). The person
  drags a project by its header (`components/project-drag.tsx`: a hold of 250 ms on a phone so the list still scrolls,
  at once with a mouse; the others slide aside by the dragged group's height; screen readers get Move up / Move down
  actions; it replaced ↑/↓ buttons on 2026-11-24, user's call); a drop saves the whole order on screen to
  `checklist_project_order` (`set_checklist_project_order`, read by `my_checklist_project_order`; migration
  `20261124040000_checklist_project_order.sql`), so the phone and the desktop app agree. Projects not in it follow in the
  automatic order below the ranked ones, ranked projects that aren't on screen keep their place (Clear checklist doesn't
  lose the order). There's no button back to A–Z (removed 2026-11-30, user's call: A–Z is only the start). The AI never sees it. JS only apart from the migration; no Worker change.
- **Item priority** (2026-11-26, user's ask): inside a project, the person orders open items the same way, by a ⠿ handle
  at the row's left (`DraggableItem` / `useItemDrag` in `components/project-drag.tsx`, sharing the list's edge scrolling;
  at once with a mouse; Move up / Move down for screen readers). Since 2026-11-26 (user's report: confusing on a phone, the
  handle too small to hit) a phone picks the item up by holding **anywhere on the row**, the handle only showing it can
  move; the dragged row is outlined and says the place it would land in ("→ #2"), and the line above the list explains
  ranking until something is ranked, or with #1 / #2 / #3 / None on the
  item's page (`PriorityChips`). A drop ranks every open item of that project as shown, so the first three carry a gold,
  silver and bronze badge (`RankBadge`; colors `rank1`–`rank3` in theme.ts) and nothing jumps afterwards. One list of item
  ids for the account, highest first: `checklist_item_order` (`set_checklist_item_order` keeps only the person's existing
  items, deduplicated, at most 500; `my_checklist_item_order`; migration `20261126000000_checklist_item_priority.sql`).
  Unranked open items follow oldest first (so the AI's new items never jump above ranked ones), checked items stay at
  the bottom and keep their id in the list (reopening brings the rank back), "Clear item priorities" under the list
  goes back, and moves undo with Cmd+Z. A merged-away item's rank is lost; the surviving item keeps its own. The AI never
  sees it. JS only apart from the migration; no Worker or CLI change.
- **Renaming** (user's ask, 2026-11-24, migration `20261124050000_checklist_rename_and_move.sql`): the person renames an
  item on its page (`rename_checklist_item`; tap the title or Rename, Return saves, Escape cancels). `renamed_at` marks
  the title as theirs: the AI never rewrites it (joins only touch the description), and a merge keeps the kept item's
  own title, else the newest renamed one in the group, over the AI's.
- **A session that moves on** (user's ask, 2026-11-24, same migration): a session used to be filed once and stay on its
  item for good, so one that finished item A and then went on to B in the same conversation kept B's alerts under A and B
  never got an item. Now the review after each finished turn (above) also answers `work`: `same` (follow-ups, fixes,
  tests, a quick question about it: "when unsure, same"), another open item's id, or `new` with a title and
  description. A CLI that can sends `X-Agentping-Checklist-Review: done,move` (`done` alone gets the old review), and its
  review job carries the project's other open items; it posts `move` with the done judgment (which is about the item
  left, so it's applied first) to `/v1/checklist/suggest` (`checklist_move_from_machine`). The session moves from the
  reviewed turn on (its latest alert at or before the review was handed out): `checklist_sessions.item_since` starts its
  stretch on the new item, and `checklist_session_history` keeps each earlier stretch (item, from, until), so the item
  left keeps the earlier alerts and lists the session with `moved_at`. Every item's alerts come from
  `checklist_item_events` (current stretch + history), used by `my_checklist` and `checklist_item_alerts`; merges move
  history rows too. Because checking A off and carrying on with B is the usual way it happens, for such a CLI a session
  on a checked item is reviewed too, once a finished turn comes after the check (`item.checked` in the job; no done
  suggestion then). Same allowance as other reviews (one per session per 3 minutes, 200 a day). Alerts from inside the
  reviewed turn that came before its finished alert (a needs_input) stay with the item left. Tried with the real Claude
  Code (Opus, the default model) on four made-up sessions: new work, an open item, a follow-up and a quick question, all
  four right, ~3.5 s each (`checklist_review_real_test.go`, by hand).
- **One big session, several items; a medium one, one** (user's ask, 2026-11-24, migration
  `20261124080000_checklist_earlier_work.sql`): a long session sorted late (its first alert, or a re-sort after Clear
  checklist) used to get one item whose description was widened to cover everything it had done. Three changes:
  - **What counts as one item**, the same rule in the sort and review prompts: the work of one request and everything
    that follows from it (bugs found on the way, tests, polish, review fixes, deploying, questions about it) is one
    item, however long. Separate work is something the person asked for in a prompt of its own and would check off on
    its own. Descriptions are never widened to take in different work; that is another item.
  - **The AI reads every prompt**: besides the conversation (first prompt + latest exchanges, 16,000 characters), the
    sort and the review get `prompts`, every prompt the person typed, numbered and whole (user's call: not cut), with
    secrets redacted. Past 60,000 characters the middle prompts are left out, numbers kept (`promptsForAI`).
  - **Earlier pieces on the first sort**: the answer carries `current_from_prompt` and `earlier` (at most 3, oldest
    first: an open item's id or `new` with a title and description, `first_prompt`, done and why). The CLI turns prompt
    numbers into the times those prompts were typed (from the log) and posts `since` + `earlier` with the filing
    (`earlierWork` drops pieces out of order, at or after the current work, or naming the current item).
    `checklist_file_earlier_from_machine` makes or joins each item, gives it a `checklist_session_history` stretch (the
    first from the session's start, each up to the next piece's start, the last up to `since`), suggests done where the
    AI said so, and starts the session's current item at `since`. Only on a session's first filing (none with history
    already). After that, the review's moving on covers later work. `clear_my_checklist` now also resets `item_since`.
  **Cut by turn** (2026-11-24, migration `20261124120000_checklist_earlier_work_by_turn.sql`): a real test (a session
  run while the computer couldn't reach the server, its alerts sent together afterwards) put every alert on the current
  item, because alerts were compared by when they reached the server. The CLI now also sends each piece's `turns` and
  `current_turns`: the ids its alerts carry (a Claude Code turn is its prompt's time, a Codex turn the id from its log's
  `task_started`). Each stretch starts at the first alert the server got from that piece's turns or a later piece's,
  whenever it arrived; a "needs you" alert counts for its turn (`checklist_turn_of`); a piece with no alert yet starts
  after the session's last one. Without turns it still cuts by time. 17 pgTAP (`checklist_earlier_work.test.sql`), go test; real sessions by hand with
  `AGENTPING_REAL_SORT=list|<id>,… go test -run TestSortRealSessions -v .` (sends nothing).
- **Later, maybe:** move a session to another item by hand or merge two items, a checklist in the desktop panes.

## 3c. Session names (2026-11-24)

Claude Code and Codex name a session after its first prompt, so lists and alerts fill with names like
"Users/me/.config/google-play/service-account.json <<…", "continue" or three threads called "Guardian review". The
checklist's AI already reads each session's conversation on the computer, so it names the session too (user's call,
2026-11-24). Code: `cli/names.go`.

- **Where the name comes from.** The checklist job's answer has a `session_name` (2 to 6 words, the feature, fix or
  question). A session that gets no checklist job (sorted already, or `checklist-ai off`) is queued for a name-only
  question from the flush, on the person's default model, the same way. It is asked again once the session has more than
  doubled its prompts (and 3 more at least) and the name is half an hour old, and is told the current name, which it
  keeps when it still fits. Every naming is logged in `names.log`; the computer keeps names in `names.json` (30 days).
- **Where it shows.** Every later alert from the session carries it (phone, email, this computer's notifications), the
  server renames the session's earlier alerts (`POST /v1/sessions/name` → `rename_session_from_machine`, migration
  `20261124010000_session_names.sql`; only the computer that ran the session, and only its own events), and it is
  written into the tool: a `custom-title` line in Claude Code's log (what `/rename` writes; `/resume` and the Claude
  desktop app's sidebar read it), and Codex's own `thread/name/set` through `codex app-server` (its index and database).
  The desktop app takes a title from the log only while the session is open: it picked ours up within seconds for an
  open session and not for an idle one, so a later naming writes again while the app's record (`titleSource`, `title`
  in `~/Library/Application Support/Claude/claude-code-sessions/**`, read only) still shows another title.
- **A name the person chose is never replaced, and wins on alerts:** a Claude Code `custom-title` that isn't ours (from
  `/rename`), a desktop-app title whose `titleSource` isn't `auto` (typed by the person, or set by a tool), and a Codex
  thread renamed after Codex named it (more than one line for it in `session_index.jsonl`, the newest not ours).
- **Switches:** `agentping config set session-names off` (no naming at all) and `rename-sessions off` (names on alerts
  only; Claude Code's and Codex's titles left alone). `alert-details off` turns naming off too, since alerts then carry
  no names.
- Codex alerts now use Codex's own thread name before a name of ours exists, instead of the first prompt.
- **The VM panel (2026-11-24).** A session the panel found on disk follows the tool's title by itself, but a chat
  started in the panel (`sessions.session_id` ≠ `provider_session_id` in `~/.cloudcli/auth.db`) keeps the panel's own
  name, the first four words of its first message, so our `custom-title` never reached its sidebar. The CLI now writes
  the name into that row's `custom_name` through the `sqlite3` command (before the log line, so the panel's refresh on
  the log change finds it), only while the panel's name is automatic: unset, "Untitled …", the first four words of one of
  the first three prompts, or a name we wrote (`panel_wrote` in names.json). The update is conditional on the name read,
  so a rename at the same moment wins. Any other panel name is the person's: it's kept, wins on alerts, and stops the
  tool's title being written too. A session named before this catches up on its next alert. No `sqlite3` (most
  Windows VMs) means no panel write. `rename-sessions off` leaves the panel alone.

---

## 4. Channels

Every channel is a row in `channels` with an `address` and a `verified_at`. **Nothing is sent to an unverified
destination**, and every channel has an opt-out that works without logging in.

### 4.1 Email (phase 1): Cloudflare Email Service
- **Sending:** `send_email` binding in the Worker (`env.EMAIL.send({ from, to, subject, text, html })`), called from
  the `deliver` queue consumer. Sending to arbitrary recipients needs **Workers Paid** (already required).
  Email Sending is in **beta**; keep the sender behind a small interface so we can swap providers if needed.
- **Domain:** must use Cloudflare DNS. Onboarding under *Email Service → Email Sending* adds the SPF, DKIM, DMARC and
  bounce (`cf-bounce` MX) records. Send from a subdomain (`alerts@notify.pingback.dev`) so alert reputation is
  separate from account mail.
- **Account mail too:** point Supabase Auth's custom SMTP at Cloudflare Email Service's SMTP endpoint so magic links
  and alerts come from one provider.
- **Verification:** add an address → email with a one-time link (token hashed in DB, 24h expiry) → `verified_at`.
  The account's own sign-in email can be marked verified automatically.
- **Off by default (2026-11-05):** the app's push (and, later, desktop notifications) is enough for most people, so
  a new account's email channel is created verified but disabled. The app's Settings has an "Also email me" switch
  (`set_email_alerts`, which also undoes a one-click unsubscribe). Accounts from before keep what they had.
- **Deliverability:** plain, short, consistent template; `List-Unsubscribe` + `List-Unsubscribe-Post` one-click
  headers (required by Gmail/Yahoo for bulk senders); subject includes machine + project so threads group
  sensibly; feed bounces/complaints (Email Sending events → Queue) back to disable the channel.
- **Cost:** 3,000/mo included, then **$0.35 per 1,000**. A heavy user (~1,500 alerts/mo) ≈ $0.50/mo.
- **Caps (2026-11-05):** email is the one channel we pay per message for, so each user gets at most **200 alert
  emails a day and 2,000 a month** (UTC; each address counts), however many seats or machines. A seat's email then
  costs us at most ~$0.70/mo, even if a paying user points a script at their machine token (the alert rate limit,
  600/h, would otherwise allow ~430k emails a month ≈ $150). `claim_emails` counts them in `channel_usage` (kinds
  `email` per month, `email_day` per day) on the first send; retries aren't counted again. Past a cap only email
  stops: push and the app's list go on, and the last email before the cap says so. If the database can't answer,
  no email goes out. Invite emails have their own limit (`create_org_invite`); sign-in codes are limited by Supabase
  Auth's rate limits.

### 4.2 WhatsApp: dropped for now (2026-11-02), kept for reference
The schema still allows `whatsapp` channels and its usage counter; nothing sends them. Remove or revive later.

- **Prerequisites (start now, they take days–weeks):** Meta Business account + **business verification**, a dedicated
  phone number for the WhatsApp Business account, display name approval, and **pre-approved message templates**
  (utility category), e.g. `session_finished`, `session_needs_input`, `session_failed`, `verify_code`.
- **Opt-in + verification:** the user enters their number → we send a `verify_code` template → they type the code
  in the dashboard. That doubles as the explicit opt-in Meta requires.
- **Opt-out:** inbound webhook; `STOP` (or blocking the number) sets `opted_out_at`. Replies otherwise get a fixed
  "this number only sends alerts" answer.
- **Cost (the constraint):** Meta charges **per delivered template message** (per-message pricing since July 2025),
  varying by the recipient's country, roughly **$0.001 to ~$0.05**. Utility templates inside an open 24h customer
  service window have been free, but sources say that changes from Oct 1, 2026. **Always check Meta's current rate
  card** before changing quotas.
- **Therefore:** WhatsApp is **Pro-only with a monthly allowance** (start at 100/mo, tune per country cost so
  WhatsApp spend stays ≤ ~$1.50/user/mo), default event types `needs_input` + `failed`, and a clear in-dashboard
  counter. When the allowance runs out, fall back to the user's other channels and say so once; never silently drop.
- **Throughput:** Cloud API handles ~80 msg/s per number by default (upgradable); the queue smooths spikes.

### 4.3 iMessage (phase 2): sent from the user's own Mac
There is **no official API for businesses to start iMessage conversations** (Apple Messages for Business is
customer-initiated only). Third-party iMessage APIs (Sendblue, LoopMessage, Blooio) run Mac farms, cost ~$30–300/mo
per sending line with daily contact limits, and can be blocked by Apple, so they don't fit a $6 product at scale.

**Design:** when the source machine is a Mac, the CLI delivers iMessage **locally**:
1. The hook calls `POST /v1/events` as usual (server still does dedupe, rules, history).
2. If the user has a verified iMessage channel bound to this machine, the response includes
   `{"local": [{"kind": "imessage", "to": "+63…", "text": "…"}]}`.
3. The CLI runs `osascript` to send through Messages.app to that handle. No server cost; the text never needs to
   leave the machine (it could even be built locally).

Constraints and open risks:
- Only works when **the machine running the session is a Mac** signed into Messages. Linux/Windows sources fall
  back to the user's other channels.
- First send triggers the macOS Automation permission prompt ("agentping wants to control Messages").
- **Unverified: whether a message to your own number/Apple ID makes your iPhone buzz.** It may appear silently as
  sent by you. **Spike this first** (phase 2a). If self-messages don't alert, options are sending to a second
  handle the user owns, or dropping iMessage in favour of WhatsApp/apps.
- Verification: the CLI sends a code via iMessage; the user types it in the dashboard.

### 4.4 Native apps (phase 4)
The Phase 0 spike (Expo app + Expo Push) stays in `apps/mobile` and becomes the iOS/Android channel; Tauri adds
macOS/Windows toasts over a hibernating WebSocket on the user's DO. Push is free per message, so apps become the
unlimited option. See §9 for the App Store billing constraint.

**Agent Ping's own sound (2026-11-11)**: the system's default sound was easy to miss among other apps, so phone
pushes play `agentping.wav`, two rising bell notes (E6, B6), rendered by `apps/mobile/assets/sounds/src/make.py` and
bundled by the expo-notifications plugin's `sounds`. The Worker sends `sound: "agentping.wav"` (iOS; an app without
the file plays the default sound) and `channelId: "alerts"` (Android, where a channel's sound is fixed when it's
created, so the old `default` channel couldn't take it). An Android app older than the `alerts` channel shows these
on Expo's fallback "Miscellaneous" channel, without heads-up, so deploy the Worker only once the Android build with
the channel is out. Computers still play the system sound.

**Alerts on the computer the session runs on (2026-11-05)**, before any Tauri app: the CLI shows every alert it
sends (hook or `agentping watch`) as a local notification too, with no server round trip. On by default;
`agentping config set desktop-notifications off`. A turn shows once (a claim file per turn in `shown/`, since the
hook and the watcher report the same turn), one notification per session (a new one replaces it), and it's taken
away when the session is resolved. The title is the push's without the computer's name; the subtitle says
"Claude Code in iTerm (window 1, tab 2)". Nothing local goes to the server.
- **macOS**: `cli/macnotify`, a small Swift app ("Agent Ping", `com.agentping.notifier`, LSUIElement, signed with
  the Developer ID and notarized since 2026-11-06), embedded zipped in the darwin builds and unpacked to `~/Library/Application Support/Agent Ping` by
  `install` (which asks for permission). It attaches the session's app icon, and a click brings the session back:
  iTerm by session id and Terminal by tty (AppleScript; macOS asks once for Automation), the tmux pane, the Claude
  desktop app's `claude://code/continue` link, else the app is brought forward. Editors (VS Code, Cursor) only come
  forward; picking the window needs Accessibility. Its ad hoc signature tied permission to the build, so each
  changed notifier asked again; the Developer ID keeps it across releases (the switch itself asks once).
- **Windows**: toasts through Windows PowerShell's WinRT access (no cgo) under a registered AppUserModelID
  (`AgentPing.Pingback`), with the terminal's icon. A click opens `agentping-pingback://focus/<key>`, run as
  `conhost --headless agentping focus`; the key names a record in `toasts/`, so a web page can't make it open
  anything. It brings the session's top-level window forward (the root owner of its own console or an ancestor's,
  which is Windows Terminal's window, else the first ancestor with a window) or opens the Claude desktop link.
  PowerShell starts with a hidden console and not `detach()`, without which it exits 0 having run nothing, so no
  toast ever showed until a real PC showed it (§5).
- **Linux**: `notify-send`, no click action.

**Holding notifications (2026-12-11)**: another app on the computer can hold them back while the user shouldn't be
interrupted (the SmartBreak Mac app while a flashcard or LeetCode problem is open) and have them shown together at a
break. `agentping hold SECONDS` (at most 3600; quiet, since the app calls it every ~30 seconds with 90 to keep holding)
writes the end as unix seconds to `hold-until` in the config folder; `agentping hold off` removes it and shows every
held alert at once; `agentping hold` (or `hold status`) says whether it's held, until when and how many wait
(`cli/hold.go`). Every notification goes through `showDesktop` (`hold.go`; the platform files have `showDesktopNow`),
which while held saves the alert to `held/<id>.json` instead: one per session or other-computer alert, so a newer one
replaces the older. `removeDesktop` (the user went back to the session, or the alert is gone elsewhere) deletes the held
file too. A hold whose app stopped refreshing it ends by itself: `agentping watch` checks on every tick and shows what
was held once it has run out, as does the next notification. Only notifications here wait; what goes to the server,
the phone and email is unchanged.

**Alerts from the account's other computers (2026-11-21)**: a computer's own notifications never leave it, so a
session on another computer (a Mac mini, a VM) reached the phones and nothing else, and someone at their laptop only
found out by picking up the phone. Now `agentping watch` asks `POST /v1/alerts/elsewhere` (`alerts_elsewhere`, migration
`20261121000000`) with the cursor from its last answer and the alerts it is showing, and gets the other computers' open
alerts sent since, plus which of the ones it shows are open no longer; it shows the first and takes the second away
(`cli/elsewhere.go`, state in `elsewhere.json`). On by default; `agentping config set other-computers off`, and off
with `desktop-notifications`.
- Polling, not a push: every 15 seconds while the account has another computer, every 10 minutes while it has none
  (the answer's `poll_s`), so an alert shows up to 15 seconds after the phone's. The hibernating WebSocket above would
  make it instant and is still the plan if this gets used.
- Only what was sent: events are recorded even when the user's rules kept them from going out, so the query applies
  the same rules ("finished" off, muted projects), and without a seat answers nothing once the month's free alerts
  are used up. The first question gets a cursor and no alerts, so turning it on never shows a backlog; a computer that
  slept gets what is still open from the last 24 hours (20 at most).
- The title names the computer ("⏳ mac-1 needs you"), as the phone's push does. A click opens the alert's link when
  it is a web address (claude.ai, a panel, a viewer); `claude://` and other app links point into the other computer,
  so those and alerts with no link bring the Agent Ping desktop app forward when it is installed. A click doesn't
  handle the alert, like opening it on the phone doesn't (§3): it goes when it's handled at its own computer or
  archived anywhere.

**The desktop app (2026-11-05)**: notifications vanish with a click, so `apps/desktop` keeps them, like the phone
app does. It is the phone app's own screens: `apps/mobile` builds for the web (`npm run export:web`), and Tauri 2
wraps that build in a window, so nothing is written twice. On the web the app swaps its phone-only parts through
`.web.ts` files (session in plain localStorage, no push, no clear task, browser confirm dialogs), and from 760px
wide it shows the list and the selected alert side by side, with Archive / Restore on hover. With no push to wake
it, it reloads every 15 seconds (always in the desktop app, only while visible in a browser tab). Tauri adds a menu
bar / tray icon with the count of alerts not yet handled (also the Dock badge on macOS), Open at Login, close to the
tray, one instance, and opens session links (`claude://` included) with the system. It doesn't notify: the CLI does. (since 2026-11-21 for the other computers' alerts too, above).
The macOS app is signed and notarized, and the Windows app and CLI are signed (below). Windows is built and started on GitHub's runner (`desktop-windows.yml`). On a PC
(2026-11-06) it installed silently and signed, started, a second launch exited, and closing a window left it running in
the tray; the tray menu and Open at Login haven't been clicked yet.

Distribution (2026-11-06): the install one-liner offers the app after `agentping install` (yes by default; already
installed means update; `AGENTPING_DESKTOP_APP=1|0` answers for scripts), and `agentping desktop-app
install|uninstall|status` does it later; `agentping uninstall` removes it too. `cli/release.sh` puts it next to the
CLI in agent-ping.com/dl/, checked by the same SHA256SUMS: `agent-ping-desktop-macos.zip` (universal, built on the
release Mac, unpacked with `ditto` into /Applications, or ~/Applications when the user can't write there; an older ~/Applications copy moves over, its Open at Login agent with it) and
`agent-ping-desktop-windows-x64-setup.exe` (the NSIS installer from the newest passing `desktop-windows.yml` run,
which must have the release commit's desktop sources; run with `/S`, per user, no admin prompt, and only after its
signature checks out, since `SHA256SUMS` comes from the same host). The CLI downloads it itself rather than sending people
to a browser, because downloads a program writes aren't quarantined (macOS) or marked as from the internet (Windows). A
download button on the website is still to do. No Linux build. On Windows, uninstalling also deletes the app's data
folder, which holds its sign-in, and its `HKCU\Software\agentping` key; the silent uninstaller leaves both.

Uninstalling on macOS (2026-11-06): `agentping desktop-app uninstall` stops the app with a signal, by its path (no Automation
prompt, and a test's throwaway home can't reach the real app), deletes the bundle, then what it keeps in `~/Library`:
`WebKit/com.agentping.desktop` (its `localStorage`, which holds the sign-in), `Caches`, `HTTPStorages`, `Application Support`,
`Preferences`, `Saved Application State` and Open at Login's `LaunchAgents/Agent Ping.plist`. The CLI's notifier stays. With
`AGENTPING_HOME` set the CLI doesn't look in `/Applications`, so tests are safe on a Mac with the real app. `cli-macos.yml` also
runs the published app and a real web view on GitHub's Mac runner and looks for leftovers by name and by content
(`test/macos-app-data.sh`, CI only, since it deletes the real thing). There the published app, not signed in, made only the
`WebKit` and `Caches` folders, and a token set in `localStorage` reached `LocalStorage/localstorage.sqlite3-wal` under
`WebKit/com.agentping.desktop`. An app dragged to the Trash keeps its data, as any Mac app does: the CLI then says it isn't
installed and removes nothing.

macOS signing (2026-11-06): `cli/macsign.sh`, sourced by `release.sh` and `macnotify/build.sh`, signs with the
"Developer ID Application" certificate in the login keychain (hardened runtime, secure timestamp) and notarizes with
the App Store Connect API key (`notarytool`), stapling each .app. That covers the desktop app (Tauri signs it,
`APPLE_SIGNING_IDENTITY`), the notifier and the darwin CLI binaries (bare binaries can't be stapled; Gatekeeper looks
them up online). Without the certificate they refuse to build; `MACSIGN=adhoc` makes an ad hoc build for local use.

Desktop updates (2026-11-06): the app checks `agent-ping.com/dl/latest.json` 30 seconds after starting and every
hour (every 6 hours until 2026-11-24), downloads a newer version in the background, and installs it once its window isn't in front, then restarts (a
window that was closed stays closed: a marker file, with the window starting hidden). A copy running from a `target`
folder never updates. Updates must be signed with the updater key, whose public half is in `tauri.conf.json`; the
private half is only at `~/.config/agent-ping-release/updater.key` on the release Mac, and `release.sh` signs both
platforms there, so GitHub never has it. Lose it and installed apps can't update, so keep a backup. The version is
one line, `version` in `src-tauri/Cargo.toml`; `release.sh` refuses to publish changed app code under a version
already published, because nobody would get it. It also refuses `MACSIGN=adhoc`, since installed CLIs reject unsigned
updates. Copies before 0.2.0 have no updater, so those people re-run the one-liner once. Verified on macOS with real
builds: 0.1.9 replaced itself with 0.2.0 and restarted, and a tampered download was refused and left it running.

Windows signing (2026-11-06): Azure Artifact Signing, Superbullet, LLC's account `SuperbulletAI-sgining` (East US,
`https://eus.codesigning.azure.net/`), Public Trust profile `AgentPing` (subject: Superbullet, LLC, Newark, Delaware,
US), so SmartScreen and Smart App Control accept it and the publisher reads "Superbullet, LLC". `desktop-windows.yml`
signs the app, installer and uninstaller through Tauri's `signCommand` (`apps/desktop/scripts/win-sign.ps1`: signtool
with Microsoft's dlib), signing in to Azure with GitHub's OIDC token (Entra app `agent-ping-github`, trusted for
`main` of Froredion/agent-ping only, with the Certificate Profile Signer role on that profile; repo variables
`AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID`), and fails unless both carry a valid, timestamped
Superbullet signature. `release.sh` signs the two Windows CLI .exe files on the release Mac with jsign and the
person's `az login`. The signatures are timestamped, so they outlive Azure's few-day certificates.

---

## 5. Install & onboarding

```bash
curl -fsSL https://agent-ping.com/install.sh | sh
```
```powershell
irm https://agent-ping.com/install.ps1 | iex
```

The script:
1. Detects OS/arch and downloads the matching `agentping` binary from R2 into `~/.local/bin`
   (or `%LOCALAPPDATA%\agentping`), verifying a SHA-256 checksum (and later a signature).
2. Runs `agentping login`, a **device-code flow** like `gh auth login`:
   - CLI calls `POST /v1/device/code` → gets `user_code` + `device_code`.
   - Prints `Open https://agent-ping.com/activate and enter WXYZ-1234`, and opens the browser if possible.
   - The user signs in (Supabase Auth, magic link via Cloudflare Email Service) and approves, confirming the
     machine name (default: hostname).
   - CLI polls `POST /v1/device/token` with a token it made itself (so a poll whose reply was lost can be repeated)
     and a `machine_key` from the hardware id (so signing in again from the same computer reuses its machine and
     replaces the old token) → receives its **machine token**, stored in the OS keychain
   - With `--email` (asked once, then remembered), the account's phones get "Approve <computer>?" with the code;
     tapping it opens Approve in the app with the code filled in. `/activate` stays the fallback and remembers the
     browser's sign-in.
     (macOS Keychain / Windows Credential Manager / libsecret), falling back to a `0600` file.
   - **Adding a computer from the app needs none of that.** The signed-in app gets a single-use pairing code
     (`get_pairing_code`, one hour, the same code until it has under 10 minutes left) and shows a link,
     `agent-ping.com/add#CODE`, to share or email to yourself. The page detects the OS and shows the command with the
     code in it: `… install.sh | sh -s -- CODE`, or `$env:AGENTPING_PAIR='CODE'; irm … | iex`, since `iex` takes no
     arguments. `agentping login --pair CODE` sends it with `POST /v1/device/code`, and `redeem_pairing_code` spends
     it and approves that device code, so the rest is the path above. The link holder is trusted, so two things
     stand in for the approval: the account's phones get "<computer> connected", and the terminal names the account
     it joined (a link from someone else connects to *their* account). A wrong, used or expired code changes nothing
     and the CLI asks for approval instead. If the app can't get a code, it shows the plain command and Approve step.
   - **QR code (2026-11-06).** Where stdout is a terminal, `login` draws `verification_uri_complete` as a QR (`cli/qr.go`,
     always black on white) and doesn't open a browser, which would cover it. The phone scans, because a computer can't:
     a QR on the phone would point the wrong way, so the pairing link stays for getting the command onto the computer.
     It's an ordinary https link, so the phone's own camera works. With the app installed, a universal link / app link
     (`.well-known/` in `apps/web`, `ios.associatedDomains` and `android.intentFilters` in `app.json`) opens
     `src/app/activate.tsx`, which keeps the code through sign-in and lands on Approve. Without the app it's the
     `/activate` page. `setup.tsx` also has a scanner (`scan.tsx`) that accepts only this one link. Approve still asks
     for the code to match the terminal, so a QR someone sent you can't connect their computer unseen.
3. Detects Claude Code and Codex and **merges hooks idempotently** into
   `~/.claude/settings.json` and `~/.codex/config.toml`, keeping a `.bak` of the file as it was before the first install.
   A `config.toml` that isn't valid TOML is left alone, as is one the edit would break: Codex won't start on a bad config.
   `agentping uninstall` reverses it, and says what it leaves: the program, its settings and this computer's sign-in.
4. Installs the `watch` daemon (§3), unless `--no-watch`.
5. Sends a test message to the account email: "🎉 MacBook-Pro is connected."

Install scripts are open source and short enough to read; document `curl … -o install.sh && less install.sh`
(Windows: `irm … -OutFile install.ps1`, then `powershell -ExecutionPolicy Bypass -File .\install.ps1`, since the
default policy won't run a local script).

Passwords (2026-11-06): the only account that signs in with one is App Review's, but Auth's signup takes a password from
anyone, and it survived the real owner's first sign-in by code, which was an account takeover. Confirming an address now
wipes any password set before it (migration `20261106060000_passwords_die_on_confirm.sql`). Test users made through the
admin API need their password set after creating them, because Auth confirms them in a second step.

No passwords at all (2026-11-20, migration `20261120000000_safer_approval.sql`): the wipe above only worked while the
project's "Confirm email" setting stayed on, and a password set later by someone who held a session survived "sign out
everywhere". A trigger on `auth.users` now refuses every password except App Review's, whatever Auth's settings are.
Tests sign in with the emailed code, which the admin API hands over (`/auth/v1/admin/generate_link`). The sign-in code
itself is Auth's setting, not ours: keep it at 8 digits or more and 10 minutes or less in the dashboard (Auth limits
guesses per IP only, so a 6-digit code that lasts an hour can be guessed from many addresses).

Approving shows who is asking (2026-11-20, same migration): anyone who knows an email can make that account's phones
show the approve notification, and anyone can send an `/activate?code=` link. So nothing the requester writes is shown as
fact any more. The Worker cuts the computer's name down to what a name looks like (`cleanHostname`, 64 characters) and
records roughly where the request came from (`device_codes.requested_from`, Cloudflare's city and country). The push
has a fixed title ("Approve a new computer?") and quotes the name as the computer's own claim. Both approve screens ask
`device_code_info` before approving and show the platform, the name, where and how long ago; the app no longer takes
the name from the link or the notification. This makes a request that came out of nowhere look like one; it is still
two taps for someone who ignores it (typing the code for requests opened from a link was left out, to keep approving
from the phone quick).

Wrong codes are counted (2026-11-20): ten wrong codes in ten minutes lock that account's approvals and lookups for the
rest of the ten minutes (`approval_failures`). A wrong code now answers 400 with the same body as before without
raising (`response.status`), because a raise would roll the count back.

Pairing links ask first (2026-11-06): anyone can send a link, and whoever made it would receive the computer's alerts,
so `login --pair` looks the account up (`POST /v1/pair/preview`, which doesn't spend the code), names it and needs a y.
No answer counts as no.

Keeping the CLI current (2026-11-06, `cli/update.go`): `agentping watch` reads `dl/SHA256SUMS` once an hour (once a day until 2026-11-24; first look at a
random 1 to 31 minutes after it starts) and installs the release described by the signed `SHA256SUMS` when its serial is
higher than its own. Publishing an older build changes nothing, including a stale `public/dl/` deployed from another
checkout; to roll back, release the older code again, which gives it a new serial. `agentping update [--check]` does the same by hand,
and `agentping config set auto-update off` turns the background part off. Development builds never update.
- `SHA256SUMS` carries the release's version and serial and is signed (`SHA256SUMS.sig`, Ed25519, `cli/manifest.go`)
  with `~/.config/agent-ping-release/release-signing.key`, which isn't on the site, so a compromised site can't push code
  to any platform, Linux included, or bring back an old release. Lose the key and no installed CLI can update: keep a
  backup. What the site does still control is the install scripts, so a compromised site can reach new installs.
- A download must match `SHA256SUMS`, carry our code signature (macOS: Developer ID team K23SS8W4NZ; Windows: Authenticode
  from Superbullet, LLC; the desktop app too) and answer `version` with what `SHA256SUMS` promised, or the old binary
  stays. The Windows check needs a positive answer from the script on Windows, because
  PowerShell started without a console exits 0 having run nothing (found on a real runner).
- The swap is a rename beside the binary, so a hook starting at that moment gets one version or the other. Windows
  renames the running exe aside first, which takes two renames: the path is missing for 2 to 3 ms, and a hook starting then
  fails (9 of 3,414 in a tight loop on a real PC). No atomic replace exists over a running exe, not even POSIX-semantics
  rename. The watcher catches a `finished` that's missed. What's moved aside goes at the next watcher start.
- The new binary then adds hooks the release introduced (`update --refresh-hooks`), only for a tool that already has
  some of ours. It also rewrites Codex hooks in the old form PowerShell couldn't parse (the user has to trust them again in
  `/hooks`) and an old Run value. Any other hook that changes arguments or is removed still needs `agentping install`.
- launchd and systemd restart the watcher when it exits; on Windows, or without a service, it starts the new one itself.
- Computers without the watcher (`--no-watch`) don't update by themselves; `agentping doctor` says when they're behind.
- There's no staged rollout: a bad release reaches everyone within about a day, so test a release before deploying it.

Windows specifics (tested on Windows 11, PowerShell 5.1, 2026-11-04):
- Claude Code runs hook commands in **Git Bash**, so the hook is `"C:\…\agentping.exe" hook claude …` in bash quoting.
  Codex runs `notify` as an argv list, no shell.
- `install.ps1` runs in its own scope (`irm | iex` leaves nothing in the caller's session) and edits the user PATH
  in the registry raw, as `REG_EXPAND_SZ`, so `%USERPROFILE%\…` entries stay unexpanded.
- The Codex desktop app sets its own `notify` (`codex-computer-use.exe turn-ended`), so `agentping install` chains
  it (§3). Its program also rewrites `notify` each time it starts, wrapping whatever it finds in `--previous-notify`;
  `install` keeps that wrapper and `uninstall` unwraps it. Tried with the real program, not yet inside the real app.
- **Codex runs `hooks.json` hooks through PowerShell**, so on Windows they're written as `& 'C:\…\agentping.exe' hook
  codex …`; a quoted path followed by arguments is a parse error there. It costs about 340 ms a hook, against 97 ms.

What a full test on a real PC changed (2026-11-06; five test agents, then an independent re-run against the fixes):
- **PowerShell never goes through `detach()`** (toasts, a chained notify script): with no console it exits 0 having run
  nothing. `TestToastForReal` replaced that start and passed for as long as no toast ever showed, so `TestRunPowerShellReallyRuns`
  and `TestToastThroughTheRealStart` now use the real one.
- **One flush at a time** (`spool.lock`): a rename isn't an exclusive claim on Windows (two processes can both succeed, and a
  third can't read the file meanwhile), which lost 5 of 96 alerts for good and sent 46 extra at 12 hooks at once. A read
  error doesn't count as sent, a sent file a scanner is holding is tried again for a second before giving up, and a send that
  can't use the spool (disk full) is cleaned of secrets like any other. The watcher retries the spool every 30 s; nothing
  else would until the next alert.
- **Batch files**: `run` and `--chain` quote for cmd.exe the way Rust's standard library does (`batchCommandLine`), because
  Go's quoting let `&` in an argument run as a command, and the chained payload holds the model's reply. A batch file in
  the current folder with no `.\` stays refused, as Go does: `npm` in a repo shouldn't find the repo's `npm.cmd`.
- **Late resolves**: the watcher sees a prompt up to a poll late, and resolving then cleared a "needs you" a hook had sent
  since, with its phone notification. It now skips the resolve when the session's marker is newer than the prompt. Lines
  no person typed (`<task-notification>`, `isMeta`, a `turnOrigin` other than human) no longer count as coming back.
- **Reading logs**: through `os.OpenInRoot`, whose handles share delete, since `os.Open`'s blocked tools from renaming or
  deleting a log for up to 375 ms. It reads further back than 4 MB when no prompt is there, up to 256 MB, because the
  longest turns were invisible and the hook lost its turn id. The watcher waits ten times as long as a log took to read
  before reading it again, so a very long turn stays under a tenth of a core. A log it couldn't open is tried again, not
  remembered as read. NULs or a BOM before a line don't cost the line.
- **The Run value** is `conhost --headless "…\agentping.exe" watch --detach`, because starting a console program outside a
  console opened a full Windows Terminal window at each sign-in. `status` and `doctor` count it as working only if the
  program it names exists.
- `install.ps1` renames a running `agentping.exe` aside, since `Move-Item` over it failed on every upgrade with the watcher
  running, which is every upgrade.
- `isTerminal` asks `GetConsoleMode`: `os.SameFile` says a console and NUL are the same file, so a real console never
  counted, and Windows got neither login's email prompt nor `install`'s re-login.
- `agentping run`: Ctrl+C reaches the child, agentping waits and returns its code, and no alert goes out since the person
  is there. A job object takes the child and what it started down with agentping if it's killed, and is lifted when
  the child ends, so anything left running on purpose stays.

What the independent re-run caught in those fixes, each now with its own test:
- A watcher from when the CLI was called pingback answers `pingback watch`. `stopWatcher` has to accept that (not
  `watcherVersion`, which means this CLI's watcher is running), or the upgrade can't stop it, can't take the port and can't move
  the old config folder. Tests with a current binary pretending to be old passed; only a build of the old source showed it.
- `sessionWindow` looks at other consoles only when this process's stdin, stdout and stderr aren't one, since that means
  leaving its own: in a plain pseudo console (VS Code's terminal, SSH) `agentping test` printed nothing.
- `validTOML` parses TOML 1.1, as Codex does. On 1.0 it refused files Codex runs and said Codex wouldn't start.
- Waiting for the watcher to answer counts time, not tries: each try takes 2 s when a program holds the port and says nothing.
- `isOurs` looks at what the command runs. Anywhere in the line, it deleted `grep pingback-notify /var/log/app.log`.
- A hook on a network path is written with forward slashes: Git Bash collapses `\\` before bash sees it, even single quoted.
- Codex notify skips subagent and SDK threads, as the watcher does. `codex exec` still alerts through notify, like `claude -p`
  through Stop; the watcher leaves both alone. Not when another agent started it (2026-12-06, `cli/generated.go`): a session
  fanning work out to `claude -p` sent 77 alerts in five minutes. The child inherits the parent's environment and entrypoint,
  so the hook looks at the process tree instead: another claude/codex/gemini/opencode above the session's own, with a
  process in between (the parent's shell; npm's `node codex.js` right above native codex is the same session), means no
  alert, and a marker in `started/` tells the watcher to skip it too.

Known and left (2026-11-06): the watcher's port is per machine, so a second Windows account on one PC sees the first's
watcher as its own, and any local program can stop it (an AF_UNIX socket in `configDir()` would fix both). A turn ending any
way but `end_turn` (refusal, `max_tokens`, an API error) never alerts through the watcher; whether Stop fires for those is
untested. A real logoff and sign-in through Explorer hasn't been run.

### Other tools: Gemini CLI, opencode, Cursor (2026-12-01)

`agentping install` also sets up every one of these it finds (the program on the session PATH, or its config folder), and
`uninstall`, `status` and `doctor` cover them (`cli/agents.go`, `gemini.go`, `opencode.go`, `cursor.go`). Unlike Claude Code
and Codex there's no log watching behind them: their hooks are the only signal, so a hook that doesn't run is an alert
that doesn't come. The tool name in events is `gemini`, `opencode` or `cursor`; the server and database take any tool, so
only the display names changed there (`TOOL_NAMES`, the app's `TOOLS`, `sortedWith`).

| | Where | Finished / failed | Needs you | Person back | Turn id |
|---|---|---|---|---|---|
| Gemini CLI | hooks in `~/.gemini/settings.json` (`$GEMINI_CLI_HOME`) | `AfterAgent` | `Notification` (ToolPermission) | `BeforeAgent`, `AfterTool` | the prompt's message id in the session log |
| opencode | plugin `~/.config/opencode/plugins/agentping.js` | `session.idle`, `session.error` | `permission.asked`, `question.asked` | `session.status` busy, `*.replied` | the user message id |
| Cursor | `~/.cursor/hooks.json` | `stop` (completed / error) | none (no hook for it) | `beforeSubmitPrompt`, `postToolUse` | `generation_id` |

- **Running** comes from the hooks too: a turn's start writes `<config>/running/<tool>_<session>` and its end removes it;
  hooks during the turn touch it, a wait on the person marks it waiting (not running), and one untouched for 30 minutes
  (the tool killed mid-turn) stops counting. `agentping watch` adds these to what it reports.
- **The checklist** reads Gemini CLI's session log (`~/.gemini/tmp/<project>/chats/session-*-<id prefix>.jsonl`, with its
  `$set`/`$patch`/`$rewindTo` lines applied), Cursor's transcript (`~/.cursor/projects/*/agent-transcripts/`, no times, so
  no splitting a long session into earlier pieces), and opencode through `opencode export <id> --pure` (sessions are in
  SQLite since 1.2; Windows has no `sqlite3`). The AI asked is the session's own tool first, then Claude Code, Codex,
  Gemini CLI, opencode, Cursor (`aiOrder`), so a computer with only one of them still sorts: `gemini -p --approval-mode
  plan --skip-trust -o json` (its saved session is deleted after), `opencode run --pure --format json` with an agent of
  ours that may use no tool (its session deleted after), `cursor-agent -p --mode ask --trust --output-format json`. None
  takes a schema, so the schema goes in the prompt and the outermost `{...}` of the answer is read.
- **Our own runs** are skipped by the hooks twice over: `AGENTPING_INTERNAL=1` in the environment (the plugin checks it,
  and `--pure` doesn't load it), and the session's folder being agentping's work folder (`internalDir`), in case a tool
  cleans its hooks' environment.
- **Session names** go on alerts and the checklist, but aren't written into these tools: Gemini CLI has only an AI summary
  set at its next start, opencode's title would need its server, and Cursor's needs `/rename`.
- **`agentping checklist add`** finds a Gemini CLI or opencode session from `GEMINI_CLI=1` / `OPENCODE=1` and the running
  record for the folder it's run in; they don't give commands the session id. Cursor's isn't found (`--session cursor:ID`).
- **Cursor runs Claude Code's hooks** from `~/.claude/settings.json` too ("third-party hooks", on by default). The Claude
  Code hook drops input with `cursor_version`, so a Cursor turn alerts once, as Cursor.

Gaps: Gemini CLI runs settings.json hooks only in trusted folders (its folder trust is on by default). Cursor's
`cursor-agent -p` runs no `stop` hook (Cursor's known gap since 2026-08), and Cursor support was written from its
documentation and reports, without a signed-in Cursor; on Windows, which shell Cursor runs hook commands in is unknown.
opencode on Windows: only an `opencode.exe` is run, not npm's `.cmd`. Tested: Go tests, and `cli/test/other-tools.mjs`,
which runs the real Gemini CLI (0.71.1) and opencode (1.19.6) in a throwaway home against stand-in model and Agent Ping
servers: install, finished, needs you and its clearing, the checklist sorted by each tool's own headless mode, uninstall.

---

## 6. Authentication & authorization

| Actor | Credential | Scope | Storage |
|---|---|---|---|
| Human (web, later apps) | Supabase JWT (magic link, GitHub, Google; Apple when the iOS app ships) | Full account | Browser / app secure storage |
| Source machine | Opaque machine token `pb_m_<32 random bytes, base62>` | `events:write` for its own machine | Server stores **SHA-256 hash only** |
| Destination | Verified email / WhatsApp number / iMessage handle | Receives own user's alerts | `channels` row |

- Machine tokens never expire by default, are **revocable per machine**, and show `last_seen_at` in the dashboard.
- A leaked machine token can only send alerts to its owner's verified channels. It can't read anything.
- Verification codes and links are random, single-use, hashed at rest, expire (24h links, 10-minute codes), and are
  rate limited per user and per destination.
- **Where the account is signed in** (2026-11-11). Computers lists machine tokens and Phones lists push channels, but
  a sign-in itself (desktop app, browser, a phone with notifications off) had full access and showed nowhere. Each
  app now describes its sign-in on start (`register_sign_in`: kind, name, OS, version, keyed on the token's
  `session_id`), and Settings → "Where you're signed in" lists every `auth.sessions` row of the account
  (`my_sign_ins`), described or not, with when it was last active; the confirm box adds the sign-in date and IP.
  - **Matching a connected computer.** The desktop app sends the same `machine_key` as agentping (sha256 of the
    hardware id; `machine_key_of` in `apps/desktop/src-tauri/src/lib.rs` and `machineKeyOf` in `cli/machinekey.go`
    share a test vector), so its sign-in shows under the computer's name as "also in Computers", and one on a
    computer agentping never connected as "not in Computers". Clients can't read `machines.machine_key`, and a
    sign-in's kind and key are fixed by its first registration, so holding the account isn't enough to pass as a
    known computer. It is still the app's own claim, not proof.
  - **Signing another device out.** `end_sign_in` deletes the session (and a phone's push channel, so it stops
    getting alerts); `end_other_sign_ins` does it for all but this one, and removes every other expo channel, linked
    or not. Computers stay: a machine token is not a sign-in, and is removed under Computers.
  - **At once, not within the hour.** Deleting a session only stops refreshes; PostgREST would accept the old access
    token until it expires. `check_session` runs before every PostgREST request (`pgrst.db_pre_request`) and refuses
    a token whose session is gone with `session_ended`; the app sees that and drops to the sign-in screen
    (`fetchNoticingSignOut`). The Worker's `auth/v1/user` check already refused them.
  - Not done: telling the other devices when a new sign-in appears.
- All tables use **RLS** keyed on `auth.uid()`. The Worker uses the service role only on the cold path, in narrow
  queries and `security definer` RPCs.

---

## 7. Data model

Implemented in `supabase/migrations/`. Summary:

| Table | Purpose | Client access |
|---|---|---|
| `machines` | Source machines: name, platform, `token_hash` | Read own (token hash hidden), rename, revoke |
| `channels` | Destinations: `kind` (`email`, `whatsapp`, `imessage`; later `expo`, `apns`, `fcm`, `ws`), `address`, `machine_id` (iMessage: which Mac sends), `event_types`, `verified_at`, `opted_out_at` | Add, read, rename, disable, delete own; **cannot set `verified_at`** |
| `channel_verifications` | Hashed one-time codes/links | None (service role only) |
| `channel_usage` | Messages sent per user, per kind, per month (WhatsApp allowance) | Read own |
| `orgs` | Billing unit (§10): name, `personal`, Stripe customer + subscription, `status`, `seats` (Stripe quantity), period end. Every user gets a personal org | None: `my_billing`, `create_org`, `rename_org` RPCs |
| `org_members` | User ↔ org, `role` (`owner`, `admin`, `member`), `has_seat` | None: `org_members_list`, `set_member_seat`, `set_member_role`, `remove_member` RPCs |
| `org_invites` | Pending invites by email, hashed secret, 14-day expiry | None: the Worker creates them; `accept_org_invite`, `cancel_org_invite` |
| `free_alerts` | Lifetime count from the old 200 free alerts; unused since 2026-11-12 (the monthly count is in `channel_usage`, kind `free_alerts`) | None |
| `rules` | Min duration, hold before sending, quiet hours, muted projects | Read/update own |
| `events` | History with app/tab, `resolved_at` and a copy of the session's note; 7 days on Free, 60 with a seat; archived ones deleted after 7 days | Read own, archive own |
| `session_notes` | The user's note on a session (machine + tool + session id), §3 | None: `set_session_note` RPC, read via `events` |
| `sign_ins` | What each app said about its sign-in (one per `auth.sessions` row): kind, name, `machine_key`, push channel, §6 | None: `register_sign_in`, `my_sign_ins`, `end_sign_in`, `end_other_sign_ins` |
| `device_codes` | Device-code login | None (RPCs only) |
| `pairing_codes` | Single-use codes for adding a computer from the app, §5 | None (RPCs only) |

Limits are enforced **in the database** (triggers / RPCs), so every client hits the same rules.
Events are written **asynchronously** (queue, batched), never on the delivery path. A scheduled Worker purges
expired events and verification rows.

---

## 8. API (v1)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| POST | `/v1/device/code` | none (IP rate limited) | Start device-code login |
| POST | `/v1/device/token` | device_code | Poll → machine token |
| (RPC) | `approve_device_code` | user JWT | Approve code from `/activate`, set machine name |
| (RPC) | `get_pairing_code` | user JWT | The account's code for adding a computer (§5) |
| POST | `/v1/pair/email` | user JWT | Email the account its own pairing link, once a minute |
| POST | `/v1/events` | machine token | Send an event (hot path); response may include `local` iMessage deliveries |
| POST | `/v1/sessions/resolve` | machine token | The user answered a session at the keyboard: clear its open alerts |
| POST | `/v1/prompts/poll` | machine token | Remote prompts (§3a): report allowed folders, take prompts sent from the app |
| POST | `/v1/prompts/report` | machine token | A remote prompt's session started (its claude.ai link), or why not |
| POST | `/v1/sessions/cleared` | machine token | Which of the sessions showing a notification here were archived (§3) |
| POST | `/v1/alerts/cleared` | user session | The app archived alerts: silent push to the user's other phones (§3) |
| GET | `/v1/live` | machine token, or user JWT as a WebSocket subprotocol | Live updates socket (below) |
| PATCH | `/v1/machines/:id` | machine token for itself | Rename from the CLI |
| POST | `/v1/channels/:id/verify/start` | user JWT | Send verification link/code |
| POST | `/v1/channels/:id/verify` | user JWT | Submit code |
| GET | `/v1/channels/verify-email?t=…` | link token | Email verification link |
| GET/POST | `/v1/unsubscribe?t=…` | signed token | One-click opt-out (email `List-Unsubscribe`) |
| POST | `/v1/webhooks/whatsapp` | Meta signature | Delivery status, STOP / opt-out |
| POST | `/v1/billing/checkout`, `/v1/billing/portal` | user JWT (org owner/admin) | Stripe Checkout / Portal URLs for an org |
| POST | `/v1/orgs/seats` | user JWT (org owner/admin) | Change the seat count (Stripe quantity, charged at once) |
| POST | `/v1/orgs/invites` | user JWT (org owner/admin) | Invite by email; the email links to `agent-ping.com/invite#<secret>` |
| POST | `/v1/stripe/webhook` | Stripe signature | Sync subscription |

Machine/channel CRUD from the dashboard goes straight to Supabase (RLS) rather than through the Worker.

`POST /v1/events` body:
```json
{
  "tool": "claude",
  "type": "finished",
  "session_id": "8f2c…",
  "session_label": "Fix login redirect loop",
  "turn_id": "41",
  "project": "orchestra-engine",
  "duration_s": 742,
  "app": "iTerm",
  "tab": "window 1, tab 2",
  "summary": "optional short text, ≤ 200 chars, off by default"
}
```
`POST /v1/sessions/resolve` (machine token) takes `{ "tool": "claude", "session_id": "8f2c…" }` and marks that
session's open alerts on this machine as handled (§3).
`session_label` (≤ 60 chars) is how the user recognises the session: for Claude Code its `/rename` title, else its
auto title, else the first prompt (all read from the transcript); for Codex the turn's first prompt. Alerts show it
with a 4-character session id, e.g. `Fix login redirect loop #8f2c`. Both are stored on `events` for history.

Response: `202 Accepted`, optionally with `local` deliveries. The hook must never block the coding tool: the CLI
sends with a 3s timeout and spools to disk on failure.

### Hot path
*As built so far:* steps 1–2 are one `ingest_event` RPC (token check, dedupe via a unique index on events, rules,
channel lookup); then the user's `UserHub` DO checks the rate limit (a sliding hour: 120 per machine, keyed by the
token's hash, and 600 per user; a limited alert is still recorded, so it shows in the app, but isn't sent) and holds
it for `rules.hold_s`. Sends happen straight from the Worker (or the DO's alarm), not from a queue, so an alert isn't
delayed by queue batching; a channel whose send fails (Email Service or Expo down, Expo's MessageRateExceeded) goes on
the `pingback-deliver-retry` queue and is retried at 30s, 2m, 8m, 32m and 1h, each try carrying only the channels
still failing and skipping alerts resolved meanwhile (`src/retry.ts`). The KV token cache comes once there's real
load to justify it.

1. Worker hashes the token; KV maps `token_hash → {user_id, machine_id}` (written on issue, deleted on revoke) and
   routes to the user's `UserHub` DO.
2. DO checks: machine not revoked, entitlement, rate limit (120/h per machine, 600/h per user), dedupe, rules,
   per-channel event types, WhatsApp allowance.
3. DO enqueues one delivery per matching remote channel (email, WhatsApp) plus the history write, and returns any
   `local` iMessage deliveries to the CLI.
4. Queue consumers send, retry with backoff, record usage, and disable channels on hard bounces, complaints or
   opt-outs.

---

### Live updates instead of polling (2026-11-27)

Supabase's usage page showed log ingestion at 5.2 GB of 1 GB and egress at 7.4 GB of 5 GB. Nearly all of it was
polling: every request goes into Supabase's gateway logs and every reply into its egress. Each computer's watcher
asked for other computers' alerts and archived sessions every 15 s and for remote prompts every 5 s. The desktop app
reloaded up to 100 alerts, the machines, billing and the whole checklist every 15 s, even with its window hidden. That is
tens of thousands of requests a day per computer, idle or not.

Now each app and each `agentping watch` holds a WebSocket to `GET /v1/live`, accepted by the user's `UserHub` Durable
Object with the hibernation API (`services/api/src/live.ts`, `src/hub.ts`). Pings get `pong` from
`setWebSocketAutoResponse` without waking the hub, so an idle socket costs nothing. The socket carries hints only
(`{"type":"changed","what":["alerts","checklist"]}`), never data, and clients load what changed with their own sign-in
as before, so the socket can't show anyone anything new.

- **Auth.** A computer sends its machine token as `Authorization`, and the Worker finds its owner with
  `machine_owner(token_hash)` (migration `20261127000000_live_updates.sql`). A browser can't set headers on a WebSocket,
  so the app sends `["agentping", <access token>]` as subprotocols and the hub answers `agentping`. The token never
  shows in a URL. A socket stays open after its access token expires or the sign-in is ended elsewhere; that only keeps
  sending hints the device can no longer act on.
- **Kinds.** `alerts`, `checklist`, `prompts` (a prompt sent to a computer, or a computer reporting it started), `jobs`
  (sessions waiting to be sorted, after Clear checklist). Apps hear `alerts`, `checklist`, `prompts`; computers hear
  `alerts`, `prompts`, `jobs`.
- **Who tells.** The Worker does after `/v1/events`, a resolve that resolved something, `/v1/alerts/cleared`,
  superseded alerts, and the machine routes in `CHANGES` in `src/index.ts` (checklist file/suggest/add, session names,
  prompt reports). Those RPCs don't return the user, so the token's owner is looked up and cached per isolate for 10 min.
  A computer isn't told what it did itself, and an app isn't told what it did itself (`live_id`). The app writes much
  straight to the database; `lib/supabase.ts` reports each successful write to `lib/live.ts`, which relays the known
  ones (`RPC_CHANGES`) over its socket, and the hub passes them to the user's other clients. A computer may relay only
  to apps, and does so when the set of running sessions changes. Relays are capped at one a second per socket.
- **Fallback.** With the socket up, the polls still run as a backstop: the watcher every 10 min for other computers'
  alerts and archives, 2 min for remote prompts, 15 min for checklist jobs; the apps every 5 min. With it down they poll
  as before, and on reconnecting after a gap they load everything once. Clients reconnect with backoff from 2 s to
  5 min, with jitter; a server without the route (404) is tried again hourly.
- **Old clients.** New CLIs send `X-Agentping-Live: 1`. Polls without it (other computers' alerts, archived sessions,
  remote prompts, checklist jobs) get an empty answer from the Worker without the database, and other computers' alerts
  say to ask again in an hour. Old CLIs update themselves hourly, so they lose those features briefly. Old desktop apps
  read the database directly and keep polling until their own update; old phone apps poll only the checklist, while it's
  on screen.
- **Not covered.** Changes made only in the database (the hourly purge, a plan change) wait for the backstop poll. The
  setup screen's 4 s check while connecting a computer and `computer-access.tsx`'s local check are unchanged.

Tested: `services/api` `npm run test:live` (auth, kinds, relays, rate limit, leaving out the sender, a closed socket),
`npm run test:phase1`, `go test` (`live_test.go`), `cli/test/e2e.mjs`, pgTAP `live_updates.test.sql`. Walked in the
web build against local Supabase and a local Worker in headless Chrome: 0 database requests in 45 s idle (it was a full
reload every 15 s), a computer's new alert on screen 0.6 s after it was sent, and an archive reaching the computer's
socket as one hint. A real `agentping watch` (test build, throwaway HOME) connected, asked for checklist jobs 54 ms
after an app's hint, and sent nothing while idle.

## 9. Scale & capacity

**Assumptions at 10k concurrent users** (≈ 30k registered): ~50 events/user/day before rules; after the 30s
minimum and per-channel filters, maybe ~10 deliveries/user/day → ~300k/day, ~3.5/s average, a few hundred/s peak.

| Concern | Approach |
|---|---|
| HTTP ingress | Workers autoscale globally |
| Per-user state | One DO per user, so load spreads naturally |
| Email | Queue → `send_email`; batch-friendly; watch Email Service beta limits and reputation |
| WhatsApp | Queue → Cloud API (~80 msg/s per number default; request higher tier or add numbers) |
| iMessage | Runs on the user's Mac, no server load |
| Postgres | Off the hot path; Hyperdrive; batched inserts |
| Viral spike | Signup / device-code endpoints: IP rate limit + Turnstile; Supabase compute upgrade if needed |

### Abuse & security
- Verified destinations only; per-destination verification rate limits so nobody can bomb a stranger with codes.
- Rate limits per token, per user and per IP. The two routes open to anyone (`/v1/device/code`, `/v1/pair/preview`) allow
  10 requests a minute per IP, counted apart, in an `IpLimiter` Durable Object (one per address, one per IPv6 /64).
  Cloudflare's rate limit binding was dropped for this (measured 2026-11-06): its instances count separately and sync
  in the background, so at 10 a minute it let through 60 of 60 requests in sequence and 409 in 23 seconds under load.
  Changing address still gets around any per-IP limit, so the hourly purge deleting expired device codes is what bounds
  that table, and a pairing code's 40 random bits and one-hour life are what make guessing impractical.
- **Supabase behind the Worker (2026-11-28, `services/api/src/proxy.ts`).** The apps and the agent-ping.com pages used to
  call Supabase directly with a publishable key that shipped inside them. RLS kept the data safe (re-checked 2026-11-27:
  every table has RLS; the app writes through security-definer RPCs), but anyone could lift the key and send requests
  without limit, and each one counts toward Supabase's log and egress quotas, which the Worker couldn't limit. Now they
  call `<worker>/sb/rest/v1/*` and `/sb/auth/v1/*`, and the Worker passes the request on with a key only it holds. Their
  queries didn't change: supabase-js takes any base URL, and pins its storage key to the project's
  (`sb-<ref>-auth-token`), so nobody is signed out.
  - `/rest/v1` goes with `SUPABASE_APP_KEY`, a publishable key that never ships, so PostgREST runs as `anon` or as the
    signed-in user under the same RLS. Never the secret key there: that would bypass RLS.
  - `/auth/v1` goes with the secret key plus `Sb-Forwarded-For: <client IP>`. That's the only way Supabase Auth takes a
    forwarded IP; without it everyone would share the Worker's addresses in Auth's per-IP limits (code checks, token
    refreshes). It also needs **IP Address Forwarding** on in Authentication → Rate Limits. The secret key would open
    Auth's admin API, so only `otp`, `verify`, `token` (refresh and password grants), `logout` and `GET user` pass;
    everything else under `/sb` is 404.
  - Limits: Cloudflare rate limit bindings, 120 requests a minute per signed-in account (its JWT checked against the
    project's ES256 JWKS in the Worker, no Supabase request) and 30 per IP without a valid sign-in; bodies over 64 KB are
    refused. The bindings count loosely (above), which is fine here: the aim is to keep one account or address from
    running up the quotas, not an exact cap.
  - Ship order: new publishable key into the Worker secret and IP forwarding on, Worker, `apps/web` (config.js), then
    the desktop app and phone builds. Then, once old apps have mostly updated (`sign_ins.app_version`), switch the old
    publishable key and the legacy `anon` key off. Apps from before then stop working until updated.
  - Migration `20261128000000_revoke_default_grants.sql` takes Supabase's default grants off the three tables only RPCs
    reach (no policies, so RLS already denied them), and new tables get no grants for `anon`/`authenticated`: a table
    the app reads needs its grant and policies in the migration that makes it.
- Payload cap 2KB, control characters stripped, plain text in all
  channels (HTML email built from a fixed template, never from user input).
- Stripe and Meta webhook signature verification; idempotency on event IDs.
- **Privacy default (corrected 2026-11-06):** what a `needs_input` alert is waiting on also leaves the machine (the
  question, or up to 200 characters of the command); secrets are redacted from it and from the label first
  (`cli/redact.go`), and `agentping config set alert-details off` sends neither. Otherwise no prompt/output text leaves
  the machine unless `summary` is enabled, with one exception:
  the session label (a session title or the start of its first prompt, ≤ 60 chars) is on by default because alerts
  are hard to use without it; `PINGBACK_SESSION_LABEL=off` (later a CLI/dashboard setting) turns it off. iMessage can be built
  entirely locally.
- **Stored with the alert (2026-11-03):** the session label and, when the machine sends one, the summary (≤ 200
  chars) are kept on `events` so the app's detail page can show them. Retention is the plan's (7 days Free, 60 with a seat);
  archived alerts are deleted 7 days after archiving. `purge_old_events` runs hourly from the Worker's cron trigger.

---

## 10. Billing

Decided 2026-11-05: no time-limited trial. Changed 2026-11-12 (migration `20261112000000_free_tier.sql`): instead of
200 free alerts for life, a **free tier that never runs out**, like Supabase's free plan: without a seat an account gets
**1 computer, 1 phone and 1,000 push alerts a month** (250 a day since 2026-12-03, below). A paid **seat** at **$6/user/mo** ($60/yr) lifts all three and
adds email. Most customers will be organizations, so billing belongs to an org that buys seats and hands them out; a
person paying for themselves is an org of one.

Why it changed: at ~1,500 alerts a month for a heavy user, 200 alerts lasted a couple of days and stopped right as
someone came to rely on them, which is a time trial in disguise. Push alerts cost about nothing (below), so the limit
that sells seats is the second computer, the second phone, email and a team, not a countdown.

History, changed 2026-12-03 (migration `20261203000000_longer_history.sql`): Free keeps alerts **7 days** (was 24 hours),
a seat **60 days** (was 30); archived alerts still go 7 days after archiving. An `events` row is ~1 KB with its indexes, so
a free account at its 250-a-day cap holds ~1,750 rows (~1.75 MB), and a heavy seat (100 alerts a day) ~6,000 (~6 MB, a
tenth of a cent a month at Supabase's $0.125/GB). Even a seat at the 600-an-hour rate limit for 60 days is under 1 GB
(~$0.11 a month). The app's lists read at most 50/100 rows, so egress doesn't grow with retention.

Free alerts by the day, changed 2026-12-03 (migration `20261203010000_free_alerts_daily.sql`): **250 a day** (UTC day)
instead of 1,000 a month, the daily allowance ntfy.sh's free tier gives. That's up to ~7,500 a month, by push only:
~$0.015 a month of Workers/DO/queue for a free user at the cap every day, and ~1.75 MB of history (7 days). 10,000 free
users all at the cap would be ~$150 a month of requests and ~17 GB (~$1.20 over Supabase's included 8 GB); most use a
small fraction. A day's cap also stops a runaway loop from using a month's allowance in an afternoon.

### Free tier
- **What counts:** one alert sent = one use, however many channels it goes to. Counted by `claim_alerts`, which the
  Worker calls just before sending (after the hold), so alerts dropped during the hold (answered at the keyboard,
  §3), filtered by rules or rate limited don't count. Nor do `agentping test` alerts (tool `cmd`, project
  `agentping test`, or `pingback test` from the CLI before its rename) or sign-in and approval emails.
- **Per UTC day** (per calendar month before 2026-12-03): `channel_usage` rows of kind `free_alerts`, period = the date
  (`free_alerts_used`). They start again at midnight UTC; `my_billing` returns `free_resets_at` and `free_period`. The old lifetime `free_alerts` table is no longer read or written;
  accounts that had used their 200 started again at 0 when the migration went in.
- **Push only:** without a seat, `ingest_event` leaves email channels out and `set_email_alerts(true)` refuses
  (`email_needs_seat`). Email is ~99% of what a free user costs us, so free alerts cost about nothing.
- **1 computer** (`plan_limit('free', 'machines')`): approving a second one (the app, `/activate`, a pairing link)
  raises `machine_limit_reached`; signing in again on the same computer (same `machine_key`) is fine, and removing
  the old computer in Settings frees the place. A pairing link that hits the limit falls back to approving, which says
  why.
- **1 phone** (`plan_limit('free', 'app')`, was 2): a second phone's `register_push_channel` raises
  `channel_limit_reached`, and so does a removed phone coming back while another one has the place.
- **Already over a limit** (accounts from before, or after losing a seat): nothing is turned off; the limits only stop
  adding more.
- **At 250:** `ingest_event` answers `no_alerts_left`; the alert is still recorded (the app lists it) but nothing is
  sent. The last 10 pushes say how many are left today, the last one "That was your last free alert today." (they go to phones, so nothing about where to pay). The app shows a notice on the alerts list (from 20
  left, and when used up, with when they start again) and the plan in Settings; Settings also says when a free
  account has its one computer or phone. On a computer (browser or desktop app) these have a "Get a seat" button or
  mention to agent-ping.com/billing; on a phone it says only that alerts are paused until midnight UTC or until there's
  a seat, never where to pay, not even "use the desktop app" (App Store 3.1.3(f) allows a free companion app no
  calls to action; Play's payments policy is similar). On a computer the text follows the person: a team's owner or
  admin is told to give themselves one of its seats, a member to ask an admin or get one of their own (every account
  can buy for its personal org, "Just me" on the billing page); a phone only tells a member to ask their admin. A seat
  resumes alerts at once.
- **Abuse:** the count is per account, and accounts are per verified email; one machine (`machine_key`) can only
  claim free alerts for the first 3 accounts that sign in on it, so a new email per 1,000 alerts doesn't pay off.

### Organizations and seats
- **Org:** `orgs` row with the Stripe customer and subscription. Roles: `owner` (billing, delete org), `admin`
  (invite, remove, assign seats), `member`. Sign-up creates a personal org with the user as owner.
- **Seats:** the Stripe subscription has one price ($6/mo or $60/yr) with `quantity` = seats bought. Admins raise
  or lower it from the dashboard; Stripe prorates. Members are assigned seats (`has_seat`); assigning more seats than
  bought is refused in the database. A member with no seat falls back to their free alerts.
- **Entitlement:** `has_seat(user)`: a seat in an org whose status is `active`, `trialing`, `comped` (seats we give
  away, set by hand) or `past_due` within 7 days of the period end. Checked in `ingest_event` and `claim_alerts`;
  no cache yet.
- **Comps** (free seats for life: the maintainer, contributors; migration `20261105040000_comps.sql`): granted to an
  email with `select grant_comp('dev@x.com', 'contributor: PR #12')` (`revoke_comp` to undo), service role only, so
  from the SQL editor. The account's personal org becomes `comped` with a seat; an address with no account gets it
  at sign-up (the emailed code proves the address). Refused for an account Stripe still bills. Someone with a comp can
  join a team and manage it without using a seat the team pays for: an invite, "Give seat" and "Include me" all skip
  them (`has_free_access`; migration `20261106110000_comped_people_keep_seats_free.sql`). Every comp is a row
  in `comps` with its reason. Contributors claiming one themselves (GitHub sign-in, a merged PR with a label we add)
  is a later step.
- **Fewer seats** (lowered in the portal, or a canceled subscription's 0): the seats handed out last are taken back.
  The seats route refuses going below the seats in use, so an admin picks who loses one.
- **A personal org** that pays gives its owner the seat, so buying for yourself is one step. A team's buyer gets one
  through "Include me" on the buy form (on by default; `seat_for` in the subscription's metadata, used once, as the org
  starts paying).
- **Invites:** by email, 50 per org per day; only the invited address can accept (`agent-ping.com/invite`). With a
  seat if one is free, else joins without. Seats aren't reserved: the email promises one only if a seat is left after
  earlier invites (`seat_held`), the invite page only if one is free right now, and the billing page warns the admin
  when invites outnumber free seats. Optionally a verified **email domain** auto-joins people from
  `@company.com` as members without a seat (later), so admins just assign seats.
- **Deleting an account** is refused while it is the only owner of an org still being billed; orgs it leaves without
  an owner pass to the member who joined first.
- **Leaving / removal:** the seat is freed for someone else; the user keeps their machines and goes back to free
  alerts (what's left of today's 250) and the free tier's 1 computer and 1 phone (nothing already connected is turned off). An org's alerts are never visible to admins; billing is the only shared thing.
- **Invoices:** monthly or yearly, one charge per org, Customer Portal for cards and invoices. Larger orgs can pay
  by invoice later (Stripe `send_invoice`).

### Stripe plumbing
- **Stripe Checkout** (subscription mode, `adjustable_quantity`) + **Customer Portal**, opened from the web dashboard.
- Webhooks: `checkout.session.completed` (fetches the subscription), `customer.subscription.created|updated|deleted`
  → `sync_org_subscription` (the org id rides in the subscription's metadata). Events of a replaced subscription
  don't undo the current one. `invoice.payment_failed` needs nothing extra: the subscription turns `past_due`.
- Added seats are charged at once (`proration_behavior: always_invoice`), so seats can't be bought, handed out and
  dropped before the invoice.
- `past_due`: 7-day grace, then seats stop counting (nothing deleted; free alerts left still work).
- **Fees:** 2.9% + 30¢ per charge plus ~0.7% Stripe Billing, charged per invoice, not per seat. 1 seat ($6) →
  ~$0.56 (9%); 10 seats ($60) → ~$2.46 (4%); yearly 1 seat ($60) → ~$2.46 (4%). Pushing yearly and org billing
  keeps fees low.
- **App Stores:** the mobile apps stay receivers with **no purchase UI**; billing stays on the web. Re-check App
  Store guidelines before the first submission (the app may say alerts are paused, not where to pay).
- **Self-hosting** is free and documented. Self-hosters bring their own Email Service domain; iMessage works
  anywhere since it's local.

### What free alerts cost us (2026-11-05; 1,000 a month since 2026-11-12, 250 a day since 2026-12-03)
Per alert, the server does ~2 Worker requests (`/v1/events`, then usually `/v1/sessions/resolve`), ~2 Durable
Object requests (hold alarm, resolve), 1–2 Supabase RPCs and one send per channel. Prices: Workers $0.30/M
requests, DO $0.15/M requests (the 30s hold is an alarm, so almost no duration), Expo Push free, Supabase inside the
fixed plan, Cloudflare Email Service 3,000/mo included per account then **$0.35 per 1,000**.

| Per alert | Cost |
|---|---|
| Workers + DO + queue | ~$0.000002 |
| Push (Expo) | $0 |
| Email (if on) | $0.00035 |
| **Total, email on** | **~$0.00035** |
| **Total, push only** | **~$0.000002** |

| Free user who uses all 200 (the old lifetime allowance) | Cost |
|---|---|
| Email on for every alert (worst case) + 2 sign-in emails | ~$0.071 |
| Push only (email is off by default, §4.1) | ~$0.001 |

A free user who uses all 1,000 alerts every month, by push only (email needs a seat now), costs ~$0.002 a month, ~2.4¢
a year. Email is ~99% of the cost of an alert, and even the worst case is **~7¢ per free user**: 1,000 sign-ups using every free
alert ≈ $71, 10,000 ≈ $710. With email off by default the real figure is closer to $1 per 1,000 sign-ups plus
whatever share turn email on. At a 5% conversion rate the worst case is ~$1.40 of free alerts per paying seat,
less than one month's Stripe fee on a single seat.

### What a paid seat costs us
A heavy user (~1,500 alerts/mo, email on for all) ≈ $0.53/mo in email + ~$0.003 infrastructure; push only, about
nothing. Against $6 that leaves ≥ $4.90 after Stripe on a single monthly seat, more on yearly or org invoices.
Fair-use rate limits (120 alerts/h per machine, 600/h per user, §8) cap the worst case.

### Fixed costs
| Item | Cost |
|---|---|
| Cloudflare Workers Paid (incl. DO, Queues, KV, 3,000 emails) | $5/mo + usage (~$10–40 at 10k users) |
| Supabase Pro | $25/mo (+ compute upgrade if viral) |
| Domain | ~$10–15/yr via Cloudflare Registrar |
| Apple Developer / Google Play | $99/yr / $25 once; Expo Push free |

About $40/mo all in, so **7 monthly seats** (or 1 org with 7 seats) cover it.

---

## 11. Repository layout

```
pingback/
  apps/
    web/          React + Vite: landing, dashboard, /activate, verification pages   → Cloudflare Pages
    mobile/       Expo (Phase 0 spike; becomes the phase 4 app)                     → App Store / Play Store
    desktop/      Tauri 2 shell around mobile's web build (§4.4)
  services/
    api/          Cloudflare Worker (Hono) + UserHub DO + queue consumers
  cli/            Go: login, run, watch, doctor, uninstall, local iMessage
  packages/
    shared/       TS types: event envelope, API schemas (zod)
  supabase/
    migrations/   SQL + RLS policies;  tests/ pgTAP
  hooks/          Phase 0 bash hook + installer (replaced by the CLI; removed)
  install/        install.sh, install.ps1                                           → R2 (get.pingback.dev)
  docs/
```
Tooling: npm workspaces (or pnpm) + Turborepo; GitHub Actions for CI and CLI releases (goreleaser); Wrangler deploys.

---

## 12. Build order

| Phase | Goal | Deliverables |
|---|---|---|
| **0. Spike** ✅ | Prove event → Worker → device | Worker + Expo push + bash hooks; deployed (see SPIKE.md). Kept for phase 4. |
| **1. Core + email** | Usable by friends, email alerts | Supabase schema ✅, device-code login ✅, machine tokens ✅, email to verified channels + unsubscribe ✅ (formatted HTML alert ✅), cloud Supabase ✅, `/activate` page ✅, Go CLI ✅ (login, install, hooks, spool, run; `watch`/`doctor` to come) + one-liner install, minimal dashboard |
| **2. Mobile apps** | Push notifications on the phone | iOS + Android Expo app (from the Phase 0 spike) signed in with Supabase, `expo` push channels in `channels`, actionable notifications, App Store / Play submission |
| **3. Billing + launch** | Charge money, go public | orgs + seats, Stripe Checkout/Portal/webhooks, free tier, landing page with Open Graph/social preview images, rate limits, Turnstile, load test, monitoring, status page |
| **4. Desktop + iMessage** | More places to get alerts | Tauri desktop (macOS/Windows), Linux `listen`; iMessage self-message spike, then local delivery from the CLI if it alerts the iPhone |
| **5. v2** | Differentiators | E2E encryption for app channels, direct APNs/FCM, more tools (Aider…; Gemini CLI, opencode and Cursor done 2026-12-01), Telegram/Discord; revisit WhatsApp |

---

## 13. Open questions

1. Final name + domain (needed for the sender domain, WhatsApp display name and install URL).
2. ~~After the 200 free alerts: stop everything, or keep a small free tier?~~ Decided 2026-11-12: a free tier of 1
   computer, 1 phone and 250 push alerts a day (§10).
3. If iMessage self-messages don't alert (phase 2a), drop iMessage or ask for a second handle?
4. Add Telegram/Discord as free, unlimited chat channels earlier than v2?
5. `watch` daemon on by default or opt-in? (Plan: offered during install, default yes.)
6. License: MIT vs AGPL (AGPL discourages hosted clones of the paid service).
7. Org email-domain auto-join in phase 3 or later? Annual plan for orgs only at a discount (e.g. $50/seat/yr)?
