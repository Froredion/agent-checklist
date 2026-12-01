-- A newer alert on a checklist item replaces the item's older "finished" alerts from other sessions (migration
-- 20261124060000, docs/PLAN.md §3b).
begin;
select plan(14);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000a6a01', 'supersede@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000a6b01', '00000000-0000-0000-0000-0000000a6a01', 'Laptop', 'darwin', '\xa601', 'pb_m_a601');
-- Every event in a transaction has the same now(), so each one is dated by hand, a minute apart.
create function pg_temp.send(p_session text, p_turn text, p_minute int, p_type text default 'finished') returns uuid
language plpgsql as $$
declare v uuid;
begin
  v := (public.ingest_event('\xa601', 'claude', p_type, 'web', p_session, 'Work', p_turn, 60, 'Did ' || p_turn)
        ->> 'event_id')::uuid;
  update public.events set created_at = now() - interval '1 hour' + make_interval(mins => p_minute) where id = v;
  return v;
end
$$;
create function pg_temp.file(p_event uuid, p_session text, p_title text) returns void language plpgsql as $$
declare v_item uuid;
begin
  perform public.checklist_claim(p_event, true, true);
  select id into v_item from public.checklist_items
  where user_id = '00000000-0000-0000-0000-0000000a6a01' and title = p_title;
  perform public.checklist_file_from_machine('\xa601', 'claude', p_session, v_item, case when v_item is null then p_title end);
end
$$;
create function pg_temp.open(p_event uuid) returns boolean language sql as $$
  select resolved_at is null and archived_at is null from public.events where id = p_event
$$;
create function pg_temp.supersede(p_session text) returns jsonb language sql as $$
  select public.checklist_supersede_from_machine('\xa601', 'claude', p_session)
$$;

-- Session a finishes on "Installer"; a second session b picks the work up.
create temp table ev (name text primary key, id uuid);
insert into ev values ('a1', pg_temp.send('a', 'a1', 1));
select pg_temp.file((select id from ev where name = 'a1'), 'a', 'Installer');
insert into ev values ('o1', pg_temp.send('o', 'o1', 2));
select pg_temp.file((select id from ev where name = 'o1'), 'o', 'Other work');
insert into ev values ('b1', pg_temp.send('b', 'b1', 3));
select pg_temp.file((select id from ev where name = 'b1'), 'b', 'Installer');

select is(jsonb_array_length(pg_temp.supersede('b') -> 'resolved_ids'), 1, 'filing b on the item replaces one alert');
select ok(not pg_temp.open((select id from ev where name = 'a1')), 'a''s older finished alert is resolved');
select is((select resolved_by from public.events where id = (select id from ev where name = 'a1')), 'newer',
          'as replaced by a newer one');
select ok(pg_temp.open((select id from ev where name = 'b1')), 'b''s own alert stays open');
select ok(pg_temp.open((select id from ev where name = 'o1')), 'another item''s alert is left alone');

-- An older session's alert never replaces a newer one.
insert into ev values ('c1', pg_temp.send('c', 'c1', 2));
select pg_temp.file((select id from ev where name = 'c1'), 'c', 'Installer');
select is(jsonb_array_length(pg_temp.supersede('c') -> 'resolved_ids'), 0, 'c''s alert is older than b''s');
select ok(pg_temp.open((select id from ev where name = 'b1')), 'so b''s stays open');
select ok(pg_temp.open((select id from ev where name = 'c1')), 'and so does c''s own');

-- "Needs you" from another session is that session waiting: it stays. A "needs you" does replace older finished ones.
insert into ev values ('c2', pg_temp.send('c', 'c2', 4, 'needs_input'));
select is(jsonb_array_length(pg_temp.supersede('c') -> 'resolved_ids'), 1, 'c''s newer "needs you" replaces b''s finished');
insert into ev values ('b2', pg_temp.send('b', 'b2', 5));
select pg_temp.supersede('b');
select ok(pg_temp.open((select id from ev where name = 'c2')), 'a newer finished never replaces another session''s "needs you"');

-- Archived alerts stay archived, not resolved.
insert into ev values ('d1', pg_temp.send('d', 'd1', 6));
select pg_temp.file((select id from ev where name = 'd1'), 'd', 'Installer');
update public.events set archived_at = now() where id = (select id from ev where name = 'd1');
insert into ev values ('b3', pg_temp.send('b', 'b3', 7));
select pg_temp.supersede('b');
select is((select resolved_at from public.events where id = (select id from ev where name = 'd1')), null,
          'an archived alert is left as it is');

-- A session that isn't on an item, and a bad token.
insert into ev values ('n1', pg_temp.send('n', 'n1', 8));
select is(pg_temp.supersede('n') -> 'resolved_ids', '[]'::jsonb, 'a session on no item replaces nothing');
select is(public.checklist_supersede_from_machine('\xdead', 'claude', 'b') ->> 'status', 'unauthorized',
          'an unknown token is refused');
select throws_ok($$ set local role authenticated; select public.checklist_supersede_from_machine('\xa601', 'claude', 'b') $$,
                 '42501', null, 'only the Worker can call it');

select * from finish();
rollback;
