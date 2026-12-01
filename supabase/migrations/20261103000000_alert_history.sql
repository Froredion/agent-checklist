-- Alert history in the app (docs/PLAN.md §7): open an alert to see its details, archive alerts to tidy the list.
-- Archived alerts are deleted 7 days after archiving, sooner than the plan's normal retention.

-- The summary is opt-in on the machine (off by default) and already goes out by email and push; keeping it lets
-- the app show it again. 200 chars, the same cap the Worker applies.
alter table public.events
  add column summary text check (char_length(summary) <= 200),
  add column archived_at timestamptz;

-- Users archive and restore their own alerts; nothing else on an event is writable.
grant update (archived_at) on public.events to authenticated;
create policy "archive own events" on public.events for update to authenticated
  using (user_id = (select auth.uid())) with check (user_id = (select auth.uid()));

-- ingest_event gains p_summary (optional, so older callers keep working).
drop function public.ingest_event(bytea, text, text, text, text, text, text, int);
create function public.ingest_event(
  p_token_hash bytea, p_tool text, p_type text, p_project text, p_session_id text, p_session_label text,
  p_turn_id text, p_duration_s int, p_summary text default null)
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
                             duration_s, summary)
    values (v_machine.user_id, v_machine.id, p_tool, p_type, p_project, p_session_id, p_session_label, p_turn_id,
            p_duration_s, left(p_summary, 200))
    on conflict (machine_id, tool, session_id, turn_id) where session_id is not null and turn_id is not null
      do nothing
    returning id into v_event_id;
  if v_event_id is null then
    return jsonb_build_object('status', 'deduped');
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
                            'channels', v_channels);
end
$$;

revoke execute on function public.ingest_event(bytea, text, text, text, text, text, text, int, text)
  from public, anon, authenticated;
grant execute on function public.ingest_event(bytea, text, text, text, text, text, text, int, text) to service_role;

-- Run hourly by the Worker's cron trigger.
create or replace function public.purge_old_events()
returns int
language sql security definer set search_path = ''
as $$
  with deleted as (
    delete from public.events e
    where e.created_at < now() - case when public.effective_plan(e.user_id) = 'pro'
                                      then interval '30 days' else interval '24 hours' end
       or e.archived_at < now() - interval '7 days'
    returning 1
  )
  select count(*)::int from deleted
$$;
