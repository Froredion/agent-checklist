// Sign-in and API calls shared by /billing and /invite. Same emailed-code sign-in as /activate, remembered under the
// same key, so signing in on one page signs in on the others.
(() => {
  const { supabaseUrl, apiUrl } = window.AGENT_PING;
  const SAVED = "agentping.activate.session";
  const ERRORS = {
    otp_expired: "That sign-in code is wrong or has expired. Check the latest email, or send a new code.",
    over_email_send_rate_limit: "Too many codes sent. Wait a minute, then try again.",
    not_signed_in: "You were signed out. Sign in again.",
    not_allowed: "Only an admin of this organization can do that.",
    already_subscribed: "This organization already has a subscription. Change its seats instead.",
    seats_in_use: "More seats are handed out than that. Take some back first.",
    no_subscription: "This organization has no subscription yet.",
    already_member: "That person is already in this organization.",
    personal_org: "Make an organization to invite people; your personal one is just for you.",
    rate_limited: "Too many invites today. Try again tomorrow.",
    invalid: "That doesn't look like an email address.",
    not_configured: "Billing isn't open yet. Try again soon.",
  };

  const account = { token: null, email: null };

  function remember(session) {
    account.token = session.access_token;
    account.email = session.user?.email ?? account.email;
    try { localStorage.setItem(SAVED, JSON.stringify({ refresh_token: session.refresh_token, email: account.email })); } catch {}
  }
  function forget() {
    account.token = null;
    account.email = null;
    try { localStorage.removeItem(SAVED); } catch {}
  }
  async function resume() {
    let saved = null;
    try { saved = JSON.parse(localStorage.getItem(SAVED) ?? "null"); } catch {}
    if (!saved?.refresh_token) return false;
    try {
      remember(await supabase("/auth/v1/token?grant_type=refresh_token", { refresh_token: saved.refresh_token }));
      return true;
    } catch {
      forget();
      return false;
    }
  }

  function message(json, fallback) {
    const code = json.error_code ?? json.error ?? json.message;
    return ERRORS[code] ?? json.hint ?? json.msg ?? json.message ?? fallback;
  }

  // Supabase Auth and PostgREST (our RPCs raise short codes with a hint).
  async function supabase(path, body, token) {
    const res = await fetch(supabaseUrl + path, {
      method: "POST",
      headers: { "content-type": "application/json", ...(token ? { authorization: `Bearer ${token}` } : {}) },
      body: JSON.stringify(body),
    });
    const text = await res.text();
    const json = text ? JSON.parse(text) : null;
    if (!res.ok) throw new Error(message(json ?? {}, "Something went wrong. Try again."));
    return json;
  }

  const rpc = (fn, args = {}) => supabase(`/rest/v1/rpc/${fn}`, args, account.token);
  const anonRpc = (fn, args = {}) => supabase(`/rest/v1/rpc/${fn}`, args);

  // The Worker's billing routes.
  async function api(path, body) {
    const res = await fetch(apiUrl + path, {
      method: "POST",
      headers: { authorization: `Bearer ${account.token}`, "content-type": "application/json" },
      body: JSON.stringify(body),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(message(json, "Something went wrong. Try again."));
    return json;
  }

  const sendCode = (email) => supabase("/auth/v1/otp", { email, create_user: true });
  async function verifyCode(email, code) {
    remember(await supabase("/auth/v1/verify", { type: "email", email, token: code }));
  }

  window.Account = { account, resume, forget, sendCode, verifyCode, rpc, anonRpc, api };
})();
