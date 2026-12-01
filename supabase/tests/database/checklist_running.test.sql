-- Running sessions on the checklist (migration 20261124090000, docs/PLAN.md §3b).
begin;
select plan(16);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000a7a01', 'running@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000a7a02', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000a7b01', '00000000-0000-0000-0000-0000000a7a01', 'Laptop', 'darwin', '\xa701', 'pb_m_a701'),
       ('00000000-0000-0000-0000-0000000a7b02', '00000000-0000-0000-0000-0000000a7a02', 'Other', 'darwin', '\xa702', 'pb_m_a702');

-- Session a is on "Installer" (filed from an alert an hour ago).
create function pg_temp.send(p_session text, p_turn text, p_type text default 'finished') returns uuid
language plpgsql as $$
declare v uuid;
begin
  v := (public.ingest_event('\xa701', 'claude', p_type, 'web', p_session, 'Work', p_turn, 60, 'Did ' || p_turn)
        ->> 'event_id')::uuid;
  update public.events set created_at = now() - interval '1 hour' where id = v;
  return v;
end
$$;
select public.checklist_claim(pg_temp.send('a', 'a1'), true, true);
select public.checklist_file_from_machine('\xa701', 'claude', 'a', null, 'Installer');

create function pg_temp.report(p_token bytea, p_sessions jsonb) returns jsonb language sql as $$
  select public.report_running_from_machine(p_token, p_sessions)
$$;
create function pg_temp.item() returns jsonb language plpgsql as $$
begin
  perform set_config('request.jwt.claims',
    json_build_object('sub', '00000000-0000-0000-0000-0000000a7a01', 'role', 'authenticated')::text, true);
  return (select i from jsonb_array_elements(public.my_checklist()) i where i ->> 'title' = 'Installer');
end
$$;

select is(pg_temp.item() -> 'running_since', 'null'::jsonb, 'nothing reported: not running');

select is(pg_temp.report('\xa701', '[{"tool":"claude","session_id":"a","since":"2000-01-01T00:00:00Z"}]') ->> 'status', 'ok',
          'the computer reports session a');
select ok((pg_temp.item() ->> 'running_since')::timestamptz = now(), 'running, since now when the time it gave is implausible');
select ok((pg_temp.item() -> 'sessions' -> 0 ->> 'running_since') is not null, 'and the session says so');

select pg_temp.report('\xa701', jsonb_build_array(jsonb_build_object('tool', 'claude', 'session_id', 'a',
                      'since', to_char((now() - interval '5 minutes') at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'))));
select ok((pg_temp.item() ->> 'running_since')::timestamptz between now() - interval '301 seconds' and now() - interval '299 seconds',
          'a plausible start time is kept');

-- A report goes stale after 150 s: a computer asleep or a watcher stopped leaves nothing running.
update public.session_running set seen_at = now() - interval '151 seconds';
select is(pg_temp.item() -> 'running_since', 'null'::jsonb, 'a stale report doesn''t count');
update public.session_running set seen_at = now() - interval '10 seconds';
select ok(pg_temp.item() -> 'running_since' <> 'null'::jsonb, 'a recent one does');

-- An alert from the session after the report ends it at once.
create temp table a2 as select pg_temp.send('a', 'a2') as id;
update public.events set created_at = now() - interval '5 seconds' where id = (select id from a2);
select is(pg_temp.item() -> 'running_since', 'null'::jsonb, 'an alert after the report ends the running turn');
select pg_temp.report('\xa701', '[{"tool":"claude","session_id":"a"}]');
select ok(pg_temp.item() -> 'running_since' <> 'null'::jsonb, 'the next report starts it again');

-- An empty report clears the computer's sessions; a session not in the report is dropped.
select pg_temp.report('\xa701', '[{"tool":"claude","session_id":"b"}]');
select is(pg_temp.item() -> 'running_since', 'null'::jsonb, 'a session left out of the report stops running');
select pg_temp.report('\xa701', '[]');
select is((select count(*)::int from public.session_running where machine_id = '00000000-0000-0000-0000-0000000a7b01'), 0,
          'an empty report clears the computer''s');

-- Another computer can't make this one's session run, and bad input is refused.
select pg_temp.report('\xa702', '[{"tool":"claude","session_id":"a"}]');
select is(pg_temp.item() -> 'running_since', 'null'::jsonb, 'another account''s computer with the same session id changes nothing');
select is(pg_temp.report('\xdead', '[]') ->> 'status', 'unauthorized', 'an unknown token is refused');
select is(pg_temp.report('\xa701', '{"tool":"claude"}') ->> 'status', 'invalid', 'not a list is refused');
select is(pg_temp.report('\xa701', (select jsonb_agg(jsonb_build_object('tool', 'claude', 'session_id', 's' || n))
                                    from generate_series(1, 201) n)) ->> 'status', 'invalid', 'more than 200 is refused');

-- Clients can't read or call any of it.
set local role authenticated;
select throws_ok($$ select * from public.session_running_since(gen_random_uuid(), 'claude', 'a') $$, '42501', null,
                 'the app can''t call the helper directly');
reset role;

select * from finish();
rollback;
