-- Where the account is signed in (migration 20261111010000, docs/PLAN.md §6).
-- Run with: npx supabase test db
begin;
select plan(27);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000005a1', 'signins@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000005a2', 'other@example.com', 'authenticated', 'authenticated');

-- a1: this phone (b1), a desktop app on a connected Mac (b2), a desktop app elsewhere (b3), a browser the app never
-- described (b4), an expired session (b5). a2: one session (b9).
insert into auth.sessions (id, user_id, created_at, updated_at, user_agent, ip, not_after)
values ('00000000-0000-0000-0000-0000000005b1', '00000000-0000-0000-0000-0000000005a1', now() - interval '3 days', now(), 'AgentPing/7 CFNetwork/1568 Darwin/24', '203.0.113.7', null),
       ('00000000-0000-0000-0000-0000000005b2', '00000000-0000-0000-0000-0000000005a1', now() - interval '2 days', now() - interval '1 hour', 'Mozilla/5.0 (Macintosh)', '203.0.113.8', null),
       ('00000000-0000-0000-0000-0000000005b3', '00000000-0000-0000-0000-0000000005a1', now() - interval '2 days', now() - interval '2 hours', 'Mozilla/5.0 (Windows NT 10.0)', '198.51.100.9', null),
       ('00000000-0000-0000-0000-0000000005b4', '00000000-0000-0000-0000-0000000005a1', now() - interval '9 days', now() - interval '8 days', 'Mozilla/5.0 Chrome/140', '198.51.100.10', null),
       ('00000000-0000-0000-0000-0000000005b5', '00000000-0000-0000-0000-0000000005a1', now() - interval '9 days', null, 'old', null, now() - interval '1 day'),
       ('00000000-0000-0000-0000-0000000005b9', '00000000-0000-0000-0000-0000000005a2', now(), now(), 'Mozilla/5.0', null, null);

-- A seat, so two phones and two computers are allowed (Free has one of each).
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-0000000005a1');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-0000000005a1';
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix, machine_key)
values ('00000000-0000-0000-0000-0000000005c1', '00000000-0000-0000-0000-0000000005a1', 'Studio Mac', 'darwin', '\x5c01', 'pb_m_5c1', 'key-of-the-studio-mac'),
       ('00000000-0000-0000-0000-0000000005c2', '00000000-0000-0000-0000-0000000005a2', 'Their PC', 'windows', '\x5c02', 'pb_m_5c2', 'key-of-their-own-pc');
insert into public.channels (id, user_id, kind, address, name, verified_at)
values ('00000000-0000-0000-0000-0000000005d1', '00000000-0000-0000-0000-0000000005a1', 'expo', 'ExponentPushToken[signins-1]', 'My iPhone', now()),
       ('00000000-0000-0000-0000-0000000005d2', '00000000-0000-0000-0000-0000000005a1', 'expo', 'ExponentPushToken[signins-2]', 'Old Android', now()),
       ('00000000-0000-0000-0000-0000000005d9', '00000000-0000-0000-0000-0000000005a2', 'expo', 'ExponentPushToken[signins-9]', 'Their phone', now());

create function pg_temp.as_session(p_user text, p_session text) returns void language sql as $$
  select set_config('request.jwt.claims',
    json_build_object('sub', p_user, 'role', 'authenticated', 'session_id', p_session)::text, true);
$$;

-- Registering ---------------------------------------------------------------
set local role authenticated;
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b1');
select lives_ok($$ select public.register_sign_in('ios', 'My iPhone', 'ios', '1.0.4', null, '00000000-0000-0000-0000-0000000005d1') $$,
                'a phone describes its sign-in');
select throws_ok($$ select public.register_sign_in('toaster', 'x', 'x', '1', null, null) $$, 'P0001', 'invalid_kind',
                 'an unknown kind is refused');
select throws_ok($$ select * from public.sign_ins $$, '42501', null, 'the table itself is closed to clients');

select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b2');
select lives_ok($$ select public.register_sign_in('desktop', 'Studio-Mac.local', 'darwin', '0.2.11', 'key-of-the-studio-mac') $$,
                'the desktop app on a connected Mac');
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b3');
select lives_ok($$ select public.register_sign_in('desktop', 'DESKTOP-9', 'windows', '0.2.11', 'key-of-their-own-pc', '00000000-0000-0000-0000-0000000005d9') $$,
                'the desktop app on a computer that is connected to someone else''s account');

select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-00000000dead');
select throws_ok($$ select public.register_sign_in('web', null, null, null) $$, '28000', 'not_authenticated',
                 'a token whose session is gone can''t register');
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b9');
select throws_ok($$ select public.register_sign_in('web', null, null, null) $$, '28000', 'not_authenticated',
                 'nor one naming another user''s session');

-- The list -------------------------------------------------------------------
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b1');
select is((select count(*)::int from public.my_sign_ins()), 4, 'four live sign-ins: the expired one and the other user''s are left out');
select is((select id from public.my_sign_ins() limit 1), '00000000-0000-0000-0000-0000000005b1', 'this one comes first');
select is((select array_agg(id order by id) from public.my_sign_ins() where current),
          array['00000000-0000-0000-0000-0000000005b1'::uuid], 'and only it is current');
select is((select row(kind, name, gets_alerts, ip)::text from public.my_sign_ins() where current),
          '(ios,"My iPhone",t,203.0.113.7)', 'with what the phone said, its push channel and its address');
select is((select machine_name from public.my_sign_ins() where id = '00000000-0000-0000-0000-0000000005b2'), 'Studio Mac',
          'the desktop app is matched to the connected computer it runs on');
select is((select row(machine_id, gets_alerts)::text from public.my_sign_ins() where id = '00000000-0000-0000-0000-0000000005b3'), '(,f)',
          'another account''s computer or phone is never matched');
select is((select row(kind, name, user_agent)::text from public.my_sign_ins() where id = '00000000-0000-0000-0000-0000000005b4'),
          '(,,"Mozilla/5.0 Chrome/140")', 'a sign-in the app never described shows with its user agent');

-- What a sign-in is doesn't change later ------------------------------------
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b3');
select lives_ok($$ select public.register_sign_in('ios', 'Renamed', 'ios', '0.2.12', 'key-of-the-studio-mac') $$, 'registering again');
select is((select row(kind, name, app_version, machine_name)::text from public.my_sign_ins() where current),
          '(desktop,Renamed,0.2.12,)', 'updates the name and version but not the kind or the computer');

-- A revoked computer is no match ---------------------------------------------
reset role;
update public.machines set revoked_at = now() where id = '00000000-0000-0000-0000-0000000005c1';
set local role authenticated;
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b1');
select is((select machine_name from public.my_sign_ins() where id = '00000000-0000-0000-0000-0000000005b2'), null,
          'a revoked computer no longer matches');

-- Signing another device out -------------------------------------------------
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a2', '00000000-0000-0000-0000-0000000005b9');
select is(public.end_sign_in('00000000-0000-0000-0000-0000000005b1'), false, 'another user can''t end it');
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b2');
select is(public.end_sign_in('00000000-0000-0000-0000-0000000005b1'), true, 'the desktop app signs the phone out');
reset role;
select is((select count(*)::int from auth.sessions where id = '00000000-0000-0000-0000-0000000005b1'), 0, 'its session is gone');
select is((select count(*)::int from public.sign_ins where session_id = '00000000-0000-0000-0000-0000000005b1'), 0, 'with what it said');
select is((select count(*)::int from public.channels where id = '00000000-0000-0000-0000-0000000005d1'), 0,
          'and its push channel, so it gets no more alerts');
select is((select count(*)::int from public.channels where id = '00000000-0000-0000-0000-0000000005d2'), 1,
          'another phone''s channel stays');

-- Everywhere else ------------------------------------------------------------
set local role authenticated;
select pg_temp.as_session('00000000-0000-0000-0000-0000000005a1', '00000000-0000-0000-0000-0000000005b2');
select is(public.end_other_sign_ins(), 3, 'signs out the rest, expired ones included');
select is((select array_agg(id) from public.my_sign_ins()), array['00000000-0000-0000-0000-0000000005b2'::uuid], 'leaving this one');
reset role;
select is((select count(*)::int from public.channels where kind = 'expo' and user_id = '00000000-0000-0000-0000-0000000005a1'), 0,
          'and no phone still getting alerts, even one linked to no sign-in');
select is((select count(*)::int from auth.sessions s join public.channels c on c.user_id = s.user_id and c.kind = 'expo'
             where s.user_id = '00000000-0000-0000-0000-0000000005a2'), 1, 'the other account is untouched');

select * from finish();
rollback;
