-- A long session's earlier work, cut by turn instead of by time (docs/PLAN.md §3b).
--
-- 20261124080000 cut the session's alerts into stretches at the times the pieces' first prompts were typed, compared
-- with when the alerts reached the server. That holds while alerts arrive as turns end, but not for a computer that
-- was offline: its alerts all arrive at once, after every prompt, and every one landed on the current item (seen in
-- a real test on 2026-11-24). The CLI now also sends each piece's turns (`turns`, and `p_current_turns` for the
-- current work): the ids its alerts carry (a Claude Code turn is named by its prompt's time, a Codex turn by its id).
-- Each stretch then starts at the first alert the server got from that piece's turns or any later piece's, whenever it
-- arrived; a piece whose turns sent nothing yet starts after the session's last alert. Without turns (or with none
-- matching) it cuts by time, as before.
--
-- A "needs you" alert carries its turn inside its id (needs:<turn>:<hash>), so it counts for that turn.

drop function public.checklist_file_earlier_from_machine(bytea, text, text, timestamptz, jsonb);

-- The turn an alert's turn id belongs to.
create function public.checklist_turn_of(p_turn_id text)
returns text
language sql immutable set search_path = ''
as $$
  select case when p_turn_id like 'needs:%:%' then regexp_replace(p_turn_id, '^needs:(.*):[^:]*$', '\1') else p_turn_id end
$$;

create function public.checklist_file_earlier_from_machine(p_token_hash bytea, p_tool text, p_session_id text,
                                                           p_since timestamptz, p_pieces jsonb,
                                                           p_current_turns jsonb default null)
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
  v_by_turn boolean;
  v_starts  timestamptz[];
  v_after   timestamptz;
  v_from    timestamptz;
  v_until   timestamptz;
  v_item    uuid;
  v_title   text;
  v_desc    text;
  v_reason  text;
  v_ids     uuid[] := '{}';
  v_i       int;
  v_n       int;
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
  v_n := cardinality(v_pieces);
  if v_n = 0 then
    return jsonb_build_object('status', 'ok', 'filed', 0);
  end if;

  -- Where each stretch starts: v_starts[1..n] for the pieces, v_starts[n+1] for the current work.
  v_by_turn := jsonb_typeof(p_current_turns) = 'array'
    and (select bool_and(jsonb_typeof(p -> 'turns') = 'array') from unnest(v_pieces) p)
    and exists (
      select 1 from public.events e
      where e.machine_id = v_machine and e.tool = p_tool and e.session_id = p_session_id
        and public.checklist_turn_of(e.turn_id) in (
          select jsonb_array_elements_text(p_current_turns)
          union all select jsonb_array_elements_text(p -> 'turns') from unnest(v_pieces) p));
  if v_by_turn then
    -- Just after the session's last alert: where a stretch whose turns sent nothing yet begins.
    select max(e.created_at) + interval '1 microsecond' into v_after from public.events e
      where e.machine_id = v_machine and e.tool = p_tool and e.session_id = p_session_id;
    v_starts := array_fill(null::timestamptz, array[v_n + 1]);
    for v_i in 1 .. v_n + 1 loop
      -- The first alert from this piece's turns or any later piece's, so the stretches never overlap.
      select min(e.created_at) into v_from from public.events e
        where e.machine_id = v_machine and e.tool = p_tool and e.session_id = p_session_id
          and public.checklist_turn_of(e.turn_id) in (
            select jsonb_array_elements_text(p_current_turns)
            union all
            select jsonb_array_elements_text(p -> 'turns') from unnest(v_pieces[v_i:v_n]) p);
      v_starts[v_i] := coalesce(v_from, v_after, now());
    end loop;
  else
    v_starts := v_froms || v_since;
  end if;
  v_since := v_starts[v_n + 1];

  for v_i in 1 .. v_n loop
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
    insert into public.checklist_session_history (item_id, machine_id, tool, session_id, label, from_at, until_at)
      values (v_item, v_machine, p_tool, p_session_id, v_session.label,
              case when v_i = 1 then null else v_starts[v_i] end, v_starts[v_i + 1]);
    v_ids := v_ids || v_item;
  end loop;

  if cardinality(v_ids) > 0 then
    update public.checklist_sessions set item_since = v_since
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  end if;
  return jsonb_build_object('status', 'ok', 'filed', cardinality(v_ids), 'item_ids', to_jsonb(v_ids),
                            'by_turn', v_by_turn);
end
$$;
revoke execute on function public.checklist_file_earlier_from_machine(bytea, text, text, timestamptz, jsonb, jsonb)
  from public, anon, authenticated;
grant execute on function public.checklist_file_earlier_from_machine(bytea, text, text, timestamptz, jsonb, jsonb)
  to service_role;
revoke execute on function public.checklist_turn_of(text) from public, anon, authenticated;
