-- The checklist (migration 20261123000000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(40);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000c1a01', 'list@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000c1a02', 'other@example.com', 'authenticated', 'authenticated');
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-0000000c1a01');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-0000000c1a01';
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000c1b01', '00000000-0000-0000-0000-0000000c1a01', 'Laptop', 'darwin', '\xc101', 'pb_m_c101'),
       ('00000000-0000-0000-0000-0000000c1b02', '00000000-0000-0000-0000-0000000c1a01', 'Studio', 'windows', '\xc102', 'pb_m_c102'),
       ('00000000-0000-0000-0000-0000000c1b03', '00000000-0000-0000-0000-0000000c1a02', 'Theirs', 'linux', '\xc103', 'pb_m_c103');

create function pg_temp.send(p_hash bytea, p_session text, p_turn text, p_label text, p_project text default 'web',
                             p_type text default 'finished')
returns uuid language sql as $$
  select (public.ingest_event(p_hash, 'claude', p_type, p_project, p_session, p_label, p_turn, 60) ->> 'event_id')::uuid
$$;
create function pg_temp.file(p_claim jsonb, p_item uuid, p_title text) returns uuid language sql as $$
  select public.checklist_file((p_claim ->> 'machine_id')::uuid, p_claim ->> 'tool', p_claim ->> 'session_id',
                               p_item, p_title)
$$;
create function pg_temp.as_user(p_user text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated')::text, true);
$$;

-- Claiming ------------------------------------------------------------------
create temp table c (name text primary key, claim jsonb, item uuid);
grant all on c to authenticated;
insert into c (name, claim) values ('login', public.checklist_claim(pg_temp.send('\xc101', 's1', 't1', 'Fix login redirect')));
select is(claim ->> 'status', 'classify', 'a new session needs filing') from c where name = 'login';
select is(claim -> 'items', '[]', 'with no open items yet') from c where name = 'login';
select is(claim ->> 'label', 'Fix login redirect', 'it carries the label') from c where name = 'login';
select is((claim ->> 'ai')::boolean, true, 'and the AI may be asked') from c where name = 'login';
select is(public.checklist_claim(pg_temp.send('\xc101', 's1', 't2', 'Fix login redirect')) ->> 'status', 'busy',
          'a second alert while it is being filed waits');
update c set item = pg_temp.file(claim, null, 'Login redirect fix') where name = 'login';
select isnt(item, null, 'filing makes an item') from c where name = 'login';
select is(pg_temp.file(claim, null, 'Something else'), item, 'filing twice keeps the first') from c where name = 'login';
select is(public.checklist_claim(pg_temp.send('\xc101', 's1', 't3', 'Fix login redirect')) ->> 'status', 'filed',
          'a filed session is not filed again');

select is(public.checklist_claim(pg_temp.send('\xc101', 's-nolabel', 't1', null)) ->> 'status', 'skip',
          'without a label there is nothing to go on');
select is(public.checklist_claim(
            (public.ingest_event('\xc101', 'cmd', 'finished', null, 'c1', 'make', 't1', 5) ->> 'event_id')::uuid) ->> 'status',
          'skip', 'agentping run commands are not sessions');

-- Grouping --------------------------------------------------------------------
insert into c (name, claim) values ('safari', public.checklist_claim(pg_temp.send('\xc102', 's2', 't1', 'Login loop on Safari')));
select is(claim -> 'items' -> 0 ->> 'title', 'Login redirect fix', 'the project''s open items are offered') from c where name = 'safari';
select is(claim -> 'items' -> 0 -> 'sessions', '["Fix login redirect"]', 'with their sessions'' names') from c where name = 'safari';
select is(pg_temp.file(s.claim, l.item, 'ignored'), l.item, 'a related session joins the item')
  from c s, c l where s.name = 'safari' and l.name = 'login';

insert into c (name, claim) values ('api', public.checklist_claim(pg_temp.send('\xc101', 's3', 't1', 'Rate limits', 'api')));
select is(claim -> 'items', '[]', 'another project''s items are not offered') from c where name = 'api';
select isnt(pg_temp.file(c.claim, l.item, 'Rate limits'), l.item, 'nor joined, even when the AI names one')
  from c, c l where c.name = 'api' and l.name = 'login';

insert into c (name, claim) values ('same', public.checklist_claim(pg_temp.send('\xc101', 's4', 't1', 'Docs', 'api')));
select is(pg_temp.file(c.claim, null, 'rate LIMITS'), (select id from public.checklist_items where title = 'Rate limits'),
          'a new title equal to an open item''s joins it') from c where name = 'same';
insert into c (name, claim) values ('blank', public.checklist_claim(pg_temp.send('\xc101', 's5', 't1', 'Onboarding emails')));
update c set item = pg_temp.file(claim, null, '   ') where name = 'blank';
select is((select title from public.checklist_items i join c on c.item = i.id where c.name = 'blank'), 'Onboarding emails',
          'with no title the session''s label is used');

-- A computer files its own sessions with its token --------------------------------
insert into c (name, claim) values ('mine', public.checklist_claim(pg_temp.send('\xc101', 's7', 't1', 'Signup form')));
select is(public.checklist_file_from_machine('\xffff', 'claude', 's7', null, 'x') ->> 'status', 'unauthorized',
          'an unknown token files nothing');
select is(public.checklist_file_from_machine('\xc103', 'claude', 's7', null, 'Stolen') ->> 'status', 'unknown_session',
          'another account''s computer can''t file this session');
select is(public.checklist_file_from_machine('\xc102', 'claude', 's7', null, 'Wrong computer') ->> 'status',
          'unknown_session', 'nor another of the user''s computers');
update c set item = (public.checklist_file_from_machine('\xc101', 'claude', 's7', null, 'Signup form validation')
                     ->> 'item_id')::uuid where name = 'mine';
select is((select title from public.checklist_items i join c on c.item = i.id where c.name = 'mine'),
          'Signup form validation', 'its own computer files it under the AI''s title');
delete from public.checklist_items where title = 'Signup form validation';  -- keeps the counts below as they were

-- Everything in this transaction has the same now(); make the Safari session's alert the newest, and give the items
-- and sessions the order they were made in, or ties come back in any order.
update public.events set created_at = now() + interval '1 minute' where session_id = 's2';
update public.checklist_items set created_at = now() - interval '3 minutes' where title = 'Login redirect fix';
update public.checklist_items set created_at = now() - interval '2 minutes' where title = 'Rate limits';
update public.checklist_items set created_at = now() - interval '1 minute' where title = 'Onboarding emails';
update public.checklist_sessions set created_at = now() - interval '3 minutes' where session_id = 's1';

-- Reading and checking ----------------------------------------------------------
set local role authenticated;
select pg_temp.as_user('00000000-0000-0000-0000-0000000c1a01');
select is(jsonb_array_length(public.my_checklist()), 3, 'the user sees their items');
select is((select jsonb_agg(i ->> 'title') from jsonb_array_elements(public.my_checklist()) i),
          '["Login redirect fix", "Rate limits", "Onboarding emails"]', 'oldest first');
select is(public.my_checklist() -> 0 -> 'sessions' -> 1 ->> 'machine', 'Studio', 'sessions name their computer');
select is((public.my_checklist() -> 0 -> 'sessions' -> 0 ->> 'open')::boolean, true, 'and say whether an alert is open');
select is((public.my_checklist() -> 0 ->> 'alerts')::int, 4, 'items count their alerts (3 from one session, 1 from another)');
select is(jsonb_array_length(public.checklist_item_alerts((select item from c where name = 'login'))), 4,
          'an item lists its sessions'' alerts');
select is(public.checklist_item_alerts((select item from c where name = 'login')) -> 0 ->> 'session_id', 's2',
          'newest first');
select throws_ok($$ select * from public.checklist_items $$, '42501', null, 'the tables are not readable directly');

select ok(public.set_checklist_item_checked((select item from c where name = 'login'), true), 'the user checks one off');
select is((select jsonb_agg(i ->> 'title') from jsonb_array_elements(public.my_checklist()) i),
          '["Rate limits", "Onboarding emails", "Login redirect fix"]', 'checked items go to the bottom');

select pg_temp.as_user('00000000-0000-0000-0000-0000000c1a02');
select is(public.my_checklist(), '[]', 'nobody else sees them');
select ok(not public.set_checklist_item_checked((select item from c where name = 'login'), false), 'nor checks them');
select is(public.checklist_item_alerts((select item from c where name = 'login')), '[]', 'nor sees their alerts');
reset role;
select set_config('request.jwt.claims', '', true);

select throws_ok($$ select public.set_checklist_item_checked((select item from c where name = 'login'), false) $$,
                 '42501', null, 'without a signed-in person nothing is checked (a computer can''t)');

insert into c (name, claim) values ('after', public.checklist_claim(pg_temp.send('\xc101', 's6', 't1', 'Login on Firefox')));
select ok(not (claim -> 'items' @> jsonb_build_array(jsonb_build_object('title', 'Login redirect fix'))),
          'a checked item is not offered to new sessions') from c where name = 'after';

-- Purging -----------------------------------------------------------------------
update public.checklist_items set checked_at = now() - interval '4 days 1 hour' where title = 'Login redirect fix';
update public.checklist_items set checked_at = now() - interval '3 days' where title = 'Rate limits';
select lives_ok($$ select public.purge_old_events() $$, 'the hourly purge runs');
select is((select count(*)::int from public.checklist_items where title = 'Login redirect fix'), 0,
          'an item checked over 4 days ago is deleted');
select is((select count(*)::int from public.checklist_sessions where session_id in ('s1', 's2')), 0, 'with its sessions');
select is((select count(*)::int from public.checklist_items where title in ('Rate limits', 'Onboarding emails')), 2,
          'newer checked and open items stay');

select * from finish();
rollback;
