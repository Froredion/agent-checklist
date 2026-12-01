-- How each session was sorted onto the checklist (docs/PLAN.md §3b): which AI answered (claude or codex), the model it
-- reported, how much of the conversation it read, how long it took, the CLI's version and the decision (join, new or
-- skip). The computer sends it with its answer and it's kept on the session, so a strange title can be traced to what
-- made it, from the app, for any computer. Never the conversation itself. The Worker keeps only known fields.

alter table public.checklist_sessions add column sorted_with jsonb;

drop function public.checklist_file_from_machine(bytea, text, text, uuid, text, text, boolean);
create function public.checklist_file_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_item_id uuid,
                                                   p_title text, p_description text default null,
                                                   p_skip boolean default false, p_sorted_with jsonb default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_item    uuid;
  v_sorted  jsonb := case when jsonb_typeof(p_sorted_with) = 'object' and length(p_sorted_with::text) <= 1000
                          then p_sorted_with end;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if coalesce(p_skip, false) or (p_item_id is null and btrim(coalesce(p_title, '')) = '') then
    update public.checklist_sessions set skipped_at = now(), claimed_at = now(), sorted_with = v_sorted
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id and item_id is null;
    return jsonb_build_object('status', case when found then 'skipped' else 'unknown_session' end);
  end if;
  v_item := public.checklist_file(v_machine, p_tool, p_session_id, p_item_id, p_title, p_description);
  if v_item is not null then
    update public.checklist_sessions set skipped_at = null, sorted_with = v_sorted
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  end if;
  return jsonb_build_object('status', case when v_item is null then 'unknown_session' else 'ok' end, 'item_id', v_item);
end
$$;

revoke execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text, text, boolean, jsonb)
  from public, anon, authenticated;
grant execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text, text, boolean, jsonb) to service_role;

-- The app's checklist, as before, with how each session was sorted.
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
