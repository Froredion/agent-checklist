-- Adding a computer with one link (migration 20261106040000, docs/PLAN.md §5).
-- Run with: npx supabase test db
begin;
select plan(24);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000e1', 'pair@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000e2', 'other@example.com', 'authenticated', 'authenticated');
insert into public.channels (user_id, kind, address, name, verified_at)
values ('00000000-0000-0000-0000-0000000000e1', 'expo', 'ExponentPushToken[pair]', 'Phone', now());
insert into public.device_codes (device_code_hash, user_code, hostname, platform, machine_key, expires_at)
values ('\xf1', 'PAIR-0001', 'Paired Mac', 'darwin', 'pairing-test-key-1', now() + interval '15 minutes'),
       ('\xf2', 'PAIR-0002', 'Second Mac', 'darwin', 'pairing-test-key-2', now() + interval '15 minutes'),
       ('\xf3', 'PAIR-0003', 'Third Mac', 'darwin', 'pairing-test-key-3', now() + interval '15 minutes'),
       ('\xf4', 'PAIR-0004', 'Fourth Mac', 'darwin', 'pairing-test-key-4', now() + interval '15 minutes');

-- Who may call what -------------------------------------------------------------
set local role anon;
select throws_ok($$ select public.get_pairing_code() $$, '42501', null, 'anon cannot get a pairing code');

set local role authenticated;
set local request.jwt.claims = '{"sub":"00000000-0000-0000-0000-0000000000e1"}';
select throws_ok($$ select * from public.pairing_codes $$, '42501', null, 'pairing codes are not readable by clients');
select throws_ok($$ select public.redeem_pairing_code('X', '\xf1') $$, '42501', null, 'clients cannot redeem directly');
select throws_ok($$ select public.claim_pairing_email('00000000-0000-0000-0000-0000000000e1') $$, '42501', null,
                 'clients cannot claim the email');
select throws_ok($$ select public.approve_device_code_as('00000000-0000-0000-0000-0000000000e1', gen_random_uuid(), null) $$,
                 '42501', null, 'clients cannot approve as someone else');
select throws_ok($$ select public.pairing_code_for('00000000-0000-0000-0000-0000000000e2') $$, '42501', null,
                 'clients cannot read another account''s code');

-- Getting a code ----------------------------------------------------------------
select matches(public.get_pairing_code() ->> 'code', '^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$', 'a code looks like XXXX-XXXX');
select is(public.get_pairing_code() ->> 'code', public.get_pairing_code() ->> 'code',
          'asking again gives the same code, so a link already sent keeps working');

create temp table the_code as select public.get_pairing_code() ->> 'code' as code;
grant select on the_code to service_role;

reset role;
update public.pairing_codes set expires_at = now() + interval '5 minutes'
  where code = (select code from the_code);
set local role authenticated;
select isnt(public.get_pairing_code() ->> 'code', (select code from the_code),
            'a code about to expire is replaced by a new one');
reset role;
update public.pairing_codes set expires_at = now() + interval '1 hour'
  where code = (select code from the_code);
delete from public.pairing_codes where code <> (select code from the_code);

-- Redeeming it ------------------------------------------------------------------
set local role service_role;
select is(public.redeem_pairing_code('NOPE-NOPE', '\xf1') ->> 'status', 'invalid', 'a wrong code changes nothing');
select is((select status from public.device_codes where device_code_hash = '\xf1'), 'pending', 'so the device code still waits');

select is(public.redeem_pairing_code(lower((select code from the_code)), '\xf1') -> 'tokens',
          '["ExponentPushToken[pair]"]'::jsonb, 'redeeming (any case) names the phones to tell');
select is((select status from public.device_codes where device_code_hash = '\xf1'), 'approved', 'and approves the device code');
select is((select user_id from public.device_codes where device_code_hash = '\xf1'),
          '00000000-0000-0000-0000-0000000000e1'::uuid, 'for the account that asked for the link');
select is((select machine_name from public.device_codes where device_code_hash = '\xf1'), 'Paired Mac',
          'named after the computer');
select is(public.consume_device_code('\xf1', '\xf1', 'pb_m_f1') ->> 'status', 'approved', 'the computer then gets its token');

select is(public.redeem_pairing_code((select code from the_code), '\xf2') ->> 'status', 'invalid', 'a code works once');
select is((select status from public.device_codes where device_code_hash = '\xf2'), 'pending',
          'and the second computer is left to ask for approval');

reset role;
insert into public.pairing_codes (user_id, code, expires_at)
values ('00000000-0000-0000-0000-0000000000e2', 'LATE-CODE', now() - interval '1 second');
set local role service_role;
select is(public.redeem_pairing_code('LATE-CODE', '\xf3') ->> 'status', 'invalid', 'an expired code does nothing');

select is(public.claim_pairing_email('00000000-0000-0000-0000-0000000000e2') ->> 'email', 'other@example.com',
          'the link can be emailed to the account''s own address');
select is(public.claim_pairing_email('00000000-0000-0000-0000-0000000000e2'), null, 'but only once a minute');
select is(public.redeem_pairing_code((select code from public.pairing_codes
                                      where user_id = '00000000-0000-0000-0000-0000000000e2'), '\xf3') ->> 'email',
          'other@example.com', 'the emailed code works and names its account');

-- Approving by hand still works through the shared path ---------------------------
set local role authenticated;
set local request.jwt.claims = '{"sub":"00000000-0000-0000-0000-0000000000e2"}';
select is(public.approve_device_code('pair-0004', 'By Hand') ->> 'machine_name', 'By Hand', 'approve_device_code is unchanged');
select is(public.approve_device_code('PAIR-0004', null) ->> 'message', 'invalid_or_expired_code',
          'and a used code still refuses');

select * from finish();
rollback;
