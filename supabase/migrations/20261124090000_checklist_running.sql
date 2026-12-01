-- Running sessions on the checklist (docs/PLAN.md §3b, user's ask 2026-11-24). Each computer's agentping watch tells
-- the server which of its sessions are working right now (report_running_from_machine, through POST
-- /v1/sessions/running): when that changes, and every 60 s while any are. A report counts for 150 s, so a computer that
-- goes to sleep or a watcher that stops leaves nothing showing as running, and an alert from the session after the
-- report (its turn ended, or it needs the person) ends it at once, before the watcher's next report.

create table public.session_running (
  machine_id uuid not null references public.machines(id) on delete cascade,
  tool       text not null,
  session_id text not null,
  since      timestamptz not null, -- when the running turn started
  seen_at    timestamptz not null default now(),
  primary key (machine_id, tool, session_id)
);
alter table public.session_running enable row level security; -- no client access; read through my_checklist

-- Replaces the computer's running sessions with the ones it reports (at most 200; an empty list says none).
create or replace function public.report_running_from_machine(p_token_hash bytea, p_sessions jsonb)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_count   int;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if jsonb_typeof(p_sessions) is distinct from 'array' or jsonb_array_length(p_sessions) > 200 then
    return jsonb_build_object('status', 'invalid');
  end if;
  with reported as (
    select distinct on (left(x->>'tool', 32), left(x->>'session_id', 128))
           left(x->>'tool', 32) as tool, left(x->>'session_id', 128) as session_id,
           -- The Worker sends a valid time or none. One in the future, or over a day old, is the computer's clock.
           case when x->>'since' ~ '^\d{4}-\d{2}-\d{2}T[0-9:.]+(Z|[+-]\d{2}:\d{2})$'
                 and (x->>'since')::timestamptz between now() - interval '1 day' and now()
                then (x->>'since')::timestamptz else now() end as since
    from jsonb_array_elements(p_sessions) x
    where jsonb_typeof(x) = 'object' and coalesce(x->>'tool', '') <> '' and coalesce(x->>'session_id', '') <> ''
  ), gone as (
    delete from public.session_running r
    where r.machine_id = v_machine
      and not exists (select 1 from reported p where p.tool = r.tool and p.session_id = r.session_id)
  )
  insert into public.session_running (machine_id, tool, session_id, since, seen_at)
    select v_machine, p.tool, p.session_id, p.since, now() from reported p
  on conflict (machine_id, tool, session_id) do update set since = excluded.since, seen_at = excluded.seen_at;
  get diagnostics v_count = row_count;
  return jsonb_build_object('status', 'ok', 'running', v_count);
end
$$;

revoke execute on function public.report_running_from_machine(bytea, jsonb) from public, anon, authenticated;
grant execute on function public.report_running_from_machine(bytea, jsonb) to service_role;

-- When a session's running turn started, or null when it isn't running: reported in the last 150 s, with no alert from
-- the session since (a finished, needs-you or failed alert ends the turn the report was about).
create or replace function public.session_running_since(p_machine uuid, p_tool text, p_session_id text)
returns timestamptz
language sql stable security definer set search_path = ''
as $$
  select r.since from public.session_running r
  where r.machine_id = p_machine and r.tool = p_tool and r.session_id = p_session_id
    and r.seen_at > now() - interval '150 seconds'
    and not exists (
      select 1 from public.events e
      where e.machine_id = r.machine_id and e.tool = r.tool and e.session_id = r.session_id
        and e.created_at > r.seen_at);
$$;

revoke execute on function public.session_running_since(uuid, text, text) from public, anon, authenticated;

-- The app's checklist, as in 20261124050000_checklist_rename_and_move.sql, with running_since on each item (its
-- earliest running session's, null when none is) and on each of its current sessions (never on one that moved on).
create or replace function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description,
           'created_at', i.created_at, 'active_at', i.active_at, 'checked_at', i.checked_at,
           'done_suggested_at', i.done_suggested_at, 'done_reason', i.done_reason, 'note', i.note,
           'renamed', i.renamed_at is not null,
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

