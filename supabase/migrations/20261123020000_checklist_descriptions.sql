-- Checklist descriptions and starting over (docs/PLAN.md §3b).
--
-- A title of 2 to 8 words often isn't enough to remember what an item was. The computer's AI, which already reads the
-- session's name and summary to file it, now also writes one or two sentences saying what the item is, and rewrites
-- them when a later session on the item moves the work on. The open items it's offered carry their descriptions, so it
-- can tell items apart better too. An item without one (made by an older CLI, or with no AI answer) shows the newest
-- summary of its sessions' alerts instead, which my_checklist returns as `summary`.
--
-- clear_my_checklist lets the person start over: it deletes every item of theirs, checked or not, with its sessions.
-- A session that alerts again is filed afresh, by the computer's AI where its CLI sorts.

alter table public.checklist_items
  add column description text check (char_length(description) <= 300);

-- One to two sentences, single-spaced, at most 300 characters; null when there's nothing.
create function public.checklist_clean_description(p text)
returns text
language sql immutable set search_path = ''
as $$
  select nullif(left(btrim(regexp_replace(coalesce(p, ''), '\s+', ' ', 'g')), 300), '')
$$;
revoke execute on function public.checklist_clean_description(text) from public, anon, authenticated;

-- checklist_file and checklist_file_from_machine take a description now. The old signatures go, so a call naming
-- p_description can't land on them; one that doesn't still works (it defaults to null).
drop function public.checklist_file_from_machine(bytea, text, text, uuid, text);
drop function public.checklist_file(uuid, text, text, uuid, text);

-- Files a claimed session: under p_item_id when that is still one of the user's open items in the session's project,
-- else under an open item of that project with the same title, else under a new item p_title (the session's label
-- when that's empty). A description given becomes the item's (new or existing: the AI rewrites it as the work moves
-- on); none leaves an existing one alone. Returns the item's id; null when the session was never claimed.
create function public.checklist_file(p_machine_id uuid, p_tool text, p_session_id text, p_item_id uuid, p_title text,
                                      p_description text default null)
returns uuid
language plpgsql security definer set search_path = ''
as $$
declare
  v_session public.checklist_sessions;
  v_item    uuid;
  v_title   text := left(btrim(regexp_replace(coalesce(p_title, ''), '\s+', ' ', 'g')), 120);
  v_desc    text := public.checklist_clean_description(p_description);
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
    insert into public.checklist_items (user_id, project, title, description)
      values (v_session.user_id, v_project, v_title, v_desc) returning id into v_item;
  else
    update public.checklist_items set active_at = now(), description = coalesce(v_desc, description) where id = v_item;
  end if;

  update public.checklist_sessions set item_id = v_item
    where machine_id = p_machine_id and tool = p_tool and session_id = p_session_id;
  return v_item;
end
$$;

-- The computer's answer, sent with its token: only a session of that computer can be filed this way.
create function public.checklist_file_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_item_id uuid,
                                                   p_title text, p_description text default null)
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
  v_item := public.checklist_file(v_machine, p_tool, p_session_id, p_item_id, p_title, p_description);
  return jsonb_build_object('status', case when v_item is null then 'unknown_session' else 'ok' end, 'item_id', v_item);
end
$$;

revoke execute on function public.checklist_file(uuid, text, text, uuid, text, text) from public, anon, authenticated;
revoke execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text, text)
  from public, anon, authenticated;
grant execute on function public.checklist_file(uuid, text, text, uuid, text, text) to service_role;
grant execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text, text) to service_role;

-- The job for the computer's AI: as before, with each open item's description.
create or replace function public.checklist_claim(p_event_id uuid)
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

  select coalesce(jsonb_agg(jsonb_strip_nulls(jsonb_build_object('id', i.id, 'title', i.title,
           'description', i.description, 'sessions', (
           select coalesce(jsonb_agg(s.label), '[]') from (
             select s.label from public.checklist_sessions s
             where s.item_id = i.id and s.label is not null order by s.created_at desc limit 5) s)))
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

-- Merging: as before, and a group's description (when the AI gives one) becomes the kept item's.
create or replace function public.checklist_merge_from_machine(p_token_hash bytea, p_tool text, p_session_id text,
                                                               p_groups jsonb)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_user    uuid;
  v_project text;
  v_group   jsonb;
  v_ids     uuid[];
  v_keep    public.checklist_items;
  v_title   text;
  v_desc    text;
  v_merged  int := 0;
begin
  select s.user_id, s.project into v_user, v_project
    from public.machines m
    join public.checklist_sessions s on s.machine_id = m.id and s.tool = p_tool and s.session_id = p_session_id
    where m.token_hash = p_token_hash and m.revoked_at is null;
  if not found then
    if exists (select 1 from public.machines where token_hash = p_token_hash and revoked_at is null) then
      return jsonb_build_object('status', 'unknown_session');
    end if;
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if jsonb_typeof(p_groups) <> 'array' then
    return jsonb_build_object('status', 'ok', 'merged', 0);
  end if;

  for v_group in select * from jsonb_array_elements(p_groups) limit 10 loop
    if jsonb_typeof(v_group) <> 'object' or jsonb_typeof(v_group -> 'ids') <> 'array' then
      continue;
    end if;
    begin
      select array_agg(distinct x::uuid) into v_ids
        from (select jsonb_array_elements_text(v_group -> 'ids') x limit 20) ids;
    exception when invalid_text_representation then
      continue;
    end;
    -- Only the account's own open items count; the oldest is kept.
    select * into v_keep from public.checklist_items
      where id = any (v_ids) and user_id = v_user and checked_at is null and project = v_project
      order by created_at, id limit 1;
    if not found then
      continue;
    end if;
    select array_agg(id) into v_ids from public.checklist_items
      where id = any (v_ids) and id <> v_keep.id and user_id = v_user and checked_at is null and project = v_keep.project;
    if v_ids is null then
      continue;
    end if;

    update public.checklist_sessions set item_id = v_keep.id where item_id = any (v_ids);
    v_title := left(btrim(regexp_replace(coalesce(v_group ->> 'title', ''), '\s+', ' ', 'g')), 120);
    v_desc := public.checklist_clean_description(case when jsonb_typeof(v_group -> 'description') = 'string'
                                                      then v_group ->> 'description' end);
    update public.checklist_items
      set title = case when v_title <> '' then v_title else title end,
          description = coalesce(v_desc, description,
                                 (select i.description from public.checklist_items i
                                  where i.id = any (v_ids) and i.description is not null
                                  order by i.active_at desc limit 1)),
          active_at = greatest(active_at, (select max(active_at) from public.checklist_items where id = any (v_ids)))
      where id = v_keep.id;
    delete from public.checklist_items where id = any (v_ids);
    v_merged := v_merged + cardinality(v_ids);
  end loop;
  return jsonb_build_object('status', 'ok', 'merged', v_merged);
end
$$;

-- The app's checklist, as before, with each item's description and the newest summary among its sessions' alerts
-- (what the app shows when there's no description).
create or replace function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description,
           'created_at', i.created_at, 'active_at', i.active_at, 'checked_at', i.checked_at,
           'summary', (
             select e.summary from public.checklist_sessions s
             join public.events e on e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
             where s.item_id = i.id and nullif(btrim(e.summary), '') is not null
             order by e.created_at desc limit 1),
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

-- Start over: deletes every item of the signed-in person's, checked or not, and every session filed or being filed.
-- Alerts are untouched. Returns how many items went.
create function public.clear_my_checklist()
returns int
language plpgsql security definer set search_path = ''
as $$
declare
  v_items int;
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  delete from public.checklist_sessions where user_id = auth.uid();
  delete from public.checklist_items where user_id = auth.uid();
  get diagnostics v_items = row_count;
  return v_items;
end
$$;

revoke execute on function public.clear_my_checklist() from public, anon;
grant execute on function public.clear_my_checklist() to authenticated;
