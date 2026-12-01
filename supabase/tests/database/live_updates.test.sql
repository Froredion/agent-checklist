-- The owner of a machine token, for the live updates socket (migration 20261127000000, docs/PLAN.md §8).
-- Run with: npx supabase test db
begin;
select plan(5);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000001a1', 'live@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix, revoked_at)
values ('00000000-0000-0000-0000-0000000001b1', '00000000-0000-0000-0000-0000000001a1', 'Laptop', 'darwin', '\x01b1', 'pb_m_01b1', null),
       ('00000000-0000-0000-0000-0000000001b2', '00000000-0000-0000-0000-0000000001a1', 'Old', 'darwin', '\x01b2', 'pb_m_01b2', now());

select is(public.machine_owner('\x01b1'), '00000000-0000-0000-0000-0000000001a1'::uuid, 'a token names its owner');
select is(public.machine_owner('\x01b2'), null, 'a revoked token names nobody');
select is(public.machine_owner('\xffff'), null, 'nor does an unknown one');

set local role authenticated;
select throws_ok($$ select public.machine_owner('\x01b1') $$, '42501', null, 'a signed-in user can''t look tokens up');
reset role;
set local role anon;
select throws_ok($$ select public.machine_owner('\x01b1') $$, '42501', null, 'nor can anyone else');
reset role;

select * from finish();
rollback;
