-- Any session link the user sets up, not just Claude's two (docs/PLAN.md §3). `pingback config set session-link`
-- fills a template per computer, for a session viewer of the user's own (a web UI, another client), so links may be
-- any http(s) address or an app's own scheme. Schemes that run code or read local data in a browser stay refused,
-- and so do spaces, control characters and the characters that would break out of an HTML attribute. The scheme
-- must be lower case, so JavaScript:// can't slip past the list.
alter table public.events drop constraint events_link_check;
alter table public.events add constraint events_link_check check (
  char_length(link) <= 500
  and link ~ '^[a-z][a-z0-9+.-]{0,31}://[^[:space:][:cntrl:]"<>\\`]+$'
  and split_part(link, ':', 1) not in ('javascript', 'vbscript', 'data', 'file', 'blob', 'about'));
