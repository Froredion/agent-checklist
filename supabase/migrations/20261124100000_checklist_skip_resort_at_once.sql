-- A skipped session is sorted again on its next alert instead of half an hour later (user's call, 2026-11-24): a
-- session that began as a question and turned into work stayed off the checklist for up to 30 minutes. Failed sorts
-- keep the wait. Only checklist_claim changes; it is copied from 20261124050000 with that one check replaced.

create or replace function public.checklist_claim(p_event_id uuid, p_review boolean default false, p_move boolean default false)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_event   public.events;
  v_label   text;
  v_session public.checklist_sessions;
  v_item    public.checklist_items;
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
      -- A session that needs the person or failed means the work isn't done, whatever the AI said before.
      update public.checklist_items set active_at = now(),
          done_suggested_at = case when v_event.type = 'finished' then done_suggested_at end,
          done_reason = case when v_event.type = 'finished' then done_reason end
        where id = v_session.item_id
        returning * into v_item;
      if coalesce(p_review, false) and v_event.type = 'finished'
         and (v_item.checked_at is null or (coalesce(p_move, false) and v_event.created_at > v_item.checked_at))
         and (v_session.reviewed_at is null or v_session.reviewed_at < now() - interval '3 minutes') then
        delete from public.checklist_reviews where user_id = v_event.user_id and at < now() - interval '24 hours';
        if (select count(*) from public.checklist_reviews where user_id = v_event.user_id)
           < public.checklist_reviews_per_day() then
          insert into public.checklist_reviews (user_id) values (v_event.user_id);
          update public.checklist_sessions set reviewed_at = now()
            where machine_id = v_session.machine_id and tool = v_session.tool and session_id = v_session.session_id;
          if coalesce(p_move, false) then
            select coalesce(jsonb_agg(x), '[]') into v_items
              from jsonb_array_elements(public.checklist_open_items(v_event.user_id, v_session.project)) x
              where x ->> 'id' <> v_item.id::text;
          end if;
          return jsonb_strip_nulls(jsonb_build_object('status', 'review', 'kind', 'review',
            'machine_id', v_event.machine_id, 'tool', v_event.tool, 'session_id', v_event.session_id,
            'project', v_session.project, 'label', coalesce(v_label, v_session.label, ''), 'summary', v_event.summary,
            'item', jsonb_strip_nulls(jsonb_build_object('id', v_item.id, 'title', v_item.title,
              'description', v_item.description, 'note', v_item.note, 'checked', v_item.checked_at is not null,
              'sessions', (
                select coalesce(jsonb_agg(s.label), '[]') from (
                  select s.label from public.checklist_sessions s
                  where s.item_id = v_item.id and s.label is not null order by s.created_at desc limit 5) s))),
            'items', v_items));
        end if;
      end if;
      return jsonb_build_object('status', 'filed');
    end if;
    -- A skipped session is sorted again on its next alert: one that started as a question often turns into work a
    -- turn later. Only while that sort is out is it busy. A sort that failed (no AI answered) waits half an hour, so a
    -- broken AI isn't asked on every turn.
    if v_session.skipped_at is not null and v_session.claimed_at > v_session.skipped_at
        and v_session.claimed_at > now() - interval '2 minutes' then
      return jsonb_build_object('status', 'busy');
    end if;
    if v_session.skipped_at is not null and v_session.sorted_with->>'decision' = 'failed'
        and v_session.skipped_at > now() - interval '30 minutes' then
      return jsonb_build_object('status', 'skipped');
    end if;
    if v_session.skipped_at is null and v_session.claimed_at > now() - interval '2 minutes' then
      return jsonb_build_object('status', 'busy');
    end if;
  end if;
  if v_label is null then
    return jsonb_build_object('status', 'skip');
  end if;
  if (select count(*) from public.checklist_sessions s
      where s.user_id = v_event.user_id and s.claimed_at > now() - interval '24 hours') >= public.checklist_ai_per_day() then
    return jsonb_build_object('status', 'skip');
  end if;

  insert into public.checklist_sessions (machine_id, tool, session_id, user_id, project, label)
    values (v_event.machine_id, v_event.tool, v_event.session_id, v_event.user_id, coalesce(v_event.project, ''), v_label)
    on conflict (machine_id, tool, session_id) do update
      set claimed_at = now(), label = excluded.label, project = excluded.project;

  v_items := public.checklist_open_items(v_event.user_id, coalesce(v_event.project, ''));
  return jsonb_build_object('status', 'classify', 'machine_id', v_event.machine_id, 'tool', v_event.tool,
                            'session_id', v_event.session_id, 'project', coalesce(v_event.project, ''),
                            'label', v_label, 'summary', v_event.summary, 'ai', true, 'items', v_items);
end
$$;
revoke execute on function public.checklist_claim(uuid, boolean, boolean) from public, anon, authenticated;
grant execute on function public.checklist_claim(uuid, boolean, boolean) to service_role;
