-- Archiving an alert takes its notification off every device (migration 20261106100000, docs/PLAN.md §3).
-- Run with: npx supabase test db
begin;
select plan(11);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000e1', 'clear@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000e2', 'other@example.com', 'authenticated', 'authenticated');
-- A seat, so two phones and two computers are allowed (Free has one of each).
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-0000000000e1');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-0000000000e1';
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000e3', '00000000-0000-0000-0000-0000000000e1', 'Clear laptop', 'darwin',
        '\xe3', 'pb_m_eee'),
       ('00000000-0000-0000-0000-0000000000e4', '00000000-0000-0000-0000-0000000000e1', 'Clear desktop', 'darwin',
        '\xe4', 'pb_m_ee4');
insert into public.channels (id, user_id, kind, name, address, verified_at)
values ('00000000-0000-0000-0000-0000000000e5', '00000000-0000-0000-0000-0000000000e1', 'expo', 'Phone A', 'ExponentPushToken[a]', now()),
       ('00000000-0000-0000-0000-0000000000e6', '00000000-0000-0000-0000-0000000000e1', 'expo', 'Phone B', 'ExponentPushToken[b]', now());

-- The phones to tell ----------------------------------------------------------
select is(cardinality(public.push_addresses('00000000-0000-0000-0000-0000000000e1')), 2, 'every phone by default');
select is(public.push_addresses('00000000-0000-0000-0000-0000000000e1', '00000000-0000-0000-0000-0000000000e5'),
          array['ExponentPushToken[b]'], 'without the phone that archived');

-- What a computer learns ------------------------------------------------------
create function pg_temp.cleared(p_hash bytea, p_session text) returns jsonb language sql as $$
  select public.cleared_sessions(p_hash, jsonb_build_array(jsonb_build_object('tool', 'claude', 'session_id', p_session)))
$$;

select is(public.ingest_event('\xe3', 'claude', 'finished', 'web', 's1', null, 't1', 60) ->> 'status', 'accepted', 'an alert');
select is(pg_temp.cleared('\xe3', 's1') -> 'cleared', '[]', 'an open alert is not cleared');

update public.events set archived_at = now() where session_id = 's1';
select is(pg_temp.cleared('\xe3', 's1') -> 'cleared' -> 0 ->> 'session_id', 's1', 'an archived one is');
select ok((pg_temp.cleared('\xe3', 's1') -> 'cleared' -> 0 ->> 'archived_s')::bigint >= extract(epoch from now())::bigint - 1,
          'and says when, so a newer notification can stay');
select is(pg_temp.cleared('\xe4', 's1') -> 'cleared', '[]', 'another machine''s session of that name is not');
select is(pg_temp.cleared('\xe3', 'nothing') -> 'cleared', '[]', 'nor is a session with no alerts');

select is(public.ingest_event('\xe3', 'claude', 'needs_input', 'web', 's1', null, 'n2', null) ->> 'status', 'accepted', 'then a newer one');
select is(pg_temp.cleared('\xe3', 's1') -> 'cleared', '[]', 'a newer open alert keeps the session showing');

select is(pg_temp.cleared('\xff', 's1') ->> 'status', 'unauthorized', 'an unknown token gets nothing');

select * from finish();
rollback;
