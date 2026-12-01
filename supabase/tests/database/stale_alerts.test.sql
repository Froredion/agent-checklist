-- Stale alerts: a newer alert from a session replaces its older ones (migration 20261105060000, docs/PLAN.md §3).
-- Run with: npx supabase test db
begin;
select plan(19);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000d1', 'stale@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000d3', '00000000-0000-0000-0000-0000000000d1', 'Stale laptop', 'darwin',
        '\xd3', 'pb_m_ddd'),
       ('00000000-0000-0000-0000-0000000000d4', '00000000-0000-0000-0000-0000000000d1', 'Stale desktop', 'darwin',
        '\xd4', 'pb_m_dd4');

-- A newer alert replaces the session's older ones ----------------------------
select is(public.ingest_event('\xd3', 'claude', 'finished', 'web', 's1', null, 't1', 60) -> 'resolved_ids', '[]',
          'the first alert resolves nothing');
select is(public.ingest_event('\xd3', 'claude', 'finished', 'web', 's1', null, 't2', 60) -> 'resolved_ids',
          to_jsonb(array(select id from public.events where session_id = 's1' and turn_id = 't1')),
          'a newer finished resolves the older one');
select is((select resolved_by from public.events where session_id = 's1' and turn_id = 't1'), 'newer',
          'as replaced');
select is(public.ingest_event('\xd3', 'claude', 'needs_input', 'web', 's1', null, 'n1', null) ->> 'status',
          'accepted', 'a question in the session');
select is(public.ingest_event('\xd3', 'claude', 'finished', 'web', 's1', null, 't3', 60) ->> 'status', 'accepted',
          'then the turn finishes');
select is((select resolved_by from public.events where session_id = 's1' and turn_id = 'n1'), 'computer',
          'a finished after a question means it was answered at the computer');
select is((select count(*)::int from public.events where session_id = 's1' and resolved_at is null), 1,
          'only the newest alert of the session is open');
select is(public.ingest_event('\xd4', 'claude', 'finished', 'web', 's1', null, 't1', 60) -> 'resolved_ids', '[]',
          'the same session id on another computer is another session');
select is((select resolved_by from public.events where session_id = 's1' and turn_id = 't3'
             and machine_id = '00000000-0000-0000-0000-0000000000d3'), null,
          'so it stays open');
select is((public.resolve_session('\xd3', 'claude', 's1') ->> 'resolved')::int, 1, 'back at the session');
select is((select resolved_by from public.events where session_id = 's1' and turn_id = 't3'
             and machine_id = '00000000-0000-0000-0000-0000000000d3'), 'computer', 'resolves it as seen at the computer');

-- Finished alerts turned off in the app (migration 20261106050000) -------------
select is(public.ingest_event('\xd3', 'claude', 'finished', 'web', 'f1', null, 't1', 60) ->> 'finished_off', 'false',
          'on by default, and the answer says so');
update public.rules set event_types = '{needs_input,failed}' where user_id = '00000000-0000-0000-0000-0000000000d1';
select is(public.ingest_event('\xd3', 'claude', 'needs_input', 'web', 'f1', null, 'n1', null) ->> 'finished_off', 'true',
          'the answer says they are off');
select is(public.ingest_event('\xd3', 'claude', 'finished', 'web', 'f1', null, 't2', 60) ->> 'status', 'filtered',
          'a finished session is not sent');
select is((select resolved_by from public.events where session_id = 'f1' and turn_id = 'n1'), 'computer',
          'but it still resolves the question before it');
select is((select count(*)::int from public.events where session_id = 'f1' and turn_id = 't2'), 1,
          'and is still in the list');
select is(public.ingest_event('\xd3', 'claude', 'failed', 'web', 'f1', null, 'x1', 60) ->> 'status', 'accepted',
          'a failure is still sent');
select is(public.ingest_event('\xd3', 'cmd', 'finished', 'agentping test', null, 'Test alert', 't', null) ->> 'status',
          'accepted', 'agentping test still works');
select is(public.ingest_event('\xd3', 'cmd', 'finished', 'web', null, 'make build', 't', 60) ->> 'status', 'accepted',
          'agentping run is asking for this one alert');

select * from finish();
rollback;
