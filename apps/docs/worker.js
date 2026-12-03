// Agent Ping became Agent Checklist (2026-12-03): docs.agent-ping.com redirects to docs.agent-checklist.com, path and
// query kept. Everything else is the static export in ./out.
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.hostname === "docs.agent-ping.com")
      return Response.redirect("https://docs.agent-checklist.com" + url.pathname + url.search, 301);
    return env.ASSETS.fetch(request);
  },
};
