-- A session row on an item's page opened its alert only while one from that stretch was kept. The hourly purge
-- deletes alerts archived over 7 days ago and all past retention, so long-lived items listed sessions that did
-- nothing when tapped. Each session now also carries its newest kept alert from any stretch (latest_event_id) and
-- its newest link, so the app can still open something. Otherwise as in 20261124110000_checklist_tags.sql.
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
                      'latest_event_id', coalesce(e.id, l.id), 'link', l.link,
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
               order by e.created_at desc, e.resolved_at desc nulls first limit 1) e on true
             -- The session's newest alert still kept, from any stretch, and its newest link: the row opens one of
             -- them when this stretch's alerts are gone (archived over 7 days ago, or past retention).
             left join lateral (
               select (select e.id from public.events e
                       where e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
                       order by e.created_at desc limit 1) as id,
                      (select e.link from public.events e
                       where e.machine_id = s.machine_id and e.tool = s.tool and e.session_id = s.session_id
                         and e.link is not null
                       order by e.created_at desc limit 1) as link) l on true),
           'alerts', (select count(*) from public.checklist_item_events(i.id)))
         order by i.checked_at is not null, i.created_at), '[]')
  from public.checklist_items i
  where i.user_id = auth.uid();
$$;
