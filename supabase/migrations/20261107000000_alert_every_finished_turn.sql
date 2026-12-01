-- Every finished turn sends an alert, however short (docs/PLAN.md §3). A turn that ends quickly looks just like one still
-- running, so skipping it leaves you waiting on a session that's already done. ingest_event was also dropping anything
-- under this 30s default, whatever the CLI's own cutoff said. min_duration_s stays for anyone who wants a minimum. No screen
-- sets it, so a 30 or a 2 is an old default.

alter table public.rules alter column min_duration_s set default 0;

update public.rules set min_duration_s = 0 where min_duration_s in (2, 30);
