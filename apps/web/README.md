# apps/web

The agent-ping.com landing page: static files in `public/`, served by Cloudflare Pages.

- `public/index.html`: the page, with Open Graph and Twitter/X tags for link previews.
- `public/activate.html`: where `agentping login` sends people. Sign in with an emailed code, then approve the
  machine (calls the `approve_device_code` RPC). `public/config.js` holds the Supabase URL and publishable key.
- `public/og.png`: the 1200×630 preview image. Edit `og/og.html`, then run `og/render.sh` (needs Google Chrome).

Deploy: it's a Worker with static assets (Cloudflare folded Pages into Workers), attached to agent-ping.com by
`wrangler.toml`. From this folder:

```bash
npx wrangler deploy
```
