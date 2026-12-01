-- Renaming items, and a session that moves on to other work (migration 20261124050000, docs/PLAN.md §3b).
begin;
select plan(26);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000a5a01', 'move@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000a5a02', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000a5b01', '00000000-0000-0000-0000-0000000a5a01', 'Laptop', 'darwin', '\xa501', 'pb_m_a501'),
       ('00000000-0000-0000-0000-0000000a5b02', '00000000-0000-0000-0000-0000000a5a02', 'Other', 'darwin', '\xa502', 'pb_m_a502');
-- Every event in a transaction has the same now(), so each one is dated by hand, a minute apart.
create function pg_temp.send(p_session text, p_turn text, p_minute int, p_type text default 'finished') returns uuid
language plpgsql as $$
declare v uuid;
begin
  v := (public.ingest_event('\xa501', 'claude', p_type, 'web', p_session, 'Work', p_turn, 60, 'Did ' || p_turn)
        ->> 'event_id')::uuid;
  update public.events set created_at = now() - interval '1 hour' + make_interval(mins => p_minute) where id = v;
  return v;
end
$$;
create function pg_temp.item(p_title text) returns public.checklist_items language sql as $$
  select * from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000a5a01' and title = p_title
$$;
create function pg_temp.as_user() returns void language sql as $$
  select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a5a01", "role": "authenticated"}', true)
$$;
create function pg_temp.as_none() returns void language sql as $$ select set_config('request.jwt.claims', '', true) $$;

-- Session s works on A first.
select public.checklist_claim(pg_temp.send('s', 't1', 1), true, true);
select public.checklist_file_from_machine('\xa501', 'claude', 's', null, 'Seat checkout', 'Stripe checkout.');
select pg_temp.send('s', 't2', 2);

-- Renaming.
select pg_temp.as_user();
select is(public.rename_checklist_item((pg_temp.item('Seat checkout')).id, '  Team   seat checkout '),
          'Team seat checkout', 'the person renames an item, tidied');
select ok((pg_temp.item('Team seat checkout')).renamed_at is not null, 'and it is marked as theirs');
select throws_ok(format('select public.rename_checklist_item(%L, %L)', (pg_temp.item('Team seat checkout')).id, '  '),
                 '22023', null, 'an empty title is refused');
select is(public.my_checklist() -> 0 ->> 'renamed', 'true', 'my_checklist says it was renamed');
select pg_temp.as_none();
select throws_ok(format('select public.rename_checklist_item(%L, %L)', (pg_temp.item('Team seat checkout')).id, 'x'),
                 '42501', null, 'only a signed-in person renames');
select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a5a02", "role": "authenticated"}', true);
select throws_ok(format('select public.rename_checklist_item(%L, %L)', (pg_temp.item('Team seat checkout')).id, 'x'),
                 'P0002', null, 'and only their own items');
select pg_temp.as_none();

-- A review job for a CLI that can move sessions carries the project's other open items.
select public.checklist_claim(pg_temp.send('t', 'u1', 3), true, true);
select public.checklist_file_from_machine('\xa501', 'claude', 't', null, 'Invoice emails');
update public.checklist_sessions set reviewed_at = null;
select is(public.checklist_claim(pg_temp.send('s', 't3', 3), true, true) -> 'items' -> 0 ->> 'title', 'Invoice emails',
          'a review job lists the other open items');
update public.checklist_sessions set reviewed_at = null;
select is(public.checklist_claim(pg_temp.send('s', 't3b', 3), true) -> 'items', null,
          'not for a CLI that only judges done');

-- s moves on to new work from its latest reviewed turn (t4, minute 4).
update public.checklist_sessions set reviewed_at = null where session_id = 's';
select is(public.checklist_claim(pg_temp.send('s', 't4', 4), true, true) ->> 'kind', 'review', 'reviewed');
select is(public.checklist_move_from_machine('\xa501', 'claude', 's', null, 'CSV export', 'Exports alerts.') ->> 'moved',
          'true', 'the session moves to a new item');
select is((select count(*)::int from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000a5a01'), 3,
          'which is made');
select is((select item_id from public.checklist_sessions where session_id = 's'), (pg_temp.item('CSV export')).id,
          'and the session is on it');
select pg_temp.send('s', 't5', 5);

select pg_temp.as_user();
select is((select array_agg(a ->> 'summary' order by a ->> 'summary')
           from jsonb_array_elements(public.checklist_item_alerts((pg_temp.item('Team seat checkout')).id)) a),
          array['Did t1', 'Did t2', 'Did t3', 'Did t3b'], 'the item left keeps the alerts before the move');
select is((select array_agg(a ->> 'summary' order by a ->> 'summary')
           from jsonb_array_elements(public.checklist_item_alerts((pg_temp.item('CSV export')).id)) a),
          array['Did t4', 'Did t5'], 'the new item gets the reviewed turn and later ones');
select is((select (i -> 'alerts')::int from jsonb_array_elements(public.my_checklist()) i
           where i ->> 'title' = 'Team seat checkout'), 4, 'my_checklist counts the same');
select is((select s ->> 'moved_at' is not null from jsonb_array_elements(public.my_checklist()) i,
                  jsonb_array_elements(i -> 'sessions') s where i ->> 'title' = 'Team seat checkout'),
          true, 'the session is still listed under the item it left, as moved on');
select is((select i ->> 'summary' from jsonb_array_elements(public.my_checklist()) i
           where i ->> 'title' = 'Team seat checkout'), 'Did t3b', 'its summary is from its own alerts');
select pg_temp.as_none();

-- Moving to an existing item, to the same item, or for someone else's session.
update public.checklist_sessions set reviewed_at = now() where session_id = 's';
select is(public.checklist_move_from_machine('\xa501', 'claude', 's', (pg_temp.item('Invoice emails')).id, '') ->> 'item_id',
          (pg_temp.item('Invoice emails')).id::text, 'a session moves to an open item');
select is(public.checklist_move_from_machine('\xa501', 'claude', 's', (pg_temp.item('Invoice emails')).id, '') ->> 'moved',
          'false', 'moving to the item it is on does nothing');
select is(public.checklist_move_from_machine('\xa502', 'claude', 's', null, 'X') ->> 'status', 'unknown_session',
          'only the computer''s own sessions');
select is(public.checklist_move_from_machine('\xffff', 'claude', 's', null, 'X') ->> 'status', 'unauthorized',
          'only a known computer');

-- A merge keeps the person's title over the AI's, and the moved-on sessions go with the merged items.
select is(public.checklist_merge_from_machine('\xa501', 'claude', 't', jsonb_build_array(jsonb_build_object(
            'ids', jsonb_build_array((pg_temp.item('Team seat checkout')).id, (pg_temp.item('CSV export')).id),
            'title', 'AI title'))) ->> 'merged', '1', 'merged');
select ok((pg_temp.item('Team seat checkout')).id is not null and (pg_temp.item('AI title')).id is null,
          'the renamed title stays');
select is((select count(*)::int from public.checklist_session_history
           where item_id = (pg_temp.item('Team seat checkout')).id), 2, 'with both items'' moved-on sessions');

-- After the person checks an item off, the next finished turn is reviewed for a CLI that can move sessions.
select pg_temp.as_user();
select public.set_checklist_item_checked((pg_temp.item('Invoice emails')).id, true);
select pg_temp.as_none();
update public.checklist_sessions set reviewed_at = null;
select is(public.checklist_claim(pg_temp.send('s', 't9', 90), true) ->> 'status', 'filed',
          'a checked item gets no review for an older CLI');
update public.checklist_sessions set reviewed_at = null;
select is(public.checklist_claim(pg_temp.send('s', 't10', 91), true, true) -> 'item' ->> 'checked', 'true',
          'but does for one that can move the session, marked checked');

select * from finish();
rollback;
