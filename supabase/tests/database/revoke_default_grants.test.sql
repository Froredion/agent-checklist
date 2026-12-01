-- Leftover default grants are gone (migration 20261128000000, docs/PLAN.md §9).
-- Run with: npx supabase test db
begin;
select plan(4);

select is((select count(*)::int from information_schema.role_table_grants
           where grantee in ('anon', 'authenticated') and table_schema = 'public'
             and table_name in ('checklist_item_order', 'checklist_project_order', 'session_running')),
          0, 'the three RPC-only tables have no grants for the API roles');

create table public.grants_probe (id int);
select is((select count(*)::int from information_schema.role_table_grants
           where grantee in ('anon', 'authenticated') and table_schema = 'public' and table_name = 'grants_probe'),
          0, 'a new table starts with none');

set local role authenticated;
select throws_ok($$ select * from public.session_running $$, '42501', null, 'a signed-in user can''t read session_running');
reset role;
-- The tables the app does use keep theirs.
select ok(has_table_privilege('authenticated', 'public.events', 'select'), 'events is still readable (under RLS)');

select * from finish();
rollback;
