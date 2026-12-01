-- Sorting sessions again without an alert (migration 20261124000000, docs/PLAN.md §3b).
begin;
select plan(9);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000a2a01', 'resort@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000a2b01', '00000000-0000-0000-0000-0000000a2a01', 'Laptop', 'darwin', '\xa201', 'pb_m_a201'),
       ('00000000-0000-0000-0000-0000000a2b02', '00000000-0000-0000-0000-0000000a2a01', 'Studio', 'darwin', '\xa202', 'pb_m_a202');
create function pg_temp.send(p_hash bytea, p_session text, p_label text) returns uuid language sql as $$
  select (public.ingest_event(p_hash, 'claude', 'finished', 'web', p_session, p_label, 't1', 60, 'Summary of ' || p_label)
          ->> 'event_id')::uuid
$$;
create function pg_temp.file(p_hash bytea, p_session text, p_title text) returns jsonb language sql as $$
  select public.checklist_file_from_machine(p_hash, 'claude', p_session, null, p_title)
$$;

select public.checklist_claim(pg_temp.send('\xa201', 'a', 'Login fix'));
select pg_temp.file('\xa201', 'a', 'Bad title one');
select public.checklist_claim(pg_temp.send('\xa201', 'b', 'Dark mode'));
select pg_temp.file('\xa201', 'b', 'Bad title two');
select public.checklist_claim(pg_temp.send('\xa202', 'c', 'Studio work'));
select pg_temp.file('\xa202', 'c', 'Bad title three');
select public.checklist_claim(pg_temp.send('\xa201', 'old', 'Old work'));
select pg_temp.file('\xa201', 'old', 'Old title');
update public.checklist_sessions set active_at = now() - interval '8 days' where session_id = 'old';

select is(public.checklist_pending_jobs('\xa201') -> 'jobs', '[]', 'nothing waits while everything is filed');

select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a2a01", "role": "authenticated"}', true);
select is(public.clear_my_checklist(), 4, 'clearing deletes every item');
select set_config('request.jwt.claims', '', true);
select is((select count(*)::int from public.checklist_sessions where session_id = 'old'), 0, 'and sessions idle over a week');

select is((select jsonb_agg(j ->> 'session_id' order by j ->> 'session_id')
           from jsonb_array_elements(public.checklist_pending_jobs('\xa201') -> 'jobs') j), '["a", "b"]',
          'each computer gets its own waiting sessions');
select is((select j ->> 'summary' from jsonb_array_elements(public.checklist_pending_jobs('\xa202') -> 'jobs') j),
          'Summary of Studio work', 'with the newest alert''s summary');
select is(public.checklist_pending_jobs('\xa201') -> 'jobs', '[]', 'claimed, so not handed out twice');
select is(public.checklist_pending_jobs('\xffff') ->> 'status', 'unauthorized', 'only for a known computer');

select pg_temp.file('\xa201', 'a', 'Fix the login redirect');
update public.checklist_sessions set claimed_at = now() - interval '3 minutes' where session_id = 'b';
select is((select jsonb_agg(j -> 'items' -> 0 ->> 'title')
           from jsonb_array_elements(public.checklist_pending_jobs('\xa201') -> 'jobs') j), '["Fix the login redirect"]',
          'a claim that lapsed is handed out again, offering the items sorted since');
select public.checklist_file_from_machine('\xa201', 'claude', 'b', null, null, null, false,
                                          '{"decision": "failed", "error": "claude: not installed"}');
update public.checklist_sessions set claimed_at = now() - interval '3 minutes' where session_id = 'b';
select is(public.checklist_pending_jobs('\xa201') -> 'jobs', '[]', 'a failed sort isn''t handed out again by the poll');

select * from finish();
rollback;
