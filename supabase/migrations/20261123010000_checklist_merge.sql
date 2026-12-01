-- Combining checklist items (docs/PLAN.md §3b). Filing joins a new session to an open item, but two items that already
-- exist were never combined: ones made before the computer's AI sorted anything (an older CLI names an item after its
-- session), or two sessions that started at the same moment. When the computer's AI sorts a new session it also says
-- which of the project's open items are the same work; this merges each such group into its oldest item, which keeps its
-- place in the list (oldest first) and takes the AI's title for the whole.
--
-- It runs for the session just sorted, which must be one of that computer's: only open items of that session's project,
-- all the account's, are merged; checked items are the person's and are left alone. The sessions move to the kept item
-- and the others are deleted.

create function public.checklist_merge_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_groups jsonb)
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
    update public.checklist_items
      set title = case when v_title <> '' then v_title else title end,
          active_at = greatest(active_at, (select max(active_at) from public.checklist_items where id = any (v_ids)))
      where id = v_keep.id;
    delete from public.checklist_items where id = any (v_ids);
    v_merged := v_merged + cardinality(v_ids);
  end loop;
  return jsonb_build_object('status', 'ok', 'merged', v_merged);
end
$$;

revoke execute on function public.checklist_merge_from_machine(bytea, text, text, jsonb) from public, anon, authenticated;
grant execute on function public.checklist_merge_from_machine(bytea, text, text, jsonb) to service_role;
