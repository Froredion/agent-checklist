-- A newer alert on a checklist item replaces the item's older "finished" alerts from its other sessions (docs/PLAN.md
-- §3b, user's ask 2026-11-24).
--
-- A newer alert from the same session already resolves its older ones (20261105060000_stale_alerts.sql). But work
-- often goes on in a new session ("let's continue our windows installer plan"), and then the first session's
-- "finished" alert stayed open next to the new one's. Sessions on the same checklist item are, by the computer's AI's
-- judgment, the same piece of work, so the newest alert on the item stands for it.
--
-- Only "finished" alerts are replaced: a "needs you" or "failed" from another session is that session still waiting on
-- the person. Replaced alerts are resolved (resolved_by 'newer', as for the same session), so they move to the Archive,
-- where the person can still open them. The Worker calls this after recording an alert and after filing or moving a
-- session, and clears the replaced alerts' notifications on the phones.

create function public.checklist_supersede_from_machine(p_token_hash bytea, p_tool text, p_session_id text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_item     uuid;
  v_newest   timestamptz;
  v_resolved uuid[];
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;

  select s.item_id into v_item from public.checklist_sessions s
  where s.machine_id = v_machine.id and s.tool = p_tool and s.session_id = p_session_id and s.item_id is not null;
  if v_item is null then
    return jsonb_build_object('status', 'ok', 'resolved_ids', '[]'::jsonb, 'user_id', v_machine.user_id);
  end if;

  -- The session's newest alert on the item: only alerts older than it are replaced.
  select max(e.created_at) into v_newest from public.checklist_item_events(v_item) e
  where e.machine_id = v_machine.id and e.tool = p_tool and e.session_id = p_session_id;
  if v_newest is null then
    return jsonb_build_object('status', 'ok', 'resolved_ids', '[]'::jsonb, 'user_id', v_machine.user_id);
  end if;

  with old as (
    select e.id from public.checklist_item_events(v_item) e
    where e.type = 'finished' and e.resolved_at is null and e.archived_at is null and e.created_at < v_newest
      and not (e.machine_id = v_machine.id and e.tool = p_tool and e.session_id = p_session_id)
  ), r as (
    update public.events set resolved_at = now(), resolved_by = 'newer'
    where id in (select id from old) and resolved_at is null
    returning id
  )
  select coalesce(array_agg(id), '{}') into v_resolved from r;

  return jsonb_build_object('status', 'ok', 'resolved_ids', to_jsonb(v_resolved), 'user_id', v_machine.user_id);
end
$$;
revoke execute on function public.checklist_supersede_from_machine(bytea, text, text) from public, anon, authenticated;
grant execute on function public.checklist_supersede_from_machine(bytea, text, text) to service_role;
