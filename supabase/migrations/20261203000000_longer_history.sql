-- Longer alert history (2026-12-03, PLAN.md §10): Free keeps alerts 7 days (was 24 hours), a seat 60 days (was 30).
-- Archived alerts still go 7 days after archiving. Otherwise the same as 20261123000000_checklist.sql's version.
create or replace function public.purge_old_events()
returns int
language plpgsql security definer set search_path = ''
as $$
declare
  v_deleted int;
begin
  with deleted as (
    delete from public.events e
    where e.created_at < now() - case when public.effective_plan(e.user_id) = 'pro'
                                      then interval '60 days' else interval '7 days' end
       or e.archived_at < now() - interval '7 days'
    returning 1
  )
  select count(*)::int into v_deleted from deleted;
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
