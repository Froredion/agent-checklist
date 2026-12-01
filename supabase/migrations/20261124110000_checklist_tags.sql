-- Tags on checklist items (docs/PLAN.md §3b, user's ask 2026-11-24): what an item is waiting for, from a fixed set,
-- shown as chips on the item page and the list.
--
-- - verify:  built and reported working, but the person still has to try it themselves.
-- - release: done in code, but not yet released, deployed, published or submitted.
-- - waiting: blocked on someone else (a store review, a teammate, a customer).
--
-- Both the person and the computer's AI set them. checklist_items.tags maps a tag to who decided it:
--   'ai'     on, set by the AI; the AI may take it off again.
--   'person' on, set by the person; the AI never takes it off.
--   'off'    the person took it off; the AI never puts it back on.
-- A tag that's absent is off and the AI's to set. So the person's choice always wins, and the AI only has to say which
-- tags apply now (checklist_tags_from_machine), without knowing the current ones.

alter table public.checklist_items add column tags jsonb not null default '{}'
  check (jsonb_typeof(tags) = 'object');

create function public.checklist_tag_names() returns text[] language sql immutable as $$
  select array['verify', 'release', 'waiting']
$$;

-- The person turns a tag on or off. Returns the item's tags.
create function public.set_checklist_item_tag(p_item_id uuid, p_tag text, p_on boolean)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_tags jsonb;
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  if p_tag is null or not p_tag = any(public.checklist_tag_names()) then
    raise exception 'unknown tag' using errcode = '22023';
  end if;
  update public.checklist_items
    set tags = tags || jsonb_build_object(p_tag, case when coalesce(p_on, false) then 'person' else 'off' end)
    where id = p_item_id and user_id = auth.uid()
    returning tags into v_tags;
  if not found then
    raise exception 'item not found' using errcode = 'P0002';
  end if;
  return v_tags;
end
$$;
revoke execute on function public.set_checklist_item_tag(uuid, text, boolean) from public, anon;
grant execute on function public.set_checklist_item_tag(uuid, text, boolean) to authenticated;

-- The computer's AI says which tags apply now to the open item one of its sessions is on: those go on, its own others
-- come off; the person's choices stay. Unknown tags are ignored.
create function public.checklist_tags_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_tags text[])
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_item    uuid;
  v_tags    jsonb;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  select item_id into v_item from public.checklist_sessions
    where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  if v_item is null then
    return jsonb_build_object('status', 'unknown_session');
  end if;
  update public.checklist_items i
    set tags = (
      select coalesce(jsonb_object_agg(t, s), '{}') from (
        select t, case when i.tags ->> t in ('person', 'off') then i.tags ->> t
                       when t = any(coalesce(p_tags, '{}')) then 'ai' end as s
        from unnest(public.checklist_tag_names()) t) x
      where s is not null)
    where id = v_item and checked_at is null
    returning tags into v_tags;
  return jsonb_build_object('status', 'ok', 'item_id', v_item, 'tags', coalesce(v_tags, '{}'));
end
$$;
revoke execute on function public.checklist_tags_from_machine(bytea, text, text, text[]) from public, anon, authenticated;
grant execute on function public.checklist_tags_from_machine(bytea, text, text, text[]) to service_role;

-- The app's checklist, as in 20261124090000_checklist_running.sql, with each item's tags.
create or replace function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description,
           'created_at', i.created_at, 'active_at', i.active_at, 'checked_at', i.checked_at,
           'done_suggested_at', i.done_suggested_at, 'done_reason', i.done_reason, 'note', i.note,
           'renamed', i.renamed_at is not null, 'tags', i.tags,
           'running_since', (
             select min(public.session_running_since(s.machine_id, s.tool, s.session_id))
             from public.checklist_sessions s where s.item_id = i.id),
           'summary', (
             select e.summary from public.checklist_item_events(i.id) e
             where nullif(btrim(e.summary), '') is not null
             order by e.created_at desc limit 1),
           'sessions', (
             select coalesce(jsonb_agg(jsonb_build_object(
                      'tool', s.tool, 'session_id', s.session_id, 'label', s.label, 'machine', m.name,
                      'active_at', s.active_at, 'event_id', e.id, 'event_type', e.type, 'sorted_with', s.sorted_with,
                      'moved_at', s.moved_at,
                      'running_since', case when s.until_at is null
                        then public.session_running_since(s.machine_id, s.tool, s.session_id) end,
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
