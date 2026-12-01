-- Only the AI puts work on the checklist (docs/PLAN.md §3b, user's call 2026-11-23).
--
-- Until now every session with a name got an item: an older CLI, a computer with no AI, a failed or missing answer, or a
-- session past the daily allowance got one named after the session. That filled the list with one item per session,
-- most of them not work worth tracking. Now a session is only put on the list by the computer's own Claude Code or
-- Codex, after reading the session itself, and it may also say the session isn't a piece of work at all ("skip").
--
-- - checklist_claim hands out a job only while the account's daily allowance lasts; past it, nothing is filed. (The
--   Worker now claims only for a CLI that sorts; for any other it doesn't call this at all.)
-- - An answer with neither an item nor a title (an older CLI whose AI failed) files nothing, as does p_skip.
--   Both leave the session unfiled and mark it skipped_at, so it isn't asked about again on every alert.
-- - A skipped session is asked about again on an alert at least 30 minutes later: a session that started with a
--   question may have turned into real work. A claim that lapsed without an answer is retried after 2 minutes, as
--   before. Unfiled sessions are deleted after a day (purge_old_events), so one that alerts after that is new again.

alter table public.checklist_sessions add column skipped_at timestamptz;

create or replace function public.checklist_claim(p_event_id uuid)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_event   public.events;
  v_label   text;
  v_session public.checklist_sessions;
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
      update public.checklist_items set active_at = now() where id = v_session.item_id;
      return jsonb_build_object('status', 'filed');
    end if;
    if v_session.skipped_at is not null and v_session.claimed_at > now() - interval '30 minutes' then
      return jsonb_build_object('status', 'skipped');
    end if;
    if v_session.skipped_at is null and v_session.claimed_at > now() - interval '2 minutes' then
      return jsonb_build_object('status', 'busy');
    end if;
  end if;
  -- Without a label there's nothing to call the session by (the user may have turned labels off). A later alert from it
  -- may carry one.
  if v_label is null then
    return jsonb_build_object('status', 'skip');
  end if;
  -- Past the daily allowance nothing is filed: a runaway loop of sessions mustn't use up the person's own AI.
  if (select count(*) from public.checklist_sessions s
      where s.user_id = v_event.user_id and s.claimed_at > now() - interval '24 hours') >= public.checklist_ai_per_day() then
    return jsonb_build_object('status', 'skip');
  end if;

  insert into public.checklist_sessions (machine_id, tool, session_id, user_id, project, label)
    values (v_event.machine_id, v_event.tool, v_event.session_id, v_event.user_id, coalesce(v_event.project, ''), v_label)
    on conflict (machine_id, tool, session_id) do update
      set claimed_at = now(), label = excluded.label, project = excluded.project;

  select coalesce(jsonb_agg(jsonb_strip_nulls(jsonb_build_object('id', i.id, 'title', i.title,
           'description', i.description, 'sessions', (
           select coalesce(jsonb_agg(s.label), '[]') from (
             select s.label from public.checklist_sessions s
             where s.item_id = i.id and s.label is not null order by s.created_at desc limit 5) s)))
         order by i.created_at), '[]')
    into v_items
    from (select * from public.checklist_items i
          where i.user_id = v_event.user_id and i.project = coalesce(v_event.project, '') and i.checked_at is null
          order by i.active_at desc limit 40) i;

  return jsonb_build_object('status', 'classify', 'machine_id', v_event.machine_id, 'tool', v_event.tool,
                            'session_id', v_event.session_id, 'project', coalesce(v_event.project, ''),
                            'label', v_label, 'summary', v_event.summary, 'ai', true, 'items', v_items);
end
$$;

-- The computer's answer. p_skip, or no item and no title, files nothing: the session is marked skipped.
drop function public.checklist_file_from_machine(bytea, text, text, uuid, text, text);
create function public.checklist_file_from_machine(p_token_hash bytea, p_tool text, p_session_id text, p_item_id uuid,
                                                   p_title text, p_description text default null,
                                                   p_skip boolean default false)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_item    uuid;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if coalesce(p_skip, false) or (p_item_id is null and btrim(coalesce(p_title, '')) = '') then
    update public.checklist_sessions set skipped_at = now(), claimed_at = now()
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id and item_id is null;
    return jsonb_build_object('status', case when found then 'skipped' else 'unknown_session' end);
  end if;
  v_item := public.checklist_file(v_machine, p_tool, p_session_id, p_item_id, p_title, p_description);
  if v_item is not null then
    update public.checklist_sessions set skipped_at = null
      where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  end if;
  return jsonb_build_object('status', case when v_item is null then 'unknown_session' else 'ok' end, 'item_id', v_item);
end
$$;

revoke execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text, text, boolean)
  from public, anon, authenticated;
grant execute on function public.checklist_file_from_machine(bytea, text, text, uuid, text, text, boolean) to service_role;
