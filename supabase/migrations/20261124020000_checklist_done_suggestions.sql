-- The AI may suggest that an item is done (docs/PLAN.md §3b, user's call 2026-11-24). Only the person checks items
-- off; the computer's AI only says "this looks done" with a short reason, which the app shows next to the item.
--
-- - checklist_items.done_suggested_at / done_reason: the latest suggestion, null when there's none. A newer judgment
--   replaces it: "not done" clears it, and so does a later alert that needs the person or failed.
-- - When it sorts a session the AI also says whether the item it files it under looks done (sent with the answer).
-- - A later "finished" alert from a session already on an open item hands a CLI that can review (p_review) a review
--   job: the computer's AI reads the session again and answers done or not. At most one review per session every
--   3 minutes, and checklist_reviews_per_day() per account, so a busy session doesn't use up the person's own AI.
-- - Checking an item off or back on, or the person dismissing the suggestion, clears it.

alter table public.checklist_items
  add column done_suggested_at timestamptz,
  add column done_reason text check (char_length(done_reason) <= 200);
alter table public.checklist_sessions add column reviewed_at timestamptz;

-- One row per review handed out, to count them against the daily allowance; rows older than a day are deleted as new
-- ones are added.
create table public.checklist_reviews (
  user_id uuid not null references auth.users on delete cascade,
  at      timestamptz not null default now()
);
create index checklist_reviews_user_idx on public.checklist_reviews (user_id, at);
alter table public.checklist_reviews enable row level security;
revoke all on public.checklist_reviews from anon, authenticated;

create function public.checklist_reviews_per_day() returns int language sql immutable as $$ select 200 $$;

-- As before, plus: for a session already filed, the alert's type keeps the item's suggestion honest, and a "finished"
-- alert may hand out a review job.
drop function public.checklist_claim(uuid);
create function public.checklist_claim(p_event_id uuid, p_review boolean default false)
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
      if coalesce(p_review, false) and v_event.type = 'finished' and v_item.checked_at is null
         and (v_session.reviewed_at is null or v_session.reviewed_at < now() - interval '3 minutes') then
        delete from public.checklist_reviews where user_id = v_event.user_id and at < now() - interval '24 hours';
        if (select count(*) from public.checklist_reviews where user_id = v_event.user_id)
           < public.checklist_reviews_per_day() then
          insert into public.checklist_reviews (user_id) values (v_event.user_id);
          update public.checklist_sessions set reviewed_at = now()
            where machine_id = v_session.machine_id and tool = v_session.tool and session_id = v_session.session_id;
          return jsonb_build_object('status', 'review', 'kind', 'review', 'machine_id', v_event.machine_id,
            'tool', v_event.tool, 'session_id', v_event.session_id, 'project', v_session.project,
            'label', coalesce(v_label, v_session.label, ''), 'summary', v_event.summary,
            'item', jsonb_strip_nulls(jsonb_build_object('id', v_item.id, 'title', v_item.title,
              'description', v_item.description, 'sessions', (
                select coalesce(jsonb_agg(s.label), '[]') from (
                  select s.label from public.checklist_sessions s
                  where s.item_id = v_item.id and s.label is not null order by s.created_at desc limit 5) s))));
        end if;
      end if;
      return jsonb_build_object('status', 'filed');
    end if;
    if v_session.skipped_at is not null and v_session.claimed_at > now() - interval '30 minutes' then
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
revoke execute on function public.checklist_claim(uuid, boolean) from public, anon, authenticated;
grant execute on function public.checklist_claim(uuid, boolean) to service_role;

-- The computer's judgment of the item one of its sessions is filed under: done (with a reason) or not. Never checks it.
create function public.checklist_suggest_from_machine(p_token_hash bytea, p_tool text, p_session_id text,
                                                      p_done boolean, p_reason text default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_item    uuid;
  v_reason  text := left(public.checklist_clean_description(p_reason), 200);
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
  update public.checklist_items
    set done_suggested_at = case when p_done then now() end,
        done_reason = case when p_done then v_reason end
    where id = v_item and checked_at is null;
  return jsonb_build_object('status', 'ok', 'item_id', v_item, 'suggested', coalesce(p_done, false) and found);
end
$$;
revoke execute on function public.checklist_suggest_from_machine(bytea, text, text, boolean, text)
  from public, anon, authenticated;
grant execute on function public.checklist_suggest_from_machine(bytea, text, text, boolean, text) to service_role;

-- Checking an item off or back on clears the suggestion: it's been answered either way.
create or replace function public.set_checklist_item_checked(p_item_id uuid, p_checked boolean)
returns boolean
language plpgsql security definer set search_path = ''
as $$
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  update public.checklist_items
    set checked_at = case when p_checked then coalesce(checked_at, now()) end,
        done_suggested_at = null, done_reason = null
    where id = p_item_id and user_id = auth.uid();
  return found;
end
$$;

-- The person disagrees: the suggestion goes until the AI makes a new one.
create function public.dismiss_checklist_suggestion(p_item_id uuid)
returns boolean
language plpgsql security definer set search_path = ''
as $$
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  update public.checklist_items set done_suggested_at = null, done_reason = null
    where id = p_item_id and user_id = auth.uid();
  return found;
end
$$;
revoke execute on function public.dismiss_checklist_suggestion(uuid) from public, anon;
grant execute on function public.dismiss_checklist_suggestion(uuid) to authenticated;

-- The app's checklist, as before, with the suggestion.
create or replace function public.my_checklist()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce(jsonb_agg(jsonb_build_object(
           'id', i.id, 'project', i.project, 'title', i.title, 'description', i.description,
           'created_at', i.created_at, 'active_at', i.active_at, 'checked_at', i.checked_at,
           'done_suggested_at', i.done_suggested_at, 'done_reason', i.done_reason,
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
