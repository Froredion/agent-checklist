-- Archiving an alert takes its notification off every device (docs/PLAN.md §3).

-- The phones to tell, now without the one that did the archiving: it has removed its own, and iOS rations background
-- pushes, so one sent to itself could cost a later clear that matters.
drop function public.push_addresses(uuid);
create function public.push_addresses(p_user_id uuid, p_except uuid default null)
returns text[]
language sql security definer set search_path = ''
as $$
  select coalesce(array_agg(address), '{}') from public.channels
  where user_id = p_user_id and kind = 'expo' and verified_at is not null and opted_out_at is null
    and disabled_at is null and id is distinct from p_except
$$;

revoke execute on function public.push_addresses(uuid, uuid) from public, anon, authenticated;
grant execute on function public.push_addresses(uuid, uuid) to service_role;

-- A computer asks about the sessions it's showing a notification for. A session counts as cleared when its newest
-- alert from this machine is archived, and archived_s lets the computer ignore an archive older than its notification:
-- that notification is for an alert the server hasn't heard about yet.
create function public.cleared_sessions(p_token_hash bytea, p_sessions jsonb)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine public.machines;
  v_cleared jsonb;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;

  select coalesce(jsonb_agg(jsonb_build_object('tool', q.tool, 'session_id', q.session_id,
                                               'archived_s', extract(epoch from newest.archived_at)::bigint)), '[]')
    into v_cleared
    from jsonb_to_recordset(p_sessions) as q(tool text, session_id text)
    cross join lateral (
      select e.archived_at from public.events e
      where e.machine_id = v_machine.id and e.tool = q.tool and e.session_id = q.session_id
      order by e.created_at desc limit 1
    ) newest
    where newest.archived_at is not null;

  return jsonb_build_object('status', 'ok', 'cleared', v_cleared);
end;
$$;

revoke execute on function public.cleared_sessions(bytea, jsonb) from public, anon, authenticated;
grant execute on function public.cleared_sessions(bytea, jsonb) to service_role;
