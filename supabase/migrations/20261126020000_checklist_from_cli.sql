-- Adding checklist items from the CLI (docs/PLAN.md §3b, user's ask 2026-11-26): `agentping checklist list|add`.
--
-- The checklist is filled by the computer's AI when a session alerts. When that didn't happen (the sort skipped the
-- session or failed, the session hasn't alerted yet, or the person just wants an item), the person, or an AI session
-- they ask, can add one with the computer's token:
--
-- - checklist_list_from_machine: the account's open items (one project or all), so a caller can see what's there before
--   adding and doesn't add a duplicate.
-- - checklist_add_from_machine: an open item of a project, by title (an open item with the same title is reused), and
--   the calling session put on it when one is given: filed if it wasn't on an item, left where it is if it's on another
--   one unless p_move, which moves it like the review's "moved on" (checklist_move_from_machine).
--
-- As before, nothing here checks an item off: only the person does, in the app. At most 60 items a hour per account
-- (counting the AI's), so a looping caller can't flood the list.

create function public.checklist_list_from_machine(p_token_hash bytea, p_project text default null)
returns jsonb
language plpgsql stable security definer set search_path = ''
as $$
declare
  v_user uuid;
begin
  select user_id into v_user from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  return jsonb_build_object('status', 'ok', 'items', (
    select coalesce(jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
             'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description, 'note', i.note,
             'tags', (select coalesce(jsonb_agg(t.key order by t.key), '[]') from jsonb_each_text(i.tags) t
                      where t.value in ('ai', 'person')),
             'looks_done', case when i.done_suggested_at is not null then true end,
             'sessions', (select count(*) from public.checklist_sessions s where s.item_id = i.id),
             'created_at', i.created_at, 'active_at', i.active_at))
           order by i.project, i.created_at), '[]')
    from (select * from public.checklist_items i
          where i.user_id = v_user and i.checked_at is null and (p_project is null or i.project = p_project)
          order by i.active_at desc limit 200) i));
end
$$;
revoke execute on function public.checklist_list_from_machine(bytea, text) from public, anon, authenticated;
grant execute on function public.checklist_list_from_machine(bytea, text) to service_role;

create function public.checklist_add_from_machine(p_token_hash bytea, p_project text, p_title text,
                                                  p_description text default null, p_tool text default null,
                                                  p_session_id text default null, p_move boolean default false)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  uuid;
  v_user     uuid;
  v_title    text := left(btrim(regexp_replace(coalesce(p_title, ''), '\s+', ' ', 'g')), 120);
  v_desc     text := public.checklist_clean_description(p_description);
  v_project  text := left(btrim(coalesce(p_project, '')), 200);
  v_session  public.checklist_sessions;
  v_has_sess boolean := false;
  v_item     uuid;
  v_created  boolean := false;
  v_filed    text;
  v_other    public.checklist_items;
  v_move     jsonb;
begin
  select id, user_id into v_machine, v_user from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if v_title = '' then
    return jsonb_build_object('status', 'invalid_title');
  end if;

  -- The session's project wins: its alerts and its sorting go by it.
  if nullif(p_tool, '') is not null and nullif(p_session_id, '') is not null then
    v_has_sess := true;
    select * into v_session from public.checklist_sessions
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id
      for update;
    if found then
      v_project := v_session.project;
    end if;
  end if;

  select id into v_item from public.checklist_items
    where user_id = v_user and project = v_project and checked_at is null and lower(title) = lower(v_title)
    order by created_at limit 1;
  if v_item is null then
    if (select count(*) from public.checklist_items
        where user_id = v_user and created_at > now() - interval '1 hour') >= 60 then
      return jsonb_build_object('status', 'too_many');
    end if;
    insert into public.checklist_items (user_id, project, title, description)
      values (v_user, v_project, v_title, v_desc) returning id into v_item;
    v_created := true;
  else
    update public.checklist_items set active_at = now(), description = coalesce(description, v_desc)
      where id = v_item;
  end if;

  if v_has_sess then
    if v_session.machine_id is null then
      insert into public.checklist_sessions (machine_id, tool, session_id, user_id, item_id, project)
        values (v_machine, p_tool, p_session_id, v_user, v_item, v_project);
      v_filed := 'filed';
    elsif v_session.item_id is null then
      update public.checklist_sessions set item_id = v_item, item_since = null, skipped_at = null, active_at = now()
        where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
      v_filed := 'filed';
    elsif v_session.item_id = v_item then
      v_filed := 'already';
    elsif coalesce(p_move, false) then
      v_move := public.checklist_move_from_machine(p_token_hash, p_tool, p_session_id, v_item, null, null);
      v_filed := case when (v_move->>'moved')::boolean then 'moved' else 'already' end;
    else
      select * into v_other from public.checklist_items where id = v_session.item_id;
      v_filed := 'elsewhere';
    end if;
  end if;

  return jsonb_strip_nulls(jsonb_build_object('status', 'ok', 'item_id', v_item, 'title',
           (select title from public.checklist_items where id = v_item), 'project', v_project, 'created', v_created,
           'session', v_filed, 'session_item_id', v_other.id, 'session_item_title', v_other.title,
           'session_item_checked', case when v_other.checked_at is not null then true end));
end
$$;
revoke execute on function public.checklist_add_from_machine(bytea, text, text, text, text, text, boolean)
  from public, anon, authenticated;
grant execute on function public.checklist_add_from_machine(bytea, text, text, text, text, text, boolean) to service_role;
