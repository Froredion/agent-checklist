-- How sessions were sorted (migration 20261123050000, docs/PLAN.md §3b).
begin;
select plan(4);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000f1a01', 'sorted@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000f1b01', '00000000-0000-0000-0000-0000000f1a01', 'Laptop', 'darwin', '\xf101', 'pb_m_f101');
create function pg_temp.send(p_session text) returns uuid language sql as $$
  select (public.ingest_event('\xf101', 'claude', 'finished', 'web', p_session, 'Work', 't1', 60) ->> 'event_id')::uuid
$$;

select public.checklist_claim(pg_temp.send('a'));
select public.checklist_file_from_machine('\xf101', 'claude', 'a', null, 'Seat webhook', 'Keeps seats in step.', false,
                                          '{"tool": "claude", "model": "claude-opus-9", "read": 15000, "decision": "new"}');
select is((select sorted_with ->> 'model' from public.checklist_sessions where session_id = 'a'), 'claude-opus-9',
          'how a filed session was sorted is kept');
select public.checklist_claim(pg_temp.send('b'));
select public.checklist_file_from_machine('\xf101', 'claude', 'b', null, null, null, true, '{"decision": "skip"}');
select is((select sorted_with ->> 'decision' from public.checklist_sessions where session_id = 'b'), 'skip',
          'and a skipped one''s');
select public.checklist_claim(pg_temp.send('c'));
select public.checklist_file_from_machine('\xf101', 'claude', 'c', null, 'Other', null, false, '"not an object"');
select is((select sorted_with from public.checklist_sessions where session_id = 'c'), null, 'only an object is kept');

select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000f1a01", "role": "authenticated"}', true);
select is((select s -> 'sorted_with' ->> 'read' from jsonb_array_elements(public.my_checklist()) i,
                  jsonb_array_elements(i -> 'sessions') s where i ->> 'title' = 'Seat webhook'), '15000',
          'the app sees it with each session');

select * from finish();
rollback;
