# Security

Please don't report security problems in public issues.

Report them privately by email to support@agent-ping.com with "Security" in the subject. Include what you found, how to reproduce it, and what
an attacker could do with it.

We'll answer within a few days, keep you updated while we fix it, and credit you when the fix ships unless you'd
rather not be named.

## Scope

- The `agentping` CLI, its hooks and its watcher (`cli/`)
- The API Worker (`services/api/`) and the database schema and policies (`supabase/`)
- The phone and desktop apps (`apps/mobile/`, `apps/desktop/`)
- agent-checklist.com and agent-ping.com, including the install scripts (`apps/web/`)

Please test against your own account and computers only, and don't run load or spam tests against the hosted service.
