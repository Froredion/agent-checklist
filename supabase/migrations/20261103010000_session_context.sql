-- Where a session runs, and clearing alerts the user already handled (docs/PLAN.md §3).
-- The hook reports the app (iTerm, Cursor, ...) and a tab hint; it reports when the user is back at a session, which
-- resolves its open alerts; and the Worker holds each alert for rules.hold_s before sending, so a resolved one is
-- never sent.

alter table public.events
  add column app text check (char_length(app) <= 40),
  add column tab text check (char_length(tab) <= 40),
  add column resolved_at timestamptz;

alter table public.rules
  add column hold_s int not null default 30 check (hold_s between 0 and 300);

-- ingest_event gains p_app and p_tab (optional, so older callers keep working), returns the user and hold_s for the
-- Worker's hold, and a `finished` resolves the session's open needs_input alerts: the prompt was answered.
drop function public.ingest_event(bytea, text, text, text, text, text, text, int, text);
create function public.ingest_event(
  p_token_hash bytea, p_tool text, p_type text, p_project text, p_session_id text, p_session_label text,
  p_turn_id text, p_duration_s int, p_summary text default null, p_app text default null, p_tab text default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_rules    public.rules;
  v_event_id uuid;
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
                             duration_s, summary, app, tab)
    values (v_machine.user_id, v_machine.id, p_tool, p_type, p_project, p_session_id, p_session_label, p_turn_id,
            p_duration_s, left(p_summary, 200), left(p_app, 40), left(p_tab, 40))
    on conflict (machine_id, tool, session_id, turn_id) where session_id is not null and turn_id is not null
      do nothing
    returning id into v_event_id;
  if v_event_id is null then
    return jsonb_build_object('status', 'deduped');
  end if;

  if p_type = 'finished' and p_session_id is not null then
    update public.events set resolved_at = now()
    where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id
      and type = 'needs_input' and resolved_at is null;
  end if;

  select * into v_rules from public.rules where user_id = v_machine.user_id;
  if not (p_type = any (coalesce(v_rules.event_types, '{finished,needs_input,failed}')))
     or p_project = any (coalesce(v_rules.muted_projects, '{}'))
     or (p_type = 'finished' and p_duration_s is not null and p_duration_s < coalesce(v_rules.min_duration_s, 0)) then
    return jsonb_build_object('status', 'filtered', 'event_id', v_event_id, 'machine_name', v_machine.name);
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
                            'channels', v_channels);
end
$$;

revoke execute on function public.ingest_event(bytea, text, text, text, text, text, text, int, text, text, text)
  from public, anon, authenticated;
grant execute on function public.ingest_event(bytea, text, text, text, text, text, text, int, text, text, text)
  to service_role;

-- The user is back at a session (their next prompt, an answered permission prompt, or the session closed): its
-- open alerts on this machine are handled.
create function public.resolve_session(p_token_hash bytea, p_tool text, p_session_id text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_resolved int;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;

  update public.events set resolved_at = now()
  where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id and resolved_at is null;
  get diagnostics v_resolved = row_count;
  return jsonb_build_object('status', 'ok', 'resolved', v_resolved);
end
$$;

revoke execute on function public.resolve_session(bytea, text, text) from public, anon, authenticated;
grant execute on function public.resolve_session(bytea, text, text) to service_role;

-- The Worker's hold: of these events, the ones still worth sending.
create function public.unresolved_events(p_ids uuid[])
returns uuid[]
language sql security definer set search_path = ''
as $$
  select coalesce(array_agg(id), '{}') from public.events where id = any (p_ids) and resolved_at is null
$$;

revoke execute on function public.unresolved_events(uuid[]) from public, anon, authenticated;
grant execute on function public.unresolved_events(uuid[]) to service_role;
