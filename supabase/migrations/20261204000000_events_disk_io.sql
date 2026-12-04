-- Less disk reading on events (user's report 2026-12-04: Supabase warned of high disk IO).
--
-- 1. The alert list asks for a user's newest 50 *open* alerts. The only index was (user_id, created_at desc) over all of
--    them, and most alerts are handled or archived, so each load walked the user's whole history (up to 60 days) to
--    find 50 open ones. Live updates reload the list after every alert, on every app, so this ran constantly.
-- 2. The checklist (my_checklist, checklist_item_events) and the session lookups ask for a session's newest alert many
--    times per load. The session index was the dedupe one, (machine_id, tool, session_id, turn_id), so each lookup read
--    every alert of the session from the table and sorted them.
-- 3. The hourly purge read the whole table and called effective_plan() once per row. It now deletes in three indexed
--    passes and asks each user's plan once.

create index if not exists events_open_idx on public.events (user_id, created_at desc)
  where archived_at is null and resolved_at is null;
create index if not exists events_session_created_idx on public.events (machine_id, tool, session_id, created_at desc);
create index if not exists events_created_at_idx on public.events (created_at);
create index if not exists events_archived_at_idx on public.events (archived_at) where archived_at is not null;

create or replace function public.purge_old_events()
returns int
language plpgsql security definer set search_path = ''
as $$
declare
  v_deleted int := 0;
  v_n       int;
begin
  -- Archived over 7 days ago, whatever the plan.
  delete from public.events e where e.archived_at < now() - interval '7 days';
  get diagnostics v_n = row_count; v_deleted := v_deleted + v_n;
  -- Past the longest history (60 days, with a seat).
  delete from public.events e where e.created_at < now() - interval '60 days';
  get diagnostics v_n = row_count; v_deleted := v_deleted + v_n;
  -- Past Free's 7 days, for users without a seat: their plan asked once each, not once per alert.
  delete from public.events e
  where e.created_at < now() - interval '7 days'
    and e.user_id in (
      select u.user_id from (select distinct o.user_id from public.events o
                             where o.created_at < now() - interval '7 days') u
      where public.effective_plan(u.user_id) <> 'pro');
  get diagnostics v_n = row_count; v_deleted := v_deleted + v_n;

  delete from public.session_notes n
    where n.updated_at < now() - interval '60 days'
      and not exists (select 1 from public.events e
                      where e.machine_id = n.machine_id and e.tool = n.tool and e.session_id = n.session_id);
  delete from public.device_codes where expires_at < now();
  delete from public.checklist_items where checked_at < now() - interval '4 days';
  delete from public.checklist_sessions where item_id is null and claimed_at < now() - interval '1 day';
  return v_deleted;
end
$$;

analyze public.events;
