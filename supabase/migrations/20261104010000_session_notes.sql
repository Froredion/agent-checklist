-- Session notes (docs/PLAN.md §3): the user's own line on what a session is for, e.g. "Stripe webhook retries, don't
-- merge yet". Session titles and first prompts often don't say; the user does. Set from an alert in the app, it
-- belongs to the session (machine + tool + session id), so every later alert from that session carries it, and
-- clearing it goes back to the automatic label.
-- events.session_note is a copy, so the app reads alerts from one table: ingest_event copies the note onto each new
-- alert and set_session_note rewrites the session's existing ones.

create table public.session_notes (
  user_id     uuid not null references auth.users on delete cascade,
  machine_id  uuid not null references public.machines on delete cascade,
  tool        text not null,
  session_id  text not null,
  note        text not null check (char_length(note) between 1 and 200),
  updated_at  timestamptz not null default now(),
  primary key (machine_id, tool, session_id)
);
-- No client access: the app goes through set_session_note and reads the copy on events.
revoke all on public.session_notes from anon, authenticated;
alter table public.session_notes enable row level security;

alter table public.events add column session_note text check (char_length(session_note) <= 200);

-- Set (or, with an empty note, clear) the note on the session one of the user's alerts came from. Returns the note
-- as stored, or null once cleared.
create function public.set_session_note(p_event_id uuid, p_note text)
returns text
language plpgsql security definer set search_path = ''
as $$
declare
  v_event public.events;
  v_note  text := nullif(btrim(regexp_replace(coalesce(p_note, ''), '\s+', ' ', 'g')), '');
begin
  select * into v_event from public.events where id = p_event_id and user_id = (select auth.uid());
  if not found then
    raise exception 'alert not found' using errcode = 'P0002';
  end if;
  if v_event.session_id is null then
    raise exception 'this alert has no session' using errcode = '22023';
  end if;
  if char_length(v_note) > 200 then
    raise exception 'notes are at most 200 characters' using errcode = '22001';
  end if;

  if v_note is null then
    delete from public.session_notes
      where machine_id = v_event.machine_id and tool = v_event.tool and session_id = v_event.session_id;
  else
    insert into public.session_notes (user_id, machine_id, tool, session_id, note)
      values (v_event.user_id, v_event.machine_id, v_event.tool, v_event.session_id, v_note)
      on conflict (machine_id, tool, session_id) do update set note = excluded.note, updated_at = now();
  end if;
  update public.events set session_note = v_note
    where machine_id = v_event.machine_id and tool = v_event.tool and session_id = v_event.session_id;
  return v_note;
end
$$;

revoke execute on function public.set_session_note(uuid, text) from public, anon;
grant execute on function public.set_session_note(uuid, text) to authenticated;

-- ingest_event copies the session's note onto the new alert and returns it, so alerts lead with it.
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
                            'channels', v_channels, 'resolved_ids', to_jsonb(v_resolved), 'session_note', v_note);
end
$$;


-- Notes go once their session has no alerts left and hasn't been touched for 30 days.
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
  return v_deleted;
end
$$;
