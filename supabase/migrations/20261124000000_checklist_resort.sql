-- Sorting sessions again without waiting for an alert (docs/PLAN.md §3b).
--
-- A session was only sorted when it sent an alert, so clearing the checklist lost every session that didn't alert
-- again, and items made by an older CLI (Haiku, from the session's name alone) couldn't be redone. Now:
-- - clear_my_checklist deletes the items but keeps the sessions active in the last 7 days, waiting to be sorted again
--   (older ones go);
-- - each computer's watcher asks checklist_pending_jobs for its own waiting sessions every few minutes and sorts them
--   with its AI, which reads each session's log on that computer, as for a new alert.
-- A session whose sort failed comes back as skipped (the computer says so, with the reason in sorted_with), so a broken
-- AI isn't asked again and again; its next alert half an hour later tries again.

-- The open items of a project, as a sorting job offers them.
create function public.checklist_open_items(p_user uuid, p_project text)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_strip_nulls(jsonb_build_object('id', i.id, 'title', i.title,
           'description', i.description, 'sessions', (
           select coalesce(jsonb_agg(s.label), '[]') from (
             select s.label from public.checklist_sessions s
             where s.item_id = i.id and s.label is not null order by s.created_at desc limit 5) s)))
         order by i.created_at), '[]')
  from (select * from public.checklist_items i
        where i.user_id = p_user and i.project = p_project and i.checked_at is null
        order by i.active_at desc limit 40) i;
$$;
revoke execute on function public.checklist_open_items(uuid, text) from public, anon, authenticated;

-- A computer's sessions waiting to be sorted, claimed for it: up to p_limit, most recently active first, within the
-- account's daily allowance.
create function public.checklist_pending_jobs(p_token_hash bytea, p_limit int default 5)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine public.machines;
  v_room    int;
  v_jobs    jsonb := '[]';
  v_s       public.checklist_sessions;
  v_summary text;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  v_room := least(greatest(coalesce(p_limit, 5), 0), 10, public.checklist_ai_per_day() - (
    select count(*)::int from public.checklist_sessions s
    where s.user_id = v_machine.user_id and s.claimed_at > now() - interval '24 hours'));
  if v_room <= 0 then
    return jsonb_build_object('status', 'ok', 'jobs', v_jobs);
  end if;
  for v_s in
    select * from public.checklist_sessions s
    where s.machine_id = v_machine.id and s.item_id is null and s.skipped_at is null and s.label is not null
      and s.claimed_at < now() - interval '2 minutes' and s.active_at > now() - interval '7 days'
    order by s.active_at desc
    limit v_room
    for update skip locked
  loop
    update public.checklist_sessions set claimed_at = now()
      where machine_id = v_s.machine_id and tool = v_s.tool and session_id = v_s.session_id;
    select e.summary into v_summary from public.events e
      where e.machine_id = v_s.machine_id and e.tool = v_s.tool and e.session_id = v_s.session_id
      order by e.created_at desc limit 1;
    v_jobs := v_jobs || jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
      'tool', v_s.tool, 'session_id', v_s.session_id, 'project', v_s.project, 'label', v_s.label,
      'summary', v_summary, 'items', public.checklist_open_items(v_machine.user_id, v_s.project))));
  end loop;
  return jsonb_build_object('status', 'ok', 'jobs', v_jobs);
end
$$;
revoke execute on function public.checklist_pending_jobs(bytea, int) from public, anon, authenticated;
grant execute on function public.checklist_pending_jobs(bytea, int) to service_role;

-- Start over: every item goes, checked or not; sessions active in the last 7 days wait to be sorted again by their
-- computers, older ones go. Alerts are untouched. Returns how many items went.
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
    set item_id = null, skipped_at = null, sorted_with = null, claimed_at = now() - interval '1 hour'
    where user_id = auth.uid();
  delete from public.checklist_items where user_id = auth.uid();
  get diagnostics v_items = row_count;
  return v_items;
end
$$;
