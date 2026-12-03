# apps/web

The agent-checklist.com landing page: static files in `public/`, served by a Worker with static assets. agent-ping.com
is on the same Worker; `worker.js` redirects its pages to agent-checklist.com and keeps serving what installed apps and
CLIs ask it for (`/dl`, install scripts, `/activate`, `/add`, `/open`, `/invite`, `/billing`).

- `public/index.html`: the page, with Open Graph and Twitter/X tags for link previews.
- `public/activate.html`: where `agentping login` sends people. Sign in with an emailed code, then approve the
  machine (calls the `approve_device_code` RPC). `public/config.js` holds the Supabase URL and publishable key.
- `public/og.png`: the 1200×630 preview image, and the Play Store feature graphic
  (`apps/mobile/store/android/images/featureGraphic.png`, 1024×500). Edit `og/og.html`, then run `og/render.sh` (needs
  Google Chrome).
- `public/video/`: the landing page's ads, from `ad/` (`node render.mjs --hook=X [--landscape]`, then `ad/web.sh`).

Deploy: it's a Worker with static assets (Cloudflare folded Pages into Workers), attached to agent-checklist.com and
agent-ping.com by `wrangler.toml`. From this folder:

```bash
npx wrangler deploy
```
