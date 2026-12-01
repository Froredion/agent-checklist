-- A link back to the session on each alert, and clearing an alert's notification from the phone once the user is
-- back at the session (docs/PLAN.md §3).
-- The hook sends `link` where the session has one: claude.ai for a Remote Control or cloud session, the Claude
-- desktop app's claude://code/continue for one of its local sessions. Only those two forms are stored, so an alert
-- never carries a link somewhere else. Resolving now returns the alerts it resolved, so the Worker can send the
-- user's phones a silent push that removes their notifications.

alter table public.events
  add column link text check (char_length(link) <= 200
                              and link ~ '^(https://claude\.ai/code/session_[A-Za-z0-9_-]+|claude://code/continue\?session=local_[A-Za-z0-9-]+)$');

-- ingest_event gains p_link, and returns the needs_input alerts a `finished` resolved (`resolved_ids`) with the user,
-- whatever happens to the new alert itself.
drop function public.ingest_event(bytea, text, text, text, text, text, text, int, text, text, text);
create function public.ingest_event(
  p_token_hash bytea, p_tool text, p_type text, p_project text, p_session_id text, p_session_label text,
  p_turn_id text, p_duration_s int, p_summary text default null, p_app text default null, p_tab text default null,
  p_link text default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_rules    public.rules;
  v_event_id uuid;
  v_resolved uuid[] := '{}';
  v_channels jsonb;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if v_machine.last_seen_at is null or v_machine.last_seen_at < now() - interval '5 minutes' then
    update public.machines set last_seen_at = now() where id = v_machine.id;
  end if;

  insert into public.events (user_id, machine_id, tool, type, project, session_id, session_label, turn_id,
                             duration_s, summary, app, tab, link)
    values (v_machine.user_id, v_machine.id, p_tool, p_type, p_project, p_session_id, p_session_label, p_turn_id,
            p_duration_s, left(p_summary, 200), left(p_app, 40), left(p_tab, 40), p_link)
    on conflict (machine_id, tool, session_id, turn_id) where session_id is not null and turn_id is not null
      do nothing
    returning id into v_event_id;
  if v_event_id is null then
    return jsonb_build_object('status', 'deduped');
  end if;

  if p_type = 'finished' and p_session_id is not null then
    with r as (
      update public.events set resolved_at = now()
      where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id
        and type = 'needs_input' and resolved_at is null
      returning id
    )
    select coalesce(array_agg(id), '{}') into v_resolved from r;
  end if;

  select * into v_rules from public.rules where user_id = v_machine.user_id;
  if not (p_type = any (coalesce(v_rules.event_types, '{finished,needs_input,failed}')))
     or p_project = any (coalesce(v_rules.muted_projects, '{}'))
     or (p_type = 'finished' and p_duration_s is not null and p_duration_s < coalesce(v_rules.min_duration_s, 0)) then
    return jsonb_build_object('status', 'filtered', 'event_id', v_event_id, 'machine_name', v_machine.name,
                              'user_id', v_machine.user_id, 'resolved_ids', to_jsonb(v_resolved));
  end if;

  with sent as (
    update public.channels c set last_used_at = now()
    where c.user_id = v_machine.user_id and c.verified_at is not null and c.opted_out_at is null
      and c.disabled_at is null and p_type = any (c.event_types)
      and (c.kind <> 'imessage' or c.machine_id = v_machine.id)
    returning c.id, c.kind, c.address
  )
  select coalesce(jsonb_agg(jsonb_build_object('id', id, 'kind', kind, 'address', address)), '[]') into v_channels
    from sent;

  return jsonb_build_object('status', 'accepted', 'event_id', v_event_id, 'machine_name', v_machine.name,
                            'user_id', v_machine.user_id, 'hold_s', coalesce(v_rules.hold_s, 30),
                            'channels', v_channels, 'resolved_ids', to_jsonb(v_resolved));
end
$$;

revoke execute on function public.ingest_event(bytea, text, text, text, text, text, text, int, text, text, text, text)
  from public, anon, authenticated;
grant execute on function public.ingest_event(bytea, text, text, text, text, text, text, int, text, text, text, text)
  to service_role;

-- Same as before, plus which alerts it resolved and whose they are.
create or replace function public.resolve_session(p_token_hash bytea, p_tool text, p_session_id text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_resolved uuid[];
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;

  with r as (
    update public.events set resolved_at = now()
    where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id and resolved_at is null
    returning id
  )
  select coalesce(array_agg(id), '{}') into v_resolved from r;
  return jsonb_build_object('status', 'ok', 'resolved', cardinality(v_resolved), 'resolved_ids', to_jsonb(v_resolved),
                            'user_id', v_machine.user_id);
end
$$;

-- The phones to tell about resolved alerts: the user's verified app channels that are still on.
create function public.push_addresses(p_user_id uuid)
returns text[]
language sql security definer set search_path = ''
as $$
  select coalesce(array_agg(address), '{}') from public.channels
  where user_id = p_user_id and kind = 'expo' and verified_at is not null and opted_out_at is null
    and disabled_at is null
$$;

revoke execute on function public.push_addresses(uuid) from public, anon, authenticated;
grant execute on function public.push_addresses(uuid) to service_role;
