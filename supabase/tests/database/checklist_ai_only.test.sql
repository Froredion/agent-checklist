-- Only the AI puts work on the checklist (migration 20261123030000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(14);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000e1a01', 'ai-only@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000e1b01', '00000000-0000-0000-0000-0000000e1a01', 'Laptop', 'darwin', '\xe101', 'pb_m_e101');

create function pg_temp.send(p_session text, p_turn text, p_label text default 'Some work') returns uuid language sql as $$
  select (public.ingest_event('\xe101', 'claude', 'finished', 'web', p_session, p_label, p_turn, 60) ->> 'event_id')::uuid
$$;
create function pg_temp.items() returns int language sql as $$
  select count(*)::int from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000e1a01'
$$;

-- Skipping ----------------------------------------------------------------------
select is(public.checklist_claim(pg_temp.send('q1', 't1', 'How do I rebase?')) ->> 'status', 'classify', 'a new session is asked about');
select is(public.checklist_file_from_machine('\xe101', 'claude', 'q1', null, 'ignored', null, true) ->> 'status', 'skipped',
          'the AI says it isn''t a piece of work');
select is(pg_temp.items(), 0, 'and nothing goes on the list');
-- now() stands still in a test's transaction; the skip happened a little before the next alert.
update public.checklist_sessions set skipped_at = now() - interval '1 minute', claimed_at = now() - interval '1 minute'
  where session_id = 'q1';
select is(public.checklist_claim(pg_temp.send('q1', 't2', 'How do I rebase?')) ->> 'status', 'classify',
          'its next alert is asked about again at once: it may have become real work');
select is(public.checklist_claim(pg_temp.send('q1', 't3', 'How do I rebase?')) ->> 'status', 'busy',
          'not twice while that sort is out');
select is(public.checklist_file_from_machine('\xe101', 'claude', 'q1', null, 'Rebase onto main', 'Moves the branch onto main.')
          ->> 'status', 'ok', 'this time the AI files it');
select is((select skipped_at from public.checklist_sessions where session_id = 'q1'), null, 'and it isn''t skipped any more');

-- No answer, no item ---------------------------------------------------------------
select public.checklist_claim(pg_temp.send('f1', 't1', 'Fix the build'));
select is(public.checklist_file_from_machine('\xe101', 'claude', 'f1', null, null) ->> 'status', 'skipped',
          'an older CLI whose AI failed sends no item and no title: nothing is filed');
select is(pg_temp.items(), 1, 'so no item is named after the session');
select public.checklist_claim(pg_temp.send('f2', 't1', 'Fix the tests'));
select public.checklist_file_from_machine('\xe101', 'claude', 'f2', null, null, null, true, '{"decision": "failed"}');
select is(public.checklist_claim(pg_temp.send('f2', 't2', 'Fix the tests')) ->> 'status', 'skipped',
          'a sort that failed isn''t tried again on the next alert');
update public.checklist_sessions set skipped_at = now() - interval '31 minutes', claimed_at = now() - interval '31 minutes'
  where session_id = 'f2';
select is(public.checklist_claim(pg_temp.send('f2', 't3', 'Fix the tests')) ->> 'status', 'classify',
          'but half an hour later');

-- The daily allowance ------------------------------------------------------------------------
insert into public.checklist_sessions (machine_id, tool, session_id, user_id, label)
  select '00000000-0000-0000-0000-0000000e1b01', 'claude', 'bulk-' || g, '00000000-0000-0000-0000-0000000e1a01', 'x'
  from generate_series(1, public.checklist_ai_per_day()) g;
select is(public.checklist_claim(pg_temp.send('late', 't1', 'One too many')) ->> 'status', 'skip',
          'past the daily allowance a session isn''t asked about');
select is((select count(*)::int from public.checklist_sessions where session_id = 'late'), 0, 'nor kept');
select is(pg_temp.items(), 1, 'nor given an item');

select * from finish();
rollback;
