-- Nothing ever deleted device codes, and anyone can make one, so the table could grow without end (docs/PLAN.md §8).
-- An expired code is already treated like a missing one, and the 10-minute count of approval pushes only looks at codes
-- that haven't expired, so the hourly purge can take them as soon as they lapse.
create index device_codes_expires_at_idx on public.device_codes (expires_at);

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
                                      then interval '30 days' else interval '24 hours' end
       or e.archived_at < now() - interval '7 days'
    returning 1
  )
  select count(*)::int into v_deleted from deleted;
  delete from public.session_notes n
    where n.updated_at < now() - interval '30 days'
      and not exists (select 1 from public.events e
                      where e.machine_id = n.machine_id and e.tool = n.tool and e.session_id = n.session_id);
  delete from public.device_codes where expires_at < now();
  return v_deleted;
end
$$;
