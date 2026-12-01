-- A session row opens something after its stretch's alerts are purged (migration 20261130000000, docs/PLAN.md §3b).
begin;
select plan(7);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000f5a01', 'fallback@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000f5b01', '00000000-0000-0000-0000-0000000f5a01', 'Laptop', 'darwin', '\xf501', 'pb_m_f501');
create function pg_temp.send(p_session text, p_turn text, p_minute int) returns uuid
language plpgsql as $$
declare v uuid;
begin
  v := (public.ingest_event('\xf501', 'claude', 'finished', 'web', p_session, 'Work', p_turn, 60, 'Did ' || p_turn)
        ->> 'event_id')::uuid;
  update public.events set created_at = now() - interval '1 hour' + make_interval(mins => p_minute) where id = v;
  return v;
end
$$;
create function pg_temp.session_on(p_title text) returns jsonb language sql as $$
  select i -> 'sessions' -> 0 from jsonb_array_elements(public.my_checklist()) i where i ->> 'title' = p_title
$$;

-- s works on A (t1, t2), then moves on to B from t3.
select public.checklist_claim(pg_temp.send('s', 't1', 1), true, true);
select public.checklist_file_from_machine('\xf501', 'claude', 's', null, 'Item A', 'First work.');
select pg_temp.send('s', 't2', 2);
update public.checklist_sessions set reviewed_at = null;
select public.checklist_claim(pg_temp.send('s', 't3', 3), true, true);
select public.checklist_move_from_machine('\xf501', 'claude', 's', null, 'Item B', 'Other work.');
update public.events set link = 'https://claude.ai/code/session_x' where summary = 'Did t3';

select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000f5a01", "role": "authenticated"}', true);
select is(pg_temp.session_on('Item A') ->> 'event_id', (select id::text from public.events where summary = 'Did t2'),
          'while its stretch is kept, the row opens that alert');
select is(pg_temp.session_on('Item A') ->> 'latest_event_id', (select id::text from public.events where summary = 'Did t2'),
          'and latest_event_id is the same');

-- The purge takes A's stretch (archived over 7 days ago).
delete from public.events where summary in ('Did t1', 'Did t2');
select is(pg_temp.session_on('Item A') ->> 'event_id', null, 'the stretch has no alert left');
select is(pg_temp.session_on('Item A') ->> 'latest_event_id', (select id::text from public.events where summary = 'Did t3'),
          'but the session''s newest kept alert is still offered');
select is(pg_temp.session_on('Item A') ->> 'link', 'https://claude.ai/code/session_x', 'with its link');
select is(pg_temp.session_on('Item A') ->> 'open', 'false', 'and the item doesn''t count it as open');

delete from public.events where summary = 'Did t3';
select is(pg_temp.session_on('Item A') ->> 'latest_event_id', null, 'nothing once every alert is gone');

select * from finish();
rollback;
