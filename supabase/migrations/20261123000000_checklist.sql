-- The checklist (docs/PLAN.md §3b): one list per project of what the user's sessions are working on, so they can run
-- many at once and see what's done. Each item gathers the sessions working on one thing. A new session is filed once:
-- the computer it runs on asks its own Claude Code (or Codex) whether it's the same or a closely related feature as an
-- open item of its project, or what to call a new item, and sends the answer (checklist_file_from_machine). A computer
-- whose CLI can't do that gets an item named after the session.
--
-- Only the person checks items off: set_checklist_item_checked needs a signed-in user, and nothing a computer's token
-- reaches (ingest_event, the RPCs below) can set checked_at. A checked item is deleted 4 days after it was checked
-- (purge_old_events); unchecked items stay until checked.
--
-- A session is a row in checklist_sessions once the Worker starts filing it, so it's filed once however many alerts
-- it sends. item_id is null while the AI is asked; a claim older than two minutes is taken as lost and filed again.

create table public.checklist_items (
  id          uuid primary key default gen_random_uuid(),
  user_id     uuid not null references auth.users on delete cascade,
  project     text not null default '' check (char_length(project) <= 200),   -- '' when the session had none
  title       text not null check (char_length(title) between 1 and 120),
  created_at  timestamptz not null default now(),
  active_at   timestamptz not null default now(),                              -- last alert from one of its sessions
  checked_at  timestamptz
);
create index checklist_items_user_idx on public.checklist_items (user_id, project, created_at);
create index checklist_items_checked_idx on public.checklist_items (checked_at) where checked_at is not null;

create table public.checklist_sessions (
  machine_id  uuid not null references public.machines on delete cascade,
  tool        text not null,
  session_id  text not null,
  user_id     uuid not null references auth.users on delete cascade,
  item_id     uuid references public.checklist_items on delete cascade,
  project     text not null default '',
  label       text,
  created_at  timestamptz not null default now(),
  claimed_at  timestamptz not null default now(),
  active_at   timestamptz not null default now(),
  primary key (machine_id, tool, session_id)
);
create index checklist_sessions_item_idx on public.checklist_sessions (item_id);
create index checklist_sessions_user_created_idx on public.checklist_sessions (user_id, created_at);

alter table public.checklist_items enable row level security;
alter table public.checklist_sessions enable row level security;
revoke all on public.checklist_items, public.checklist_sessions from anon, authenticated;

-- How many sessions a day an account's computers are asked to sort with their AI; past it, a session gets an item of
-- its own, named after its label. Keeps a runaway loop of sessions from using up the person's own AI allowance.
create function public.checklist_ai_per_day() returns int language sql immutable as $$ select 100 $$;

-- The Worker, after recording an event: whether the event's session still needs filing, and if so what the AI needs
-- to decide where (the session's label and summary, and the project's open items with a few of their sessions' labels).
create function public.checklist_claim(p_event_id uuid)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_event   public.events;
  v_label   text;
  v_session public.checklist_sessions;
  v_items   jsonb;
  v_ai      boolean;
begin
  select * into v_event from public.events where id = p_event_id;
  if not found or v_event.session_id is null or v_event.tool = 'cmd' then
    return jsonb_build_object('status', 'skip');
  end if;
  v_label := nullif(btrim(coalesce(v_event.session_label, '')), '');

  select * into v_session from public.checklist_sessions
    where machine_id = v_event.machine_id and tool = v_event.tool and session_id = v_event.session_id
    for update;
  if found then
    update public.checklist_sessions set active_at = now(), label = coalesce(v_label, label)
      where machine_id = v_session.machine_id and tool = v_session.tool and session_id = v_session.session_id;
    if v_session.item_id is not null then
      update public.checklist_items set active_at = now() where id = v_session.item_id;
      return jsonb_build_object('status', 'filed');
    end if;
    if v_session.claimed_at > now() - interval '2 minutes' then
      return jsonb_build_object('status', 'busy');
    end if;
  end if;
  -- Without a label there's nothing to tell what the session is about (the user may have turned labels off). A later
  -- alert from it may carry one.
  if v_label is null then
    return jsonb_build_object('status', 'skip');
  end if;

  v_ai := (select count(*) from public.checklist_sessions s
           where s.user_id = v_event.user_id and s.created_at > now() - interval '24 hours') < public.checklist_ai_per_day();
  insert into public.checklist_sessions (machine_id, tool, session_id, user_id, project, label)
    values (v_event.machine_id, v_event.tool, v_event.session_id, v_event.user_id, coalesce(v_event.project, ''), v_label)
    on conflict (machine_id, tool, session_id) do update
      set claimed_at = now(), label = excluded.label, project = excluded.project;

  select coalesce(jsonb_agg(jsonb_build_object('id', i.id, 'title', i.title, 'sessions', (
           select coalesce(jsonb_agg(s.label), '[]') from (
             select s.label from public.checklist_sessions s
             where s.item_id = i.id and s.label is not null order by s.created_at desc limit 5) s))
         order by i.created_at), '[]')
    into v_items
    from (select * from public.checklist_items i
          where i.user_id = v_event.user_id and i.project = coalesce(v_event.project, '') and i.checked_at is null
          order by i.active_at desc limit 40) i;

  return jsonb_build_object('status', 'classify', 'machine_id', v_event.machine_id, 'tool', v_event.tool,
                            'session_id', v_event.session_id, 'project', coalesce(v_event.project, ''),
                            'label', v_label, 'summary', v_event.summary, 'ai', v_ai, 'items', v_items);
end
$$;

-- Files a claimed session: under p_item_id when that is still one of the user's open items in the session's project,
-- else under an open item of that project with the same title, else under a new item p_title (the session's label
-- when that's empty). Returns the item's id; null when the session was never claimed.
create function public.checklist_file(p_machine_id uuid, p_tool text, p_session_id text, p_item_id uuid, p_title text)
returns uuid
language plpgsql security definer set search_path = ''
as $$
declare
  v_session public.checklist_sessions;
  v_item    uuid;
  v_title   text := left(btrim(regexp_replace(coalesce(p_title, ''), '\s+', ' ', 'g')), 120);
  v_project text;
begin
  select * into v_session from public.checklist_sessions
    where machine_id = p_machine_id and tool = p_tool and session_id = p_session_id
    for update;
  if not found then
    return null;
  end if;
  if v_session.item_id is not null then
    return v_session.item_id;
  end if;
  v_project := v_session.project;
  if v_title = '' then
    v_title := left(coalesce(v_session.label, 'Untitled session'), 120);
  end if;

  if p_item_id is not null then
    select id into v_item from public.checklist_items
      where id = p_item_id and user_id = v_session.user_id and project = v_project and checked_at is null;
  end if;
  if v_item is null then
    select id into v_item from public.checklist_items
      where user_id = v_session.user_id and project = v_project and checked_at is null
        and lower(title) = lower(v_title)
      order by created_at limit 1;
  end if;
  if v_item is null then
    insert into public.checklist_items (user_id, project, title)
      values (v_session.user_id, v_project, v_title) returning id into v_item;
  else
    update public.checklist_items set active_at = now() where id = v_item;
  end if;

  update public.checklist_sessions set item_id = v_item
    where machine_id = p_machine_id and tool = p_tool and session_id = p_session_id;
  return v_item;
end
$$;

-- The computer's answer, sent with its token: only a session of that computer can be filed this way.
create function public.checklist_file_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_item_id uuid,
                                                   p_title text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_item    uuid;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  v_item := public.checklist_file(v_machine, p_tool, p_session_id, p_item_id, p_title);
  return jsonb_build_object('status', case when v_item is null then 'unknown_session' else 'ok' end, 'item_id', v_item);
end
$$;

revoke execute on function public.checklist_claim(uuid) from public, anon, authenticated;
revoke execute on function public.checklist_file(uuid, text, text, uuid, text) from public, anon, authenticated;
revoke execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text) from public, anon, authenticated;
grant execute on function public.checklist_claim(uuid) to service_role;
grant execute on function public.checklist_file(uuid, text, text, uuid, text) to service_role;
grant execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text) to service_role;

-- The app's checklist: every item, grouped by the app; open ones oldest first, then checked ones oldest first. Each
-- item lists its sessions with their computer and, while it's still in the list, the session's newest alert.
create function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'created_at', i.created_at,
           'active_at', i.active_at, 'checked_at', i.checked_at,
           'sessions', (
             select coalesce(jsonb_agg(jsonb_build_object(
                      'tool', s.tool, 'session_id', s.session_id, 'label', s.label, 'machine', m.name,
                      'active_at', s.active_at, 'event_id', e.id, 'event_type', e.type,
                      'open', e.id is not null and e.resolved_at is null and e.archived_at is null)
                    order by s.created_at), '[]')
             from public.checklist_sessions s
             join public.machines m on m.id = s.machine_id
             left join lateral (
               select e.id, e.type, e.resolved_at, e.archived_at from public.events e
               where e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
               order by e.created_at desc, e.resolved_at desc nulls first limit 1) e on true
             where s.item_id = i.id),
           'alerts', (
             select count(*) from public.checklist_sessions s
             join public.events e on e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
             where s.item_id = i.id))
         order by i.checked_at is not null, i.created_at), '[]')
  from public.checklist_items i
  where i.user_id = auth.uid();
$$;

-- One item's alerts: every alert still kept from its sessions, newest first, with the columns the app's alert rows
-- show. Handled and archived ones are included; the app shows which.
create function public.checklist_item_alerts(p_item_id uuid)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(to_jsonb(a) order by a.created_at desc), '[]')
  from (
    select e.id, e.tool, e.type, e.project, e.session_id, e.session_label, e.duration_s, e.summary, e.created_at,
           e.archived_at, e.resolved_at, e.resolved_by, e.app, e.tab, e.link, e.session_note, e.machine_id
    from public.checklist_items i
    join public.checklist_sessions s on s.item_id = i.id
    join public.events e on e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
    where i.id = p_item_id and i.user_id = auth.uid()
    order by e.created_at desc
    limit 200
  ) a;
$$;

-- Only a signed-in person checks an item off, or back on.
create function public.set_checklist_item_checked(p_item_id uuid, p_checked boolean)
returns boolean
language plpgsql security definer set search_path = ''
as $$
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  update public.checklist_items
    set checked_at = case when p_checked then coalesce(checked_at, now()) end
    where id = p_item_id and user_id = auth.uid();
  return found;
end
$$;

revoke execute on function public.my_checklist() from public, anon;
revoke execute on function public.checklist_item_alerts(uuid) from public, anon;
grant execute on function public.checklist_item_alerts(uuid) to authenticated;
revoke execute on function public.set_checklist_item_checked(uuid, boolean) from public, anon;
grant execute on function public.my_checklist() to authenticated;
grant execute on function public.set_checklist_item_checked(uuid, boolean) to authenticated;

-- The hourly purge also drops items checked over 4 days ago (their sessions go with them), and sessions whose filing
-- was lost and never retried.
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
  delete from public.checklist_items where checked_at < now() - interval '4 days';
  delete from public.checklist_sessions where item_id is null and claimed_at < now() - interval '1 day';
  return v_deleted;
end
$$;
