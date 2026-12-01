-- Checklist descriptions and clearing (migration 20261123020000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(19);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000d1a01', 'desc@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000d1a02', 'desc-other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000d1b01', '00000000-0000-0000-0000-0000000d1a01', 'Laptop', 'darwin', '\xd101', 'pb_m_d101'),
       ('00000000-0000-0000-0000-0000000d1b02', '00000000-0000-0000-0000-0000000d1a02', 'Theirs', 'linux', '\xd102', 'pb_m_d102');

create function pg_temp.send(p_hash bytea, p_session text, p_turn text, p_label text, p_summary text default null)
returns uuid language sql as $$
  select (public.ingest_event(p_hash, 'claude', 'finished', 'web', p_session, p_label, p_turn, 60, p_summary) ->> 'event_id')::uuid
$$;
create function pg_temp.as_user(p_user text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated')::text, true);
$$;
create function pg_temp.item(p_title text) returns public.checklist_items language sql as $$
  select * from public.checklist_items where title = p_title
$$;

-- Filing with a description ------------------------------------------------------
select public.checklist_claim(pg_temp.send('\xd101', 's1', 't1', 'Fix login redirect', 'Fixed the redirect loop after sign-in.'));
select is((public.checklist_file_from_machine('\xd101', 'claude', 's1', null, 'Login redirect fix',
            '  Stops the   sign-in page sending people back to itself.  ') ->> 'status'), 'ok', 'the computer files it');
select is((pg_temp.item('Login redirect fix')).description, 'Stops the sign-in page sending people back to itself.',
          'a new item gets the AI''s description, tidied');

select is(public.checklist_claim(pg_temp.send('\xd101', 's2', 't1', 'Login loop on Safari')) -> 'items' -> 0 ->> 'description',
          'Stops the sign-in page sending people back to itself.', 'open items are offered with their descriptions');
select public.checklist_file_from_machine('\xd101', 'claude', 's2', (pg_temp.item('Login redirect fix')).id, 'ignored',
                                          'Stops the sign-in redirect loop, Safari included.');
select is((pg_temp.item('Login redirect fix')).description, 'Stops the sign-in redirect loop, Safari included.',
          'a session joining an item rewrites its description');

select public.checklist_claim(pg_temp.send('\xd101', 's3', 't1', 'Login on Firefox'));
select public.checklist_file_from_machine('\xd101', 'claude', 's3', (pg_temp.item('Login redirect fix')).id, 'ignored', '   ');
select is((pg_temp.item('Login redirect fix')).description, 'Stops the sign-in redirect loop, Safari included.',
          'an empty description leaves it alone');

select public.checklist_claim(pg_temp.send('\xd101', 's4', 't1', 'Dark mode'));
select public.checklist_file_from_machine('\xd101', 'claude', 's4', null, 'Dark mode', repeat('word ', 100));
select is(char_length((pg_temp.item('Dark mode')).description), 300, 'a long one is cut to 300 characters');

-- An older CLI or the Worker's own filing passes no description.
select public.checklist_claim(pg_temp.send('\xd101', 's5', 't1', 'Onboarding emails', 'Wrote the welcome email.'));
select isnt(public.checklist_file('00000000-0000-0000-0000-0000000d1b01', 'claude', 's5', null, null), null,
            'filing without a description still works');
select is((pg_temp.item('Onboarding emails')).description, null, 'and leaves none');

-- Merging -------------------------------------------------------------------------
select public.checklist_claim(pg_temp.send('\xd101', 's6', 't1', 'Night theme'));
select public.checklist_file_from_machine('\xd101', 'claude', 's6', null, 'Night theme', null);
select is(public.checklist_merge_from_machine('\xd101', 'claude', 's6', jsonb_build_array(jsonb_build_object(
            'ids', jsonb_build_array((pg_temp.item('Dark mode')).id, (pg_temp.item('Night theme')).id),
            'title', 'Dark mode', 'description', 'A dark theme for the whole app.'))) ->> 'merged', '1', 'two items merge');
select is((pg_temp.item('Dark mode')).description, 'A dark theme for the whole app.', 'under the AI''s description');

-- The app's list ------------------------------------------------------------------------
select pg_temp.as_user('00000000-0000-0000-0000-0000000d1a01');
select is((select i ->> 'description' from jsonb_array_elements(public.my_checklist()) i where i ->> 'title' = 'Login redirect fix'),
          'Stops the sign-in redirect loop, Safari included.', 'my_checklist has the description');
select is((select i ->> 'summary' from jsonb_array_elements(public.my_checklist()) i where i ->> 'title' = 'Onboarding emails'),
          'Wrote the welcome email.', 'and the newest summary of its sessions'' alerts, for items without one');
select is((select i ->> 'summary' from jsonb_array_elements(public.my_checklist()) i where i ->> 'title' = 'Dark mode'),
          null, 'null when no alert has a summary');

-- Clearing --------------------------------------------------------------------------------
reset role;
select set_config('request.jwt.claims', '', true);
select public.checklist_claim(pg_temp.send('\xd102', 'o1', 't1', 'Their work'));
select public.checklist_file_from_machine('\xd102', 'claude', 'o1', null, 'Their work', null);
update public.checklist_items set checked_at = now() where title = 'Onboarding emails';

select throws_ok($$ select public.clear_my_checklist() $$, '42501', null, 'a computer can''t clear a checklist');
select pg_temp.as_user('00000000-0000-0000-0000-0000000d1a01');
select is(public.clear_my_checklist(), 3, 'the person clears every item, checked or not');
select is(public.my_checklist(), '[]', 'nothing is left');
reset role;
select set_config('request.jwt.claims', '', true);
select is((select count(*)::int from public.checklist_sessions
            where user_id = '00000000-0000-0000-0000-0000000d1a01' and item_id is null and skipped_at is null), 6,
          'its recent sessions wait to be sorted again (migration 20261124000000)');
select is(public.checklist_claim(pg_temp.send('\xd101', 's1', 't9', 'Fix login redirect')) ->> 'status', 'classify',
          'as one does');
select is((select count(*)::int from public.checklist_items where title = 'Their work'), 1, 'other people''s stay');

select * from finish();
rollback;
