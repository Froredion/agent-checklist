-- Stale "finished" alerts (docs/PLAN.md §3). An alert used to stay open until the user typed in its session again,
-- so one they had already looked at stayed on the phone and the computer. Now a newer alert from a session replaces
-- its older open ones (resolved, so the phone clears them), and pingback watch resolves a session when the user looks
-- at it on the computer (its tab brought to the front, or its notification clicked; over /v1/sessions/resolve as
-- before). Opening an alert on the phone doesn't count: the computer's notification is the reminder to go back.
-- events.resolved_by says which: 'computer' (back at the session) or 'newer' (replaced by a newer alert).

alter table public.events add column resolved_by text check (resolved_by in ('computer', 'newer'));

update public.events set resolved_by = 'computer' where resolved_at is not null;

-- Same as in 20261105020000, except that every newer alert resolves the session's older open ones.
create or replace function public.ingest_event(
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
  v_note     text;
  v_paid     boolean;
  v_left     int;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if v_machine.last_seen_at is null or v_machine.last_seen_at < now() - interval '5 minutes' then
    update public.machines set last_seen_at = now() where id = v_machine.id;
  end if;

  select note into v_note from public.session_notes
    where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id;

  insert into public.events (user_id, machine_id, tool, type, project, session_id, session_label, turn_id,
                             duration_s, summary, app, tab, link, session_note)
    values (v_machine.user_id, v_machine.id, p_tool, p_type, p_project, p_session_id, p_session_label, p_turn_id,
            p_duration_s, left(p_summary, 200), left(p_app, 40), left(p_tab, 40), p_link, v_note)
    on conflict (machine_id, tool, session_id, turn_id) where session_id is not null and turn_id is not null
      do nothing
    returning id into v_event_id;
  if v_event_id is null then
    return jsonb_build_object('status', 'deduped');
  end if;

  -- The session's older open alerts are out of date now. A `finished` after a `needs_input` means the prompt was
  -- answered at the computer; anything else is replaced by this one.
  if p_session_id is not null then
    with r as (
      update public.events
      set resolved_at = now(),
          resolved_by = case when type = 'needs_input' and p_type = 'finished' then 'computer' else 'newer' end
      where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id
        and id <> v_event_id and resolved_at is null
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

  v_paid := public.has_seat(v_machine.user_id);
  if not v_paid then
    v_left := public.free_alerts_left(v_machine.user_id, v_machine.id);
    if v_left = 0 and not public.is_test_alert(p_tool, p_project) then
      return jsonb_build_object('status', 'no_alerts_left', 'event_id', v_event_id, 'machine_name', v_machine.name,
                                'user_id', v_machine.user_id, 'resolved_ids', to_jsonb(v_resolved));
    end if;
  end if;

  with sent as (
    update public.channels c set last_used_at = now()
    where c.user_id = v_machine.user_id and c.verified_at is not null and c.opted_out_at is null
      and c.disabled_at is null and p_type = any (c.event_types)
      and (c.kind <> 'imessage' or c.machine_id = v_machine.id)
      and (v_paid or c.kind <> 'email')
    returning c.id, c.kind, c.address
  )
  select coalesce(jsonb_agg(jsonb_build_object('id', id, 'kind', kind, 'address', address)), '[]') into v_channels
    from sent;

  return jsonb_build_object('status', 'accepted', 'event_id', v_event_id, 'machine_name', v_machine.name,
                            'user_id', v_machine.user_id, 'hold_s', coalesce(v_rules.hold_s, 30),
                            'channels', v_channels, 'resolved_ids', to_jsonb(v_resolved), 'session_note', v_note,
                            'free_left', v_left);
end
$$;

-- Same as in 20261104000000, and records who resolved them.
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
    update public.events set resolved_at = now(), resolved_by = 'computer'
    where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id and resolved_at is null
    returning id
  )
  select coalesce(array_agg(id), '{}') into v_resolved from r;
  return jsonb_build_object('status', 'ok', 'resolved', cardinality(v_resolved), 'resolved_ids', to_jsonb(v_resolved),
                            'user_id', v_machine.user_id);
end
$$;
