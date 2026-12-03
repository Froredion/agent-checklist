// One-click opt-out for email channels. Links are signed per channel, so they need no login and can't be forged
// for someone else's address. GET only shows a button: link scanners prefetch URLs and must not unsubscribe anyone.

import { escapeHtml } from "./email";
import { patch, SupabaseEnv } from "./supabase";
import { hmac, timingSafeEqual } from "./util";

export interface UnsubscribeEnv extends SupabaseEnv {
  UNSUBSCRIBE_SECRET?: string;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export async function unsubscribeUrl(origin: string, secret: string, channelId: string): Promise<string> {
  return `${origin}/v1/unsubscribe?c=${channelId}&s=${await hmac(secret, `unsubscribe:${channelId}`)}`;
}

export async function handleUnsubscribe(req: Request, env: UnsubscribeEnv): Promise<Response> {
  const url = new URL(req.url);
  const channelId = url.searchParams.get("c") ?? "";
  const sig = url.searchParams.get("s") ?? "";
  const valid = Boolean(env.UNSUBSCRIBE_SECRET) && UUID.test(channelId) &&
    timingSafeEqual(sig, await hmac(env.UNSUBSCRIBE_SECRET!, `unsubscribe:${channelId}`));
  if (!valid) return page("This link isn't valid", "It may have been copied incompletely.", 400);

  if (req.method === "GET") {
    return page("Stop these alerts?", "You won't get Agent Checklist alerts at this address any more.",
      200, `<form method="post"><button style="font:inherit;padding:8px 16px">Stop alerts</button></form>`);
  }
  await patch(env, "channels", `id=eq.${channelId}&opted_out_at=is.null`, { opted_out_at: new Date().toISOString() });
  return page("Alerts stopped", "This address won't get Agent Checklist alerts any more.");
}

function page(title: string, text: string, status = 200, extra = ""): Response {
  const html = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>${escapeHtml(title)}</title></head><body style="font:16px/1.5 -apple-system,Segoe UI,Helvetica,Arial,sans-serif;max-width:480px;margin:48px auto;padding:0 16px">
<h1 style="font-size:20px">${escapeHtml(title)}</h1><p>${escapeHtml(text)}</p>${extra}</body></html>`;
  return new Response(html, { status, headers: { "content-type": "text/html; charset=utf-8" } });
}
