-- The free tier: 1 computer, 1 phone, 1,000 alerts a month without a seat (migration 20261112000000, docs/PLAN.md §10).
-- Run with: npx supabase test db
begin;
select plan(17);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000007a1', 'freetier@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix, machine_key)
values ('00000000-0000-0000-0000-0000000007b1', '00000000-0000-0000-0000-0000000007a1', 'Home Mac', 'darwin',
        '\x7b01', 'pb_m_7b1', 'free-tier-home-mac');
insert into public.device_codes (device_code_hash, user_code, hostname, platform, machine_key)
values ('\x7c01', 'FREE-0001', 'Home Mac', 'darwin', 'free-tier-home-mac'),
       ('\x7c02', 'FREE-0002', 'Work PC', 'windows', 'free-tier-work-pc'),
       ('\x7c03', 'FREE-0003', 'Work PC', 'windows', 'free-tier-work-pc'),
       ('\x7c04', 'FREE-0004', 'Laptop', 'linux', 'free-tier-laptop');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007a1","role":"authenticated"}', true);

-- What the app and the billing page show ------------------------------------------------------------------------
select is(public.my_billing() ->> 'free_limit', '1000', '1,000 free alerts');
select is(public.my_billing() ->> 'free_used', '0', 'none used yet this month');
select is((public.my_billing() ->> 'free_resets_at')::timestamptz,
          (date_trunc('month', now() at time zone 'utc') + interval '1 month') at time zone 'utc',
          'they start again on the first of next month (UTC)');
select is(public.my_billing() ->> 'machine_limit', '1', 'one computer');
select is(public.my_billing() ->> 'phone_limit', '1', 'one phone');

-- One computer ----------------------------------------------------------------------------------------------------
select lives_ok($$ select public.approve_device_code('FREE-0001', null) $$,
                'signing in again on the same computer is fine');
select throws_ok($$ select public.approve_device_code('FREE-0002', null) $$, 'P0001', 'machine_limit_reached',
                 'a second computer is refused');
reset role;
update public.machines set revoked_at = now() where id = '00000000-0000-0000-0000-0000000007b1';
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007a1","role":"authenticated"}', true);
select lives_ok($$ select public.approve_device_code('FREE-0003', null) $$,
                'after removing the old one, another computer can take its place');

-- One phone --------------------------------------------------------------------------------------------------------
select lives_ok($$ select public.register_push_channel('ExponentPushToken[free-1]', 'iPhone') $$, 'the first phone');
select lives_ok($$ select public.register_push_channel('ExponentPushToken[free-1]', 'iPhone') $$,
                'registers again on every start');
select throws_ok($$ select public.register_push_channel('ExponentPushToken[free-2]', 'Pixel') $$, 'P0001',
                 'channel_limit_reached', 'a second phone is refused');
reset role;
update public.channels set disabled_at = now() where address = 'ExponentPushToken[free-1]';
insert into public.channels (user_id, kind, address, name, verified_at)
values ('00000000-0000-0000-0000-0000000007a1', 'expo', 'ExponentPushToken[free-3]', 'iPad', now());
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007a1","role":"authenticated"}', true);
select throws_ok($$ select public.register_push_channel('ExponentPushToken[free-1]', 'iPhone') $$, 'P0001',
                 'channel_limit_reached', 'a removed phone coming back counts as a new one');

-- A seat lifts all of it ---------------------------------------------------------------------------------------------
reset role;
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-0000000007a1');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-0000000007a1';
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007a1","role":"authenticated"}', true);
select lives_ok($$ select public.approve_device_code('FREE-0004', null) $$, 'with a seat, more computers');
select lives_ok($$ select public.register_push_channel('ExponentPushToken[free-1]', 'iPhone') $$,
                'and more phones');
select is(public.my_billing() -> 'machine_limit', 'null'::jsonb, 'no computer limit with a seat');
select is(public.my_billing() -> 'phone_limit', 'null'::jsonb, 'no phone limit with a seat');

-- Accounts already over the limits keep what they have ------------------------------------------------------------
reset role;
update public.org_members set has_seat = false where user_id = '00000000-0000-0000-0000-0000000007a1';
select is((select count(*)::int from public.channels
           where user_id = '00000000-0000-0000-0000-0000000007a1' and kind = 'expo' and disabled_at is null), 2,
          'losing the seat turns no phone off');

select * from finish();
rollback;
