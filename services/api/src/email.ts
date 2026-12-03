// Alert emails, sent with Cloudflare Email Service (the `send_email` binding).
// The HTML is a fixed template; every value from the event is escaped and nothing else is interpolated.

import { appName, formatDuration, openUrl, SessionEvent, shortSessionId, TOOL_NAMES } from "./events";

export interface EmailEnv {
  EMAIL?: SendEmail;
  EMAIL_FROM?: string;
  APP_URL?: string;
  // Tests and local dev only: POST each email here as JSON instead of sending it.
  EMAIL_SINK_URL?: string;
}

export interface AlertEmail {
  subject: string;
  text: string;
  html: string;
  headers?: Record<string, string>;
}

const STATUS = {
  finished: { emoji: "✅", verb: "finished", badge: "Finished", fg: "#166534", bg: "#dcfce7" },
  needs_input: { emoji: "⏳", verb: "needs you", badge: "Needs your input", fg: "#92400e", bg: "#fef3c7" },
  failed: { emoji: "❌", verb: "failed", badge: "Failed", fg: "#991b1b", bg: "#fee2e2" },
} as const;

export function buildAlertEmail(e: SessionEvent, unsubscribeUrl?: string, appUrl = "https://agent-ping.com"): AlertEmail {
  const st = STATUS[e.type];
  const tool = TOOL_NAMES[e.tool] ?? e.tool;
  const name = e.session_label ?? e.project ?? tool;
  const short = name.length > 50 ? `${name.slice(0, 49)}…` : name;
  const subject = `${st.emoji} ${short} ${st.verb} · ${e.machine}`;
  const id = e.session_id ? shortSessionId(e.session_id) : undefined;

  const details: [string, string][] = [];
  // The heading is already the session's name; the row adds the short id that tells same-named sessions apart.
  if (id) details.push(["Session", `#${id}`]);
  if (e.session_note) details.push(["Note", e.session_note]);
  if (e.project) details.push(["Project", e.project]);
  details.push(["Machine", e.machine], ["App", appName(e, true)]);
  if (e.duration_s !== undefined) details.push(["Took", formatDuration(e.duration_s)]);

  const preheader = [e.project, appName(e), e.duration_s !== undefined ? formatDuration(e.duration_s) : undefined]
    .filter(Boolean).join(" · ");
  const rows = details.map(([k, v]) => `<tr>
<td class="muted" style="padding:6px 0;width:96px;vertical-align:top;color:#6b7280;font-size:14px">${k}</td>
<td class="fg" style="padding:6px 0;color:#111827;font-size:14px">${escapeHtml(v)}</td></tr>`).join("");
  const message = e.summary ? `<tr><td style="padding:16px 0 0">
<div class="note" style="background:#f9fafb;border-left:3px solid ${st.fg};padding:10px 14px;color:#374151;font-size:14px">${escapeHtml(e.summary)}</div>
</td></tr>` : "";
  const open = e.link ? openUrl(e.link, appUrl.replace(/\/$/, "")) : undefined;
  // Shows the session's own address, but goes where the button goes: a desktop app link has to pass through /open.
  const button = open ? `<tr><td style="padding:20px 0 0;font-size:13px;line-height:18px;word-break:break-all"><a href="${escapeHtml(open)}" style="color:#16a34a;text-decoration:underline">${escapeHtml(e.link!)}</a></td></tr>
<tr><td style="padding:10px 0 0">
<a href="${escapeHtml(open)}" style="display:inline-block;background:#111827;color:#ffffff;padding:10px 18px;border-radius:8px;font-size:14px;font-weight:600;text-decoration:none">Open session</a>
</td></tr>` : "";
  const notice = e.notice ? `<tr><td class="muted" style="padding:16px 0 0;color:#6b7280;font-size:13px">${escapeHtml(e.notice)}</td></tr>` : "";
  const footer = unsubscribeUrl
    ? `You're getting this because alerts are on for this address. <a href="${escapeHtml(unsubscribeUrl)}" class="muted" style="color:#6b7280;text-decoration:underline">Stop alerts to this address</a>`
    : "You're getting this because alerts are on for this address.";

  const html = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<title>${escapeHtml(subject)}</title>
<style>
@media (prefers-color-scheme: dark) {
  .bg { background:#0b0b0c !important; } .card { background:#18181b !important; border-color:#27272a !important; }
  .fg { color:#f4f4f5 !important; } .muted { color:#a1a1aa !important; } .note { background:#27272a !important; color:#e4e4e7 !important; }
  .rule { border-color:#27272a !important; }
}
@media (max-width:520px) { .card { padding:20px !important; } }
</style></head>
<body class="bg" style="margin:0;padding:0;background:#f4f4f5;-webkit-text-size-adjust:100%">
<div style="display:none;max-height:0;overflow:hidden;opacity:0">${escapeHtml(preheader)}</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="bg" style="background:#f4f4f5">
<tr><td align="center" style="padding:32px 16px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px">
<tr><td class="fg" style="padding:0 4px 14px;font-size:14px;font-weight:600;color:#111827;letter-spacing:-0.01em">Agent Checklist</td></tr>
<tr><td class="card" style="background:#ffffff;border:1px solid #e4e4e7;border-radius:12px;padding:28px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0">
<tr><td><span style="display:inline-block;padding:3px 10px;border-radius:999px;background:${st.bg};color:${st.fg};font-size:12px;font-weight:600">${st.emoji} ${st.badge}</span></td></tr>
<tr><td class="fg" style="padding:14px 0 4px;font-size:20px;line-height:1.3;font-weight:600;color:#111827">${escapeHtml(short)}</td></tr>
<tr><td class="muted" style="padding:0 0 16px;font-size:14px;color:#6b7280">${escapeHtml(`${tool} ${st.verb} on ${e.machine}`)}</td></tr>
<tr><td class="rule" style="border-top:1px solid #e4e4e7;padding-top:10px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0">${rows}</table></td></tr>
${message}
${button}
${notice}
</table></td></tr>
<tr><td class="muted" style="padding:16px 4px 0;font-size:12px;line-height:1.5;color:#6b7280">${footer}</td></tr>
</table></td></tr></table></body></html>`;

  const text = [
    `${st.emoji} ${short}: ${tool} ${st.verb} on ${e.machine}`,
    "",
    ...details.map(([k, v]) => `${k}: ${v}`),
    ...(e.summary ? ["", e.summary] : []),
    ...(open ? ["", `Open session: ${open}`] : []),
    ...(e.notice ? ["", e.notice] : []),
    "",
    "— Agent Checklist",
    ...(unsubscribeUrl ? [`Stop alerts to this address: ${unsubscribeUrl}`] : []),
  ].join("\n");

  // One-click unsubscribe (RFC 8058), which Gmail and Yahoo expect from senders of automated mail.
  const headers = unsubscribeUrl
    ? { "List-Unsubscribe": `<${unsubscribeUrl}>`, "List-Unsubscribe-Post": "List-Unsubscribe=One-Click" }
    : undefined;
  return { subject, text, html, headers };
}

// "Ana invited you to Acme on Agent Checklist": the org's invite, with the link that accepts it (src/billing.ts).
export function buildInviteEmail(orgName: string, invitedBy: string | null, link: string, withSeat: boolean): AlertEmail {
  const who = invitedBy ?? "Someone";
  const subject = `${who} invited you to ${orgName} on Agent Checklist`;
  const what = withSeat
    ? "A paid seat is waiting for you: you'll get alerts on your phone, and by email if you turn that on in the app, when your coding agent sessions finish or need you."
    : "Join to get alerts when your coding agent sessions finish or need you. An admin can give you a seat.";
  const html = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<title>${escapeHtml(subject)}</title>
<style>
@media (prefers-color-scheme: dark) {
  .bg { background:#0b0b0c !important; } .card { background:#18181b !important; border-color:#27272a !important; }
  .fg { color:#f4f4f5 !important; } .muted { color:#a1a1aa !important; }
}
</style></head>
<body class="bg" style="margin:0;padding:0;background:#f4f4f5">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="bg" style="background:#f4f4f5">
<tr><td align="center" style="padding:32px 16px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px">
<tr><td class="fg" style="padding:0 4px 14px;font-size:14px;font-weight:600;color:#111827">Agent Checklist</td></tr>
<tr><td class="card" style="background:#ffffff;border:1px solid #e4e4e7;border-radius:12px;padding:28px">
<div class="fg" style="font-size:20px;line-height:1.3;font-weight:600;color:#111827;padding:0 0 10px">Join ${escapeHtml(orgName)}</div>
<div class="muted" style="font-size:14px;line-height:1.5;color:#4b5563;padding:0 0 20px">${escapeHtml(who)} invited you to
${escapeHtml(orgName)} on Agent Checklist. ${escapeHtml(what)}</div>
<a href="${escapeHtml(link)}" style="display:inline-block;background:#16a34a;color:#ffffff;padding:11px 20px;border-radius:8px;font-size:14px;font-weight:600;text-decoration:none">Accept invite</a>
<div class="muted" style="font-size:12px;color:#6b7280;padding:20px 0 0">The invite works for 14 days, only for this address.</div>
</td></tr></table></td></tr></table></body></html>`;
  const text = [`${who} invited you to ${orgName} on Agent Checklist.`, "", what, "", `Accept: ${link}`, "",
                "The invite works for 14 days, only for this address.", "", "— Agent Checklist"].join("\n");
  return { subject, text, html };
}

export function buildPairEmail(link: string): AlertEmail {
  const subject = "Add a computer to Agent Checklist";
  const what = "Open this link on the computer you want to add. It gives you one command to paste into a terminal, and that's all the computer needs.";
  const note = "The link works once and expires in about an hour. Didn't ask for this? You can ignore it.";
  const html = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<title>${escapeHtml(subject)}</title>
<style>
@media (prefers-color-scheme: dark) {
  .bg { background:#0b0b0c !important; } .card { background:#18181b !important; border-color:#27272a !important; }
  .fg { color:#f4f4f5 !important; } .muted { color:#a1a1aa !important; }
}
</style></head>
<body class="bg" style="margin:0;padding:0;background:#f4f4f5">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="bg" style="background:#f4f4f5">
<tr><td align="center" style="padding:32px 16px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px">
<tr><td class="fg" style="padding:0 4px 14px;font-size:14px;font-weight:600;color:#111827">Agent Checklist</td></tr>
<tr><td class="card" style="background:#ffffff;border:1px solid #e4e4e7;border-radius:12px;padding:28px">
<div class="fg" style="font-size:20px;line-height:1.3;font-weight:600;color:#111827;padding:0 0 10px">Add a computer</div>
<div class="muted" style="font-size:14px;line-height:1.5;color:#4b5563;padding:0 0 20px">${escapeHtml(what)}</div>
<a href="${escapeHtml(link)}" style="display:inline-block;background:#16a34a;color:#ffffff;padding:11px 20px;border-radius:8px;font-size:14px;font-weight:600;text-decoration:none">Add this computer</a>
<div class="muted" style="font-size:12px;color:#6b7280;padding:20px 0 0">${escapeHtml(note)}</div>
</td></tr></table></td></tr></table></body></html>`;
  const text = [what, "", link, "", note, "", "— Agent Checklist"].join("\n");
  return { subject, text, html };
}

// Returns whether the email went out. A failed send is logged, never thrown: other channels may still work.
export async function sendEmail(env: EmailEnv, to: string, mail: AlertEmail): Promise<boolean> {
  if (!env.EMAIL_FROM) return false;
  try {
    if (env.EMAIL_SINK_URL) {
      const res = await fetch(env.EMAIL_SINK_URL, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ from: env.EMAIL_FROM, to, ...mail }),
      });
      return res.ok;
    }
    if (!env.EMAIL) return false;
    await env.EMAIL.send({ from: env.EMAIL_FROM, to, ...mail });
    return true;
  } catch (err) {
    console.error("email send failed", err);
    return false;
  }
}

export function escapeHtml(s: string): string {
  return s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);
}
