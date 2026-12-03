# Agent Checklist

A checklist your coding-agent sessions fill in, session names, and alerts when a Claude Code, Codex or other session
finishes, fails or needs input (push to the iOS/Android app, email, desktop notifications and the desktop app). The
product is **Agent Checklist** (renamed from Agent Ping on 2026-12-03) at agent-checklist.com; the CLI stays `agentping`.
"Agent Ping" survives in names installed software depends on: bundle IDs (`com.agentping.*`), the desktop app's bundle
name, `agent-ping.com` for `/dl`, install scripts, universal links (`/activate`, `/add`) and the `@agent-ping.com`
email senders, and the Workers (`agent-ping-web`, `agent-ping-docs`). "Pingback" survives in the `pingback-api` Worker,
its queues, the Go module and the Windows toast IDs.

Release status, deployment history and operations notes for the hosted service are kept in `CLAUDE.local.md`
(gitignored), not here. Put anything about accounts, machines, keys or what is deployed where in that file.

## Source of truth
- **docs/PLAN.md**: system design. Read the relevant section before designing or building anything, and update it
  when a decision changes.
- **README.md**: quick start, how it works, self-hosting.

## Layout
- `services/api`: Cloudflare Worker (HTTP API, per-user `UserHub` Durable Object, delivery queues, billing).
- `supabase/`: migrations and pgTAP tests. Schema changes go in **new** migrations; never edit an applied one.
- `cli/`: Go CLI (`go build -o agentping .`).
- `apps/mobile`: Expo app (phones, and the web build the desktop app wraps). Follow `apps/mobile/AGENTS.md`.
- `apps/desktop`: Tauri 2 around `apps/mobile`'s web build (`.web.ts` files swap out the phone-only parts).
- `apps/web`: landing page, `/activate`, billing, install scripts (static assets on a Worker). Serves agent-checklist.com
  and agent-ping.com; `worker.js` redirects agent-ping.com's pages but keeps what installed software uses (its `STAYS` list).
- `apps/docs`: Nextra docs for docs.agent-checklist.com (docs.agent-ping.com redirects), its own Worker.

## Running and testing locally
- Supabase: `npx supabase start -x realtime,storage-api,imgproxy,studio,edge-runtime,logflare,vector,supavisor,postgres-meta`,
  then `npx supabase test db` for pgTAP. When another project's local Supabase holds the ports, run a copy of
  `supabase/` with other ports and set `SUPABASE_WORKDIR` to it for `test:phase1` and `cli/test/e2e.mjs`.
- Worker (`services/api`): `npm run test:phase1` (routes against local Supabase under `wrangler dev --local`, emails to a
  local sink, never real email), `npm run test:live`, `npm run test:proxy`.
- CLI (`cli/`): `go test ./...`, and `node test/e2e.mjs` runs the built binary against `wrangler dev --local` and local
  Supabase with a throwaway HOME. Linux, macOS and Windows run in GitHub Actions.
- App: sign in on the web build or Simulator against local Supabase (`EXPO_PUBLIC_SUPABASE_URL`/`_KEY` from
  `npx supabase status -o env`) and read the sign-in code from Mailpit (http://127.0.0.1:54324). `pod install` needs
  `LANG=en_US.UTF-8`.

## Rules that tests don't catch
- **Never touch the real config.** Go tests isolate config with `AGENTPING_HOME`; with `PINGBACK_HOME` set, `install`
  doesn't register the watcher as a service. Test installers and hooks with a throwaway `HOME`, never the real
  `~/.claude` or `~/.codex`. In a CLI test on a pty, set `AGENTPING_NO_KEYRING=1` or it hangs on `security -i`.
- **Ship order:** a migration goes to the database before the Worker that uses it, and the Worker before the CLI or
  app release that calls it.
- **Colors** live only in `apps/mobile/src/lib/theme.ts`; ESLint rejects color literals elsewhere.
- **Live updates:** an RPC that changes what other clients show must be added to `RPC_CHANGES` in
  `apps/mobile/src/lib/live.ts`.
- **Desktop app:** raise `version` in `apps/desktop/src-tauri/Cargo.toml` when the app's code changes (the release
  script refuses otherwise). A new host the page fetches from must be added to `connect-src` in `tauri.conf.json`.
- **Checklist drag:** before touching `components/project-drag.tsx`, how the checklist loads, or the desktop window
  config, run `npm run test:drag` in `apps/mobile`. The rules and the case covering each are at the top of that file.
- **`apps/web` deploys publish `dl/`.** Deploy it only from a checkout whose `public/dl/` holds the current release, or
  the deploy drops or downgrades the CLI and desktop downloads.
- **Windows:** PowerShell must run through `powerShellAbout` in the CLI; `detach()` makes it exit 0 having run nothing.
- **Phone builds:** build on the Mac with `eas build --local`, not EAS's cloud (see `docs/app-store/README.md`).
- Keep the `(Claude's own` wording in `agentping config` output: another project greps for it.
