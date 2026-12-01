-- Removing checked items at once (migration 20261123040000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(8);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000e1a01', 'rm@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000e1a02', 'rm-other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000e1b01', '00000000-0000-0000-0000-0000000e1a01', 'Laptop', 'darwin', '\xe101', 'pb_m_e101'),
       ('00000000-0000-0000-0000-0000000e1b02', '00000000-0000-0000-0000-0000000e1a02', 'Theirs', 'linux', '\xe102', 'pb_m_e102');

create function pg_temp.file(p_hash bytea, p_session text, p_title text) returns void language sql as $$
  select public.checklist_claim((public.ingest_event(p_hash, 'claude', 'finished', 'web', p_session, p_title, 't1', 60)
                                 ->> 'event_id')::uuid);
  select public.checklist_file_from_machine(p_hash, 'claude', p_session, null, p_title, null);
$$;
create function pg_temp.as_user(p_user text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated')::text, true);
$$;
create function pg_temp.id(p_title text) returns uuid language sql as $$
  select id from public.checklist_items where title = p_title
$$;

select pg_temp.file('\xe101', 's1', 'Done one');
select pg_temp.file('\xe101', 's2', 'Done two');
select pg_temp.file('\xe101', 's3', 'Done three');
select pg_temp.file('\xe101', 's4', 'Still open');
select pg_temp.file('\xe102', 'o1', 'Their done');
update public.checklist_items set checked_at = now() where title in ('Done one', 'Done two', 'Done three', 'Their done');

select throws_ok($$ select public.remove_checked_items() $$, '42501', null, 'a computer can''t remove items');

select pg_temp.as_user('00000000-0000-0000-0000-0000000e1a01');
select is(public.remove_checked_items(pg_temp.id('Still open')), 0, 'an open item isn''t removed');
select is(public.remove_checked_items(pg_temp.id('Their done')), 0, 'nor someone else''s');
select is(public.remove_checked_items(pg_temp.id('Done one')), 1, 'one checked item goes at once');
select is((select count(*)::int from public.checklist_sessions where session_id = 's1'), 0, 'with its session');
select is(public.remove_checked_items(), 2, 'then every other checked item');

reset role;
select set_config('request.jwt.claims', '', true);
select is((select array_agg(title order by title) from public.checklist_items
           where user_id in ('00000000-0000-0000-0000-0000000e1a01', '00000000-0000-0000-0000-0000000e1a02')),
          array['Still open', 'Their done'], 'open items and other people''s stay');
select is((select count(*)::int from public.checklist_sessions where session_id in ('s4', 'o1')), 2, 'with their sessions');

select * from finish();
rollback;
