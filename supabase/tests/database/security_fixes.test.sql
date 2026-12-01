-- Fixes from the open-source security review: migrations 20261106060000, 20261106070000, 20261106080000 and
-- 20261106090000.
-- Run with: npx supabase test db
begin;
select plan(20);

insert into auth.users (id, email, aud, role, encrypted_password, email_confirmed_at)
values ('00000000-0000-0000-0000-000000000a01', 'unconfirmed@example.com', 'authenticated', 'authenticated', 'hash-1', null),
       ('00000000-0000-0000-0000-000000000a02', 'review-like@example.com', 'authenticated', 'authenticated', 'hash-2', now()),
       ('00000000-0000-0000-0000-000000000a05', 'review@agent-ping.com', 'authenticated', 'authenticated', 'hash-4', null),
       ('00000000-0000-0000-0000-000000000a03', 'inviter@example.com', 'authenticated', 'authenticated', null, now()),
       ('00000000-0000-0000-0000-000000000a04', 'second@example.com', 'authenticated', 'authenticated', null, now());

-- Nobody has a password but App Review (20261120000000 refuses them; 20261106060000 wiped ones set before confirming)
select is((select encrypted_password from auth.users where id = '00000000-0000-0000-0000-000000000a01'), null,
  'a password given at signup is refused');
select is((select encrypted_password from auth.users where id = '00000000-0000-0000-0000-000000000a02'), null,
  'and so is one on an account created confirmed');
update auth.users set encrypted_password = 'hash-3' where id = '00000000-0000-0000-0000-000000000a01';
update auth.users set email_confirmed_at = now() where id = '00000000-0000-0000-0000-000000000a01';
select is((select encrypted_password from auth.users where id = '00000000-0000-0000-0000-000000000a01'), null,
  'a password set later, by whoever holds a session, is refused too');
update auth.users set email_confirmed_at = now() where id = '00000000-0000-0000-0000-000000000a05';
select is((select encrypted_password from auth.users where id = '00000000-0000-0000-0000-000000000a05'), 'hash-4',
  'App Review keeps its password when Auth confirms the account in a second step');

-- Invites: re-inviting doesn't reset the limit ---------------------------------------------------------------------
insert into public.orgs (id, name, personal) values ('00000000-0000-0000-0000-000000000b01', 'Inviters', false),
                                                    ('00000000-0000-0000-0000-000000000b02', 'Others', false);
insert into public.org_members (org_id, user_id, role)
values ('00000000-0000-0000-0000-000000000b01', '00000000-0000-0000-0000-000000000a03', 'owner'),
       ('00000000-0000-0000-0000-000000000b02', '00000000-0000-0000-0000-000000000a04', 'owner');

create function pg_temp.invite(p_user uuid, p_org uuid, p_email text) returns text language sql as $$
  select public.create_org_invite(p_user, p_org, p_email, 'member', true, gen_random_bytes(32)) ->> 'status'
$$;

select is(pg_temp.invite('00000000-0000-0000-0000-000000000a03', '00000000-0000-0000-0000-000000000b01', 'victim@example.com'),
  'created', 'invite 1 to an address goes out');
select pg_temp.invite('00000000-0000-0000-0000-000000000a03', '00000000-0000-0000-0000-000000000b01', 'victim@example.com')
  from generate_series(1, 4);
select is((select count(*)::int from public.org_invites where email = 'victim@example.com'), 1,
  're-inviting still leaves one open invite');
select is(pg_temp.invite('00000000-0000-0000-0000-000000000a03', '00000000-0000-0000-0000-000000000b01', 'VICTIM@example.com'),
  'rate_limited', 'the sixth to one address in a day is refused, whatever its case');
select is(pg_temp.invite('00000000-0000-0000-0000-000000000a04', '00000000-0000-0000-0000-000000000b02', 'victim@example.com'),
  'rate_limited', 'and another account or team does not get around it');
select is(pg_temp.invite('00000000-0000-0000-0000-000000000a04', '00000000-0000-0000-0000-000000000b02', 'someone@example.com'),
  'created', 'other addresses still work');

select pg_temp.invite('00000000-0000-0000-0000-000000000a03', '00000000-0000-0000-0000-000000000b01', 'n' || i || '@example.com')
  from generate_series(1, 45) i;
select is(pg_temp.invite('00000000-0000-0000-0000-000000000a03', '00000000-0000-0000-0000-000000000b01', 'n46@example.com'),
  'rate_limited', 'one person sends at most 50 a day');

update public.invite_sends set sent_at = now() - interval '25 hours';
select is(pg_temp.invite('00000000-0000-0000-0000-000000000a03', '00000000-0000-0000-0000-000000000b01', 'victim@example.com'),
  'created', 'the limit clears after a day');

-- The look-up the CLI asks with -------------------------------------------------------------------------------------
insert into public.pairing_codes (user_id, code, expires_at, used_at)
values ('00000000-0000-0000-0000-000000000a03', 'GOOD-CODE', now() + interval '1 hour', null),
       ('00000000-0000-0000-0000-000000000a03', 'USED-CODE', now() + interval '1 hour', now()),
       ('00000000-0000-0000-0000-000000000a03', 'OLDX-CODE', now() - interval '1 minute', null);
select is(public.pairing_code_account(' good-code '), 'inviter@example.com', 'a good code names its account');
select is((select used_at from public.pairing_codes where code = 'GOOD-CODE'), null, 'and looking does not spend it');
select is(public.pairing_code_account('USED-CODE'), null, 'a used code names nobody');
select is(public.pairing_code_account('OLDX-CODE'), null, 'nor does an expired one');

set local role anon;
select throws_ok($$ select public.pairing_code_account('GOOD-CODE') $$, '42501', null, 'anon cannot look up a code');
select throws_ok($$ select * from public.invite_sends $$, '42501', null, 'anon cannot read the invite log');
set local role authenticated;
select throws_ok($$ select public.pairing_code_account('GOOD-CODE') $$, '42501', null, 'nor can a signed-in user');
reset role;

-- Device codes don't pile up ------------------------------------------------------------------------------------------
insert into public.device_codes (device_code_hash, user_code, platform, expires_at)
values ('\\x01', 'AAAA-AAAA', 'darwin', now() - interval '1 second'),
       ('\\x02', 'BBBB-BBBB', 'darwin', now() + interval '15 minutes');
select public.purge_old_events();
select ok(not exists(select 1 from public.device_codes where user_code = 'AAAA-AAAA'), 'the purge deletes an expired device code');
select ok(exists(select 1 from public.device_codes where user_code = 'BBBB-BBBB'), 'and keeps one still waiting');

select * from finish();
rollback;
