-- The person's own order of projects on the checklist (docs/PLAN.md §3b, user's ask 2026-11-24). By default the
-- project with the oldest open item comes first; a person who cares more about one project than another can move it
-- up. The order is the person's, kept on the server so the phone and the desktop app show the same one, and the AI
-- never reads or changes it.
--
-- - checklist_project_order.projects: project names, highest priority first. Projects not in it follow in the
--   automatic order, so a new project never jumps above ones the person ranked.
-- - set_checklist_project_order replaces the list (deduplicated, at most 100 names); an empty one goes back to
--   the automatic order.
-- - Clearing the checklist keeps it: the same projects come back as sessions are sorted again.

create table public.checklist_project_order (
  user_id     uuid primary key references auth.users on delete cascade,
  projects    text[] not null check (cardinality(projects) between 1 and 100),
  updated_at  timestamptz not null default now()
);
alter table public.checklist_project_order enable row level security;
-- No policies: only the functions below touch it.

create function public.my_checklist_project_order()
returns text[]
language sql stable security definer set search_path = ''
as $$
  select coalesce((select projects from public.checklist_project_order where user_id = auth.uid()), '{}');
$$;
revoke execute on function public.my_checklist_project_order() from public, anon;
grant execute on function public.my_checklist_project_order() to authenticated;

-- Returns the list as stored ('{}' once back to automatic).
create function public.set_checklist_project_order(p_projects text[])
returns text[]
language plpgsql security definer set search_path = ''
as $$
declare
  v_projects text[];
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  -- First mention wins; '' is the "No project" group, so it's kept. Names longer than a project can be are dropped.
  select coalesce(array_agg(p order by n), '{}') into v_projects
    from (select p, min(n) n from unnest(coalesce(p_projects, '{}')) with ordinality u(p, n)
          where p is not null and char_length(p) <= 200 group by p order by min(n) limit 100) d;
  if cardinality(v_projects) = 0 then
    delete from public.checklist_project_order where user_id = auth.uid();
  else
    insert into public.checklist_project_order (user_id, projects) values (auth.uid(), v_projects)
      on conflict (user_id) do update set projects = excluded.projects, updated_at = now();
  end if;
  return v_projects;
end
$$;
revoke execute on function public.set_checklist_project_order(text[]) from public, anon;
grant execute on function public.set_checklist_project_order(text[]) to authenticated;
