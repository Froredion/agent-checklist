-- A long session's earlier work gets its own items (migration 20261124080000, docs/PLAN.md §3b).
begin;
select plan(23);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000e1a01', 'earlier@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000e1b01', '00000000-0000-0000-0000-0000000e1a01', 'Laptop', 'darwin', '\xe101', 'pb_m_e101');
-- Every event in a transaction has the same now(), so each one is dated by hand, a minute apart.
create function pg_temp.send(p_session text, p_turn text, p_minute int) returns uuid
language plpgsql as $$
declare v uuid;
begin
  v := (public.ingest_event('\xe101', 'claude', 'finished', 'web', p_session, 'Work', p_turn, 60, 'Did ' || p_turn)
        ->> 'event_id')::uuid;
  update public.events set created_at = now() - interval '1 hour' + make_interval(mins => p_minute) where id = v;
  return v;
end
$$;
create function pg_temp.at(p_minute int) returns timestamptz language sql as $$
  select now() - interval '1 hour' + make_interval(mins => p_minute)
$$;
create function pg_temp.item(p_title text) returns public.checklist_items language sql as $$
  select * from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000e1a01' and title = p_title
$$;
create function pg_temp.alerts(p_title text) returns text[] language sql as $$
  select array_agg(e.summary order by e.summary) from public.checklist_item_events((pg_temp.item(p_title)).id) e
$$;

-- An open item from another session, which an earlier piece of s may join.
select public.checklist_claim(pg_temp.send('o', 'o1', 0));
select public.checklist_file_from_machine('\xe101', 'claude', 'o', null, 'CSV export');

-- Session s: a login fix (minutes 1-2), CSV export (10-11), then dark mode (20-21); first alert at 21.
select pg_temp.send('s', 't1', 1);
select pg_temp.send('s', 't2', 2);
select pg_temp.send('s', 't3', 10);
select pg_temp.send('s', 't4', 11);
select pg_temp.send('s', 't5', 20);
select public.checklist_claim(pg_temp.send('s', 't6', 21));
select public.checklist_file_from_machine('\xe101', 'claude', 's', null, 'Dark mode for settings');

select is(public.checklist_file_earlier_from_machine('\xe101', 'claude', 's', pg_temp.at(20), jsonb_build_array(
            jsonb_build_object('title', 'Safari login loop', 'description', 'Stops the loop.', 'from', pg_temp.at(1),
                               'done', true, 'done_reason', 'Fixed on iOS too.'),
            jsonb_build_object('item_id', (pg_temp.item('CSV export')).id, 'from', pg_temp.at(10), 'done', false),
            jsonb_build_object('title', 'Out of order', 'from', pg_temp.at(5)),
            jsonb_build_object('title', 'Ignored past three', 'from', pg_temp.at(15))
          )) ->> 'filed', '2', 'two pieces filed (out of order and past three are left out)');
select is((pg_temp.item('Out of order')).id, null, 'nothing made for the piece out of order');
select is((pg_temp.item('Safari login loop')).description, 'Stops the loop.', 'a new item for the first piece');
select is((pg_temp.item('Safari login loop')).done_reason, 'Fixed on iOS too.', 'suggested done');
select ok((pg_temp.item('Safari login loop')).checked_at is null, 'never checked');
select is((pg_temp.item('CSV export')).done_suggested_at, null, 'an open item joined, not done');
select is(pg_temp.alerts('Safari login loop'), array['Did t1', 'Did t2'], 'the first piece keeps the start of the session');
select is(pg_temp.alerts('CSV export'), array['Did o1', 'Did t3', 'Did t4'], 'the second its stretch, with the other session');
select is(pg_temp.alerts('Dark mode for settings'), array['Did t5', 'Did t6'], 'the current item from its start on');
select is((select item_id from public.checklist_sessions where session_id = 's'),
          (pg_temp.item('Dark mode for settings')).id, 'the session stays on its current item');

-- Only once: a session with stretches already isn't split again.
select is(public.checklist_file_earlier_from_machine('\xe101', 'claude', 's', pg_temp.at(20), jsonb_build_array(
            jsonb_build_object('title', 'Again', 'from', pg_temp.at(1)))) ->> 'filed', '0', 'not split twice');

-- A piece that is the current item's work, or starts at or after the current work, is left out.
select public.checklist_claim(pg_temp.send('u', 'u1', 30));
select public.checklist_file_from_machine('\xe101', 'claude', 'u', null, 'Push sounds');
select is(public.checklist_file_earlier_from_machine('\xe101', 'claude', 'u', pg_temp.at(30), jsonb_build_array(
            jsonb_build_object('item_id', (pg_temp.item('Push sounds')).id, 'from', pg_temp.at(25)),
            jsonb_build_object('title', 'Late', 'from', pg_temp.at(31)))) ->> 'filed', '0', 'nothing that does not line up');
select is((select item_since from public.checklist_sessions where session_id = 'u'), null,
          'and the session keeps all its alerts');

-- Another computer's token, or a session not filed, gets nothing.
select is(public.checklist_file_earlier_from_machine('\xdead', 'claude', 's', now(), '[]') ->> 'status', 'unauthorized',
          'a token that is no machine is refused');
select is(public.checklist_file_earlier_from_machine('\xe101', 'claude', 'nope', now(), '[]') ->> 'status',
          'unknown_session', 'a session not on the checklist is unknown');

-- A computer that was offline: every alert reaches the server after all the prompts (minutes 50-54), so times can't
-- cut them (20261124120000). The pieces' turns do, a "needs you" alert counting for its turn.
select pg_temp.send('f', 'p1', 50);
select pg_temp.send('f', 'p2', 51);
select pg_temp.send('f', 'p3', 52);
select (public.ingest_event('\xe101', 'claude', 'needs_input', 'web', 'f', 'Work', 'needs:p3:abc', 60, 'Asked p3')
        ->> 'event_id') is not null;
update public.events set created_at = pg_temp.at(53) where turn_id = 'needs:p3:abc';
select public.checklist_claim(pg_temp.send('f', 'p4', 54));
select public.checklist_file_from_machine('\xe101', 'claude', 'f', null, 'Offline current');
select is(public.checklist_file_earlier_from_machine('\xe101', 'claude', 'f', pg_temp.at(20), jsonb_build_array(
            jsonb_build_object('title', 'Offline first', 'from', pg_temp.at(1), 'turns', jsonb_build_array('p1', 'p2')),
            jsonb_build_object('title', 'Offline second', 'from', pg_temp.at(10), 'turns', jsonb_build_array('p3'))),
          jsonb_build_array('p4', 'p5')) ->> 'by_turn', 'true', 'cut by turn');
select is(pg_temp.alerts('Offline first'), array['Did p1', 'Did p2'], 'the first piece gets its turns');
select is(pg_temp.alerts('Offline second'), array['Asked p3', 'Did p3'], 'the second its turn, its question too');
select is(pg_temp.alerts('Offline current'), array['Did p4'], 'the current item the rest');

-- A current piece whose turn sent nothing yet (its alert was lost) starts after the session's last alert.
select pg_temp.send('g', 'q1', 60);
select public.checklist_claim(pg_temp.send('g', 'q2', 61));
select public.checklist_file_from_machine('\xe101', 'claude', 'g', null, 'Lost current');
select public.checklist_file_earlier_from_machine('\xe101', 'claude', 'g', pg_temp.at(30), jsonb_build_array(
         jsonb_build_object('title', 'Before the lost one', 'from', pg_temp.at(25), 'turns', jsonb_build_array('q1', 'q2'))),
       jsonb_build_array('q3'));
select is(pg_temp.alerts('Before the lost one'), array['Did q1', 'Did q2'], 'earlier work keeps every alert');
select is(pg_temp.alerts('Lost current'), null, 'the current item has none yet');

-- Clear checklist: the session forgets where its stretch began.
select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000e1a01", "role": "authenticated"}', true);
select public.clear_my_checklist();
select set_config('request.jwt.claims', '', true);
select is((select item_since from public.checklist_sessions where session_id = 's'), null, 'cleared sessions start over');
select is((select count(*)::int from public.checklist_session_history where session_id = 's'), 0, 'with no stretches');

select * from finish();
rollback;
