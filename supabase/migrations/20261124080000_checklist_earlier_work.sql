-- A long session's earlier work gets its own items (docs/PLAN.md §3b, user's ask 2026-11-24).
--
-- A session is sorted once, when it first alerts (or after Clear checklist). A big session that had already done
-- several separate things by then was given one item, widened to cover all of it. Now the computer's AI, reading every
-- prompt the person typed, may also name the earlier pieces of work: things the person asked for in their own prompt and
-- would check off on their own. Each becomes an item (or joins an open one) that keeps the session's alerts from its
-- stretch (checklist_session_history, as when a session moves on), and the session's own item counts from where its
-- current work began (checklist_sessions.item_since).
--
-- Only on a session's first filing: one with history already has its stretches. At most 3 pieces.

create function public.checklist_file_earlier_from_machine(p_token_hash bytea, p_tool text, p_session_id text,
                                                           p_since timestamptz, p_pieces jsonb)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_session public.checklist_sessions;
  v_since   timestamptz := least(p_since, now());
  v_piece   jsonb;
  v_pieces  jsonb[] := '{}';
  v_froms   timestamptz[] := '{}';
  v_from    timestamptz;
  v_until   timestamptz;
  v_item    uuid;
  v_title   text;
  v_desc    text;
  v_reason  text;
  v_ids     uuid[] := '{}';
  v_i       int;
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
  if v_since is null or jsonb_typeof(p_pieces) <> 'array'
     or exists (select 1 from public.checklist_session_history h
                where h.machine_id = v_machine and h.tool = p_tool and h.session_id = p_session_id) then
    return jsonb_build_object('status', 'ok', 'filed', 0);
  end if;

  -- The pieces in order of when they began; each must begin before the next and before the current work.
  for v_piece in select x from jsonb_array_elements(p_pieces) x limit 3 loop
    if jsonb_typeof(v_piece) <> 'object' then
      continue;
    end if;
    begin
      v_from := (v_piece ->> 'from')::timestamptz;
    exception when others then
      continue;
    end;
    if v_from is null or v_from >= v_since
       or (cardinality(v_froms) > 0 and v_from <= v_froms[cardinality(v_froms)]) then
      continue;
    end if;
    v_pieces := v_pieces || v_piece;
    v_froms := v_froms || v_from;
  end loop;
  if cardinality(v_pieces) = 0 then
    return jsonb_build_object('status', 'ok', 'filed', 0);
  end if;

  for v_i in 1 .. cardinality(v_pieces) loop
    v_piece := v_pieces[v_i];
    v_item := null;
    v_title := left(btrim(regexp_replace(coalesce(v_piece ->> 'title', ''), '\s+', ' ', 'g')), 120);
    v_desc := public.checklist_clean_description(case when jsonb_typeof(v_piece -> 'description') = 'string'
                                                      then v_piece ->> 'description' end);
    begin
      v_item := nullif(v_piece ->> 'item_id', '')::uuid;
    exception when invalid_text_representation then
      v_item := null;
    end;
    if v_item is not null then
      select id into v_item from public.checklist_items
        where id = v_item and user_id = v_session.user_id and project = v_session.project and checked_at is null;
    end if;
    if v_item is null and v_title <> '' then
      select id into v_item from public.checklist_items
        where user_id = v_session.user_id and project = v_session.project and checked_at is null
          and lower(title) = lower(v_title)
        order by created_at limit 1;
    end if;
    if v_item = v_session.item_id then
      continue;  -- the same work as the current item: it keeps the stretch
    end if;
    if v_item is null then
      if v_title = '' then
        continue;
      end if;
      insert into public.checklist_items (user_id, project, title, description)
        values (v_session.user_id, v_session.project, v_title, v_desc) returning id into v_item;
    end if;
    if (v_piece ->> 'done') = 'true' then
      v_reason := left(btrim(regexp_replace(coalesce(v_piece ->> 'done_reason', ''), '\s+', ' ', 'g')), 200);
      update public.checklist_items set done_suggested_at = now(), done_reason = nullif(v_reason, '')
        where id = v_item and checked_at is null;
    end if;
    -- The first piece reaches back to the session's start; the last one runs up to the current work.
    v_until := case when v_i < cardinality(v_pieces) then v_froms[v_i + 1] else v_since end;
    insert into public.checklist_session_history (item_id, machine_id, tool, session_id, label, from_at, until_at)
      values (v_item, v_machine, p_tool, p_session_id, v_session.label,
              case when v_i = 1 then null else v_froms[v_i] end, v_until);
    v_ids := v_ids || v_item;
  end loop;

  if cardinality(v_ids) > 0 then
    update public.checklist_sessions set item_since = v_since
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  end if;
  return jsonb_build_object('status', 'ok', 'filed', cardinality(v_ids), 'item_ids', to_jsonb(v_ids));
end
$$;
revoke execute on function public.checklist_file_earlier_from_machine(bytea, text, text, timestamptz, jsonb)
  from public, anon, authenticated;
grant execute on function public.checklist_file_earlier_from_machine(bytea, text, text, timestamptz, jsonb)
  to service_role;

-- As in 20261124000000_checklist_resort.sql, plus: a session waiting to be sorted again forgets where its last item's
-- stretch began (20261124050000), so its new item gets all its alerts, or the stretches its earlier work is given.
create or replace function public.clear_my_checklist()
returns int
language plpgsql security definer set search_path = ''
as $$
declare
  v_items int;
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  delete from public.checklist_sessions where user_id = auth.uid() and active_at < now() - interval '7 days';
  -- Claimed an hour ago: free to be picked up now, and deleted by the purge a day later if no computer sorts it.
  update public.checklist_sessions
    set item_id = null, item_since = null, skipped_at = null, sorted_with = null, claimed_at = now() - interval '1 hour'
    where user_id = auth.uid();
  delete from public.checklist_items where user_id = auth.uid();
  get diagnostics v_items = row_count;
  return v_items;
end
$$;
