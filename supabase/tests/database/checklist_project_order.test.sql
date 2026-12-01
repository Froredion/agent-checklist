-- The person's own order of checklist projects (migration 20261124040000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(9);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000f2a01', 'order@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000f2a02', 'order-other@example.com', 'authenticated', 'authenticated');

create function pg_temp.as_user(p_user text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated')::text, true);
$$;

select throws_ok($$ select public.set_checklist_project_order('{web}') $$, '42501', 'not signed in',
                 'an order needs a signed-in person');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f2a01');
select is(public.my_checklist_project_order(), '{}'::text[], 'automatic until the person sets one');
select is(public.set_checklist_project_order(array['web', 'api', 'web', '', null, repeat('x', 201), 'cli']),
          array['web', 'api', '', 'cli'], 'deduplicated in first-mention order, "No project" kept, bad names dropped');
select is(public.my_checklist_project_order(), array['web', 'api', '', 'cli'], 'stored');
select is(public.set_checklist_project_order(array['cli', 'web']), array['cli', 'web'], 'replaced, not merged');
select is(cardinality(public.set_checklist_project_order((select array_agg('p' || n) from generate_series(1, 150) n))),
          100, 'at most 100 projects');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f2a02');
select is(public.my_checklist_project_order(), '{}'::text[], 'nobody else sees it');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f2a01');
select is(public.set_checklist_project_order('{}'), '{}'::text[], 'an empty list goes back to automatic');
select is((select count(*) from public.checklist_project_order where user_id = '00000000-0000-0000-0000-0000000f2a01')::int,
          0, 'and deletes the row');

select * from finish();
rollback;
