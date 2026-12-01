-- Renaming checklist items, and a session that moves on to other work (docs/PLAN.md §3b, user's ask 2026-11-24).
--
-- Renaming: the person can rename an item (rename_checklist_item). A title the person set is theirs: the AI never
-- changes it, and a merge keeps it (checklist_items.renamed_at).
--
-- Moving on: a session used to be filed once and stay on its item for good, so one that finished item A and then went
-- on to B in the same conversation kept B's work and alerts under A, and B never got an item. Now a session can change
-- items over time. The review after a finished turn (20261124020000) also asks the computer's AI whether the session is
-- still on its item's work; when it has moved on, the session moves to an open item of the project or a new one, from
-- the turn that was reviewed. The item it left keeps the session's earlier alerts (checklist_session_history), and the
-- new one gets the alerts from that turn on (checklist_sessions.item_since).
--
-- A CLI that can answer this says so (X-Agentping-Checklist-Review: done,move → p_move). For it, a session whose item
-- the person already checked off is reviewed too (only whether it moved on), since checking A off and carrying on with
-- B in the same session is the usual way it happens.

alter table public.checklist_items add column renamed_at timestamptz;
-- From when the session's alerts belong to its item; null: all of them.
alter table public.checklist_sessions add column item_since timestamptz;

-- The items a session was on before it moved on, with the stretch of its alerts each keeps.
create table public.checklist_session_history (
  item_id     uuid not null references public.checklist_items on delete cascade,
  machine_id  uuid not null references public.machines on delete cascade,
  tool        text not null,
  session_id  text not null,
  label       text,
  from_at     timestamptz,             -- null: from the session's start
  until_at    timestamptz not null,
  created_at  timestamptz not null default now()
);
create index checklist_session_history_item_idx on public.checklist_session_history (item_id);
create index checklist_session_history_session_idx on public.checklist_session_history (machine_id, tool, session_id);
alter table public.checklist_session_history enable row level security;
revoke all on public.checklist_session_history from anon, authenticated;

-- Every alert that belongs to an item: its sessions' alerts since they joined it, and the alerts of sessions that
-- moved on from it, up to when they did.
create function public.checklist_item_events(p_item_id uuid)
returns setof public.events
language sql stable security definer set search_path = ''
as $$
  select e.* from public.checklist_sessions s
  join public.events e on e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
  where s.item_id = p_item_id and (s.item_since is null or e.created_at >= s.item_since)
  union all
  select e.* from public.checklist_session_history h
  join public.events e on e.machine_id = h.machine_id and e.tool = h.tool and e.session_id = h.session_id
  where h.item_id = p_item_id and (h.from_at is null or e.created_at >= h.from_at) and e.created_at < h.until_at;
$$;
revoke execute on function public.checklist_item_events(uuid) from public, anon, authenticated;

-- The person renames an item. The AI won't change the title after this.
create function public.rename_checklist_item(p_item_id uuid, p_title text)
returns text
language plpgsql security definer set search_path = ''
as $$
declare
  v_title text := left(btrim(regexp_replace(coalesce(p_title, ''), '\s+', ' ', 'g')), 120);
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  if v_title = '' then
    raise exception 'a title is needed' using errcode = '22023';
  end if;
  update public.checklist_items set title = v_title, renamed_at = now()
    where id = p_item_id and user_id = auth.uid();
  if not found then
    raise exception 'item not found' using errcode = 'P0002';
  end if;
  return v_title;
end
$$;
revoke execute on function public.rename_checklist_item(uuid, text) from public, anon;
grant execute on function public.rename_checklist_item(uuid, text) to authenticated;

-- As in 20261124030000_checklist_item_notes.sql, plus: with p_move, the review job also carries the project's other
-- open items (the AI may move the session to one), and a session on a checked item is reviewed too, once a finished
-- turn comes after the check.
drop function public.checklist_claim(uuid, boolean);
create function public.checklist_claim(p_event_id uuid, p_review boolean default false, p_move boolean default false)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_event   public.events;
  v_label   text;
  v_session public.checklist_sessions;
  v_item    public.checklist_items;
  v_items   jsonb;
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
      -- A session that needs the person or failed means the work isn't done, whatever the AI said before.
      update public.checklist_items set active_at = now(),
          done_suggested_at = case when v_event.type = 'finished' then done_suggested_at end,
          done_reason = case when v_event.type = 'finished' then done_reason end
        where id = v_session.item_id
        returning * into v_item;
      if coalesce(p_review, false) and v_event.type = 'finished'
         and (v_item.checked_at is null or (coalesce(p_move, false) and v_event.created_at > v_item.checked_at))
         and (v_session.reviewed_at is null or v_session.reviewed_at < now() - interval '3 minutes') then
        delete from public.checklist_reviews where user_id = v_event.user_id and at < now() - interval '24 hours';
        if (select count(*) from public.checklist_reviews where user_id = v_event.user_id)
           < public.checklist_reviews_per_day() then
          insert into public.checklist_reviews (user_id) values (v_event.user_id);
          update public.checklist_sessions set reviewed_at = now()
            where machine_id = v_session.machine_id and tool = v_session.tool and session_id = v_session.session_id;
          if coalesce(p_move, false) then
            select coalesce(jsonb_agg(x), '[]') into v_items
              from jsonb_array_elements(public.checklist_open_items(v_event.user_id, v_session.project)) x
              where x ->> 'id' <> v_item.id::text;
          end if;
          return jsonb_strip_nulls(jsonb_build_object('status', 'review', 'kind', 'review',
            'machine_id', v_event.machine_id, 'tool', v_event.tool, 'session_id', v_event.session_id,
            'project', v_session.project, 'label', coalesce(v_label, v_session.label, ''), 'summary', v_event.summary,
            'item', jsonb_strip_nulls(jsonb_build_object('id', v_item.id, 'title', v_item.title,
              'description', v_item.description, 'note', v_item.note, 'checked', v_item.checked_at is not null,
              'sessions', (
                select coalesce(jsonb_agg(s.label), '[]') from (
                  select s.label from public.checklist_sessions s
                  where s.item_id = v_item.id and s.label is not null order by s.created_at desc limit 5) s))),
            'items', v_items));
        end if;
      end if;
      return jsonb_build_object('status', 'filed');
    end if;
    if v_session.skipped_at is not null and v_session.claimed_at > now() - interval '30 minutes' then
      return jsonb_build_object('status', 'skipped');
    end if;
    if v_session.skipped_at is null and v_session.claimed_at > now() - interval '2 minutes' then
      return jsonb_build_object('status', 'busy');
    end if;
  end if;
  if v_label is null then
    return jsonb_build_object('status', 'skip');
  end if;
  if (select count(*) from public.checklist_sessions s
      where s.user_id = v_event.user_id and s.claimed_at > now() - interval '24 hours') >= public.checklist_ai_per_day() then
    return jsonb_build_object('status', 'skip');
  end if;

  insert into public.checklist_sessions (machine_id, tool, session_id, user_id, project, label)
    values (v_event.machine_id, v_event.tool, v_event.session_id, v_event.user_id, coalesce(v_event.project, ''), v_label)
    on conflict (machine_id, tool, session_id) do update
      set claimed_at = now(), label = excluded.label, project = excluded.project;

  v_items := public.checklist_open_items(v_event.user_id, coalesce(v_event.project, ''));
  return jsonb_build_object('status', 'classify', 'machine_id', v_event.machine_id, 'tool', v_event.tool,
                            'session_id', v_event.session_id, 'project', coalesce(v_event.project, ''),
                            'label', v_label, 'summary', v_event.summary, 'ai', true, 'items', v_items);
end
$$;
revoke execute on function public.checklist_claim(uuid, boolean, boolean) from public, anon, authenticated;
grant execute on function public.checklist_claim(uuid, boolean, boolean) to service_role;

-- The computer's AI says one of its sessions has moved on from its item to other work: to an open item of the same
-- project (p_item_id), else to the open item with that title, else to a new one. The move counts from the turn that
-- was reviewed (the session's latest alert up to its last review), so that turn's alert goes with the new work; the
-- item left keeps the alerts before it.
create function public.checklist_move_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_item_id uuid,
                                                   p_title text, p_description text default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_session public.checklist_sessions;
  v_item    uuid;
  v_title   text := left(btrim(regexp_replace(coalesce(p_title, ''), '\s+', ' ', 'g')), 120);
  v_desc    text := public.checklist_clean_description(p_description);
  v_at      timestamptz;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  select * into v_session from public.checklist_sessions
    where machine_id = v_machine and tool = p_tool and session_id = p_session_id
    for update;
  if not found or v_session.item_id is null then
    return jsonb_build_object('status', 'unknown_session');
  end if;

  if p_item_id is not null then
    select id into v_item from public.checklist_items
      where id = p_item_id and user_id = v_session.user_id and project = v_session.project and checked_at is null;
  end if;
  if v_item is null and v_title <> '' then
    select id into v_item from public.checklist_items
      where user_id = v_session.user_id and project = v_session.project and checked_at is null
        and lower(title) = lower(v_title)
      order by created_at limit 1;
  end if;
  if v_item = v_session.item_id then
    return jsonb_build_object('status', 'ok', 'item_id', v_item, 'moved', false);
  end if;
  if v_item is null then
    if v_title = '' then
      return jsonb_build_object('status', 'ok', 'item_id', v_session.item_id, 'moved', false);
    end if;
    insert into public.checklist_items (user_id, project, title, description)
      values (v_session.user_id, v_session.project, v_title, v_desc) returning id into v_item;
  else
    update public.checklist_items
      set active_at = now(), description = coalesce(v_desc, description)
      where id = v_item;
  end if;

  select max(e.created_at) into v_at from public.events e
    where e.machine_id = v_machine and e.tool = p_tool and e.session_id = p_session_id
      and e.created_at <= coalesce(v_session.reviewed_at, now());
  v_at := coalesce(v_at, now());
  if v_session.item_since is not null and v_at < v_session.item_since then
    v_at := v_session.item_since;
  end if;

  insert into public.checklist_session_history (item_id, machine_id, tool, session_id, label, from_at, until_at)
    values (v_session.item_id, v_machine, p_tool, p_session_id, v_session.label, v_session.item_since, v_at);
  update public.checklist_sessions set item_id = v_item, item_since = v_at
    where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  return jsonb_build_object('status', 'ok', 'item_id', v_item, 'moved', true, 'from_item_id', v_session.item_id);
end
$$;
revoke execute on function public.checklist_move_from_machine(bytea, text, text, uuid, text, text)
  from public, anon, authenticated;
grant execute on function public.checklist_move_from_machine(bytea, text, text, uuid, text, text) to service_role;

-- As in 20261124030000_checklist_item_notes.sql, plus: the kept item keeps a title the person gave (its own first,
-- else the newest renamed one in the group) over the AI's, and the sessions that moved on from the merged items stay
-- with the kept one.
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
  v_mine    public.checklist_items;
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
    update public.checklist_session_history set item_id = v_keep.id where item_id = any (v_ids);
    v_title := left(btrim(regexp_replace(coalesce(v_group ->> 'title', ''), '\s+', ' ', 'g')), 120);
    select * into v_mine from public.checklist_items
      where (id = any (v_ids) or id = v_keep.id) and renamed_at is not null
      order by id = v_keep.id desc, renamed_at desc limit 1;
    if found then
      v_title := v_mine.title;
    end if;
    v_desc := public.checklist_clean_description(case when jsonb_typeof(v_group -> 'description') = 'string'
                                                      then v_group ->> 'description' end);
    update public.checklist_items
      set title = case when v_title <> '' then v_title else title end,
          renamed_at = coalesce(v_mine.renamed_at, renamed_at),
          description = coalesce(v_desc, description,
                                 (select i.description from public.checklist_items i
                                  where i.id = any (v_ids) and i.description is not null
                                  order by i.active_at desc limit 1)),
          note = left((select string_agg(distinct_notes.note, E'\n\n' order by distinct_notes.created_at, distinct_notes.id)
                       from (select distinct on (i.note) i.note, i.created_at, i.id from public.checklist_items i
                             where (i.id = any (v_ids) or i.id = v_keep.id) and i.note is not null
                             order by i.note, i.created_at, i.id) distinct_notes), 1000),
          active_at = greatest(active_at, (select max(active_at) from public.checklist_items where id = any (v_ids)))
      where id = v_keep.id;
    delete from public.checklist_items where id = any (v_ids);
    v_merged := v_merged + cardinality(v_ids);
    v_mine := null;
  end loop;
  return jsonb_build_object('status', 'ok', 'merged', v_merged);
end
$$;

-- The app's checklist, as in 20261124030000_checklist_item_notes.sql, with whether the person renamed the item, and
-- each item's alerts counted from checklist_item_events. Sessions that moved on from an item are listed under it too,
-- with moved_at, and only the alerts they left there count for it.
create or replace function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description,
           'created_at', i.created_at, 'active_at', i.active_at, 'checked_at', i.checked_at,
           'done_suggested_at', i.done_suggested_at, 'done_reason', i.done_reason, 'note', i.note,
           'renamed', i.renamed_at is not null,
           'summary', (
             select e.summary from public.checklist_item_events(i.id) e
             where nullif(btrim(e.summary), '') is not null
             order by e.created_at desc limit 1),
           'sessions', (
             select coalesce(jsonb_agg(jsonb_build_object(
                      'tool', s.tool, 'session_id', s.session_id, 'label', s.label, 'machine', m.name,
                      'active_at', s.active_at, 'event_id', e.id, 'event_type', e.type, 'sorted_with', s.sorted_with,
                      'moved_at', s.moved_at,
                      'open', e.id is not null and e.resolved_at is null and e.archived_at is null)
                    order by s.created_at), '[]')
             from (
               select s.machine_id, s.tool, s.session_id, s.label, s.active_at, s.sorted_with, s.created_at,
                      s.item_since as from_at, null::timestamptz as until_at, null::timestamptz as moved_at
               from public.checklist_sessions s where s.item_id = i.id
               union all
               select h.machine_id, h.tool, h.session_id, h.label, h.until_at, null, h.created_at,
                      h.from_at, h.until_at, h.until_at
               from public.checklist_session_history h where h.item_id = i.id
             ) s
             join public.machines m on m.id = s.machine_id
             left join lateral (
               select e.id, e.type, e.resolved_at, e.archived_at from public.events e
               where e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
                 and (s.from_at is null or e.created_at >= s.from_at)
                 and (s.until_at is null or e.created_at < s.until_at)
               order by e.created_at desc, e.resolved_at desc nulls first limit 1) e on true),
           'alerts', (select count(*) from public.checklist_item_events(i.id)))
         order by i.checked_at is not null, i.created_at), '[]')
  from public.checklist_items i
  where i.user_id = auth.uid();
$$;

-- One item's alerts, as in 20261123000000_checklist.sql, from checklist_item_events.
create or replace function public.checklist_item_alerts(p_item_id uuid)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(to_jsonb(a) order by a.created_at desc), '[]')
  from (
    select e.id, e.tool, e.type, e.project, e.session_id, e.session_label, e.duration_s, e.summary, e.created_at,
           e.archived_at, e.resolved_at, e.resolved_by, e.app, e.tab, e.link, e.session_note, e.machine_id
    from public.checklist_items i
    cross join lateral public.checklist_item_events(i.id) e
    where i.id = p_item_id and i.user_id = auth.uid()
    order by e.created_at desc
    limit 200
  ) a;
$$;
