// Public settings for the browser pages. Supabase is reached through the Worker, which holds its key and rate-limits
// each account (services/api/src/proxy.ts); nothing here is secret.
window.AGENT_PING = {
  supabaseUrl: "https://pingback-api.ericksontalaue.workers.dev/sb",
  apiUrl: "https://pingback-api.ericksontalaue.workers.dev",      // seats, invites, Stripe (services/api/src/billing.ts)
};
