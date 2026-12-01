-- Alerts from the user's other computers show on this one too (docs/PLAN.md §4.4). Until now a computer only showed
-- its own sessions' alerts, so one from another computer reached the phones and nothing else.
--
-- agentping watch asks with where it got to (p_since, the cursor from its last answer; null the first time, which
-- answers with a cursor and no alerts, so turning this on never shows a backlog) and the alerts it is showing
-- (p_shown). It gets the alerts sent since from the account's other computers that are still open, and which of the
-- ones it shows are open no longer (handled, archived, deleted, or never this account's), to take away.
--
-- Only alerts that were sent: events are recorded for the app's list even when the user's rules kept them from being
-- sent, so the same rules are applied here, and without a seat nothing is answered once the month's free alerts are
-- used up. poll_s is how soon to ask again: rarely for an account with no other computer.
create function public.alerts_elsewhere(p_token_hash bytea, p_since timestamptz, p_shown uuid[])
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine public.machines;
  v_rules   public.rules;
  v_types   text[];
  v_others  boolean;
  v_alerts  jsonb := '[]';
  v_gone    jsonb;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;

  select coalesce(jsonb_agg(s.id), '[]') into v_gone
    from unnest(coalesce(p_shown, '{}')) as s(id)
    where not exists (select 1 from public.events e
                      where e.id = s.id and e.user_id = v_machine.user_id
                        and e.archived_at is null and e.resolved_at is null);

  v_others := exists (select 1 from public.machines m
                      where m.user_id = v_machine.user_id and m.id <> v_machine.id and m.revoked_at is null);

  if v_others and p_since is not null
     and (public.has_seat(v_machine.user_id) or public.free_alerts_left(v_machine.user_id, v_machine.id) > 0) then
    select * into v_rules from public.rules where user_id = v_machine.user_id;
    v_types := coalesce(v_rules.event_types, '{finished,needs_input,failed}');
    select coalesce(jsonb_agg(to_jsonb(a) order by a.created_s), '[]') into v_alerts from (
      select e.id, e.type, e.tool, m.name as machine, e.project, e.session_label, e.session_note, e.summary,
             e.duration_s, e.app, e.link, extract(epoch from e.created_at)::bigint as created_s
      from public.events e join public.machines m on m.id = e.machine_id
      where e.user_id = v_machine.user_id and e.machine_id <> v_machine.id
        and e.created_at > greatest(p_since, now() - interval '24 hours')
        and e.archived_at is null and e.resolved_at is null
        and (e.tool = 'cmd' or e.type = any (v_types))
        and (e.project is null or not (e.project = any (coalesce(v_rules.muted_projects, '{}'))))
        and not (e.type = 'finished' and e.duration_s is not null
                 and e.duration_s < coalesce(v_rules.min_duration_s, 0))
      order by e.created_at desc limit 20
    ) a;
  end if;

  -- The cursor overlaps the last few seconds, for an alert whose transaction began before this one and ends after;
  -- the computer skips what it already shows.
  return jsonb_build_object('status', 'ok', 'cursor', now() - interval '5 seconds', 'alerts', v_alerts,
                            'gone', v_gone, 'poll_s', case when v_others then 15 else 600 end);
end;
$$;

revoke execute on function public.alerts_elsewhere(bytea, timestamptz, uuid[]) from public, anon, authenticated;
grant execute on function public.alerts_elsewhere(bytea, timestamptz, uuid[]) to service_role;
