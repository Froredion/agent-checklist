-- The person's own note on a checklist item (docs/PLAN.md §3b, user's ask 2026-11-24). The AI's description says what
-- the work is; the note is what the person wants to remember about it: "wait for Stripe's reply", "test on Windows
-- before checking off". Only the person writes it (set_checklist_item_note, from the app); the computer's AI reads it
-- when it sorts sessions and when it judges whether the item looks done, but never changes it.
--
-- - checklist_items.note: up to 1,000 characters, line breaks kept; null when there's none.
-- - Merging items keeps every note, oldest item's first.
-- - my_checklist, the sorting job's open items and the review job's item carry it.

alter table public.checklist_items add column note text check (char_length(note) between 1 and 1000);

-- Set the note, or clear it with an empty one. Returns the note as stored, or null once cleared.
create function public.set_checklist_item_note(p_item_id uuid, p_note text)
returns text
language plpgsql security definer set search_path = ''
as $$
declare
  -- Trailing spaces go from each line, and blank lines at the start and end.
  v_note text := nullif(btrim(regexp_replace(replace(coalesce(p_note, ''), E'\r', ''), '[ \t]+(\n|$)', '\1', 'g'),
                              E' \t\n'), '');
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  if char_length(v_note) > 1000 then
    raise exception 'notes are at most 1,000 characters' using errcode = '22001';
  end if;
  update public.checklist_items set note = v_note where id = p_item_id and user_id = auth.uid();
  if not found then
    raise exception 'item not found' using errcode = 'P0002';
  end if;
  return v_note;
end
$$;
revoke execute on function public.set_checklist_item_note(uuid, text) from public, anon;
grant execute on function public.set_checklist_item_note(uuid, text) to authenticated;

-- The open items a sorting job offers, as before, with the person's note.
create or replace function public.checklist_open_items(p_user uuid, p_project text)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_strip_nulls(jsonb_build_object('id', i.id, 'title', i.title,
           'description', i.description, 'note', i.note, 'sessions', (
           select coalesce(jsonb_agg(s.label), '[]') from (
             select s.label from public.checklist_sessions s
             where s.item_id = i.id and s.label is not null order by s.created_at desc limit 5) s)))
         order by i.created_at), '[]')
  from (select * from public.checklist_items i
        where i.user_id = p_user and i.project = p_project and i.checked_at is null
        order by i.active_at desc limit 40) i;
$$;

-- As in 20261124020000_checklist_done_suggestions.sql, with the note in a review job's item.
create or replace function public.checklist_claim(p_event_id uuid, p_review boolean default false)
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
      if coalesce(p_review, false) and v_event.type = 'finished' and v_item.checked_at is null
         and (v_session.reviewed_at is null or v_session.reviewed_at < now() - interval '3 minutes') then
        delete from public.checklist_reviews where user_id = v_event.user_id and at < now() - interval '24 hours';
        if (select count(*) from public.checklist_reviews where user_id = v_event.user_id)
           < public.checklist_reviews_per_day() then
          insert into public.checklist_reviews (user_id) values (v_event.user_id);
          update public.checklist_sessions set reviewed_at = now()
            where machine_id = v_session.machine_id and tool = v_session.tool and session_id = v_session.session_id;
          return jsonb_build_object('status', 'review', 'kind', 'review', 'machine_id', v_event.machine_id,
            'tool', v_event.tool, 'session_id', v_event.session_id, 'project', v_session.project,
            'label', coalesce(v_label, v_session.label, ''), 'summary', v_event.summary,
            'item', jsonb_strip_nulls(jsonb_build_object('id', v_item.id, 'title', v_item.title,
              'description', v_item.description, 'note', v_item.note, 'sessions', (
                select coalesce(jsonb_agg(s.label), '[]') from (
                  select s.label from public.checklist_sessions s
                  where s.item_id = v_item.id and s.label is not null order by s.created_at desc limit 5) s))));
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

-- As in 20261123020000_checklist_descriptions.sql, and the kept item gets every note in the group, oldest item's first.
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
          note = left((select string_agg(distinct_notes.note, E'\n\n' order by distinct_notes.created_at, distinct_notes.id)
                       from (select distinct on (i.note) i.note, i.created_at, i.id from public.checklist_items i
                             where (i.id = any (v_ids) or i.id = v_keep.id) and i.note is not null
                             order by i.note, i.created_at, i.id) distinct_notes), 1000),
          active_at = greatest(active_at, (select max(active_at) from public.checklist_items where id = any (v_ids)))
      where id = v_keep.id;
    delete from public.checklist_items where id = any (v_ids);
    v_merged := v_merged + cardinality(v_ids);
  end loop;
  return jsonb_build_object('status', 'ok', 'merged', v_merged);
end
$$;

-- The app's checklist, as in 20261124020000_checklist_done_suggestions.sql, with the note.
create or replace function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description,
           'created_at', i.created_at, 'active_at', i.active_at, 'checked_at', i.checked_at,
           'done_suggested_at', i.done_suggested_at, 'done_reason', i.done_reason, 'note', i.note,
           'summary', (
             select e.summary from public.checklist_sessions s
             join public.events e on e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
             where s.item_id = i.id and nullif(btrim(e.summary), '') is not null
             order by e.created_at desc limit 1),
           'sessions', (
             select coalesce(jsonb_agg(jsonb_build_object(
                      'tool', s.tool, 'session_id', s.session_id, 'label', s.label, 'machine', m.name,
                      'active_at', s.active_at, 'event_id', e.id, 'event_type', e.type, 'sorted_with', s.sorted_with,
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
