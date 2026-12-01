-- Free seats for life (migration 20261105040000, docs/PLAN.md §10).
-- Run with: npx supabase test db
begin;
select plan(24);

-- A has an account, P pays through Stripe, L signs up later.
insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000a1', 'a@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000b1', 'p@example.com', 'authenticated', 'authenticated');

-- Only the service role grants comps -------------------------------------------
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}', true);
select throws_ok($$ select public.grant_comp('a@example.com', 'me') $$, '42501', null,
                 'a signed-in user cannot comp themselves');
select throws_ok($$ select public.apply_comp('00000000-0000-0000-0000-0000000000a1') $$, '42501', null,
                 'nor call the helper directly');
select throws_ok($$ insert into public.comps (email, reason) values ('a@example.com', 'me') $$, '42501', null,
                 'nor write the comps table');
select throws_ok($$ select * from public.comps $$, '42501', null, 'nor read it');
select throws_ok($$ update public.orgs set status = 'comped' $$, '42501', null, 'nor set an org comped');
set local role anon;
select throws_ok($$ select public.grant_comp('a@example.com', 'me') $$, '42501', null, 'anon cannot either');
reset role;

-- An existing account ------------------------------------------------------------
select is(public.grant_comp(' A@Example.com ', 'maintainer') ->> 'status', 'comped', 'granting comps an account');
select ok(public.has_seat('00000000-0000-0000-0000-0000000000a1'), 'and gives it a seat');
select is((select status from public.orgs o join public.org_members m on m.org_id = o.id
           where m.user_id = '00000000-0000-0000-0000-0000000000a1'), 'comped', 'on its personal org');
select is((select public.sync_org_subscription(o.id, 'cus_a', 'sub_a', 'canceled', 0, 'month', now()) ->> 'status'
           from public.orgs o join public.org_members m on m.org_id = o.id
           where m.user_id = '00000000-0000-0000-0000-0000000000a1'), 'comped', 'Stripe syncing leaves it alone');
select lives_ok($$ select public.grant_comp('a@example.com', 'maintainer, again') $$, 'granting twice is fine');

-- A paying account is refused, so Stripe doesn't keep charging it.
select public.sync_org_subscription(o.id, 'cus_p', 'sub_p', 'active', 1, 'month', now() + interval '30 days')
from public.orgs o join public.org_members m on m.org_id = o.id
where m.user_id = '00000000-0000-0000-0000-0000000000b1';
select throws_ok($$ select public.grant_comp('p@example.com', 'contributor') $$, 'P0001', 'has_subscription',
                 'an account billed by Stripe cancels first');
select ok(not exists(select 1 from public.comps where email = 'p@example.com'), 'and no comp is recorded');

-- An address with no account yet ---------------------------------------------
select is(public.grant_comp('later@example.com', 'contributor: PR #12') ->> 'status', 'at_sign_up',
          'an address without an account waits for sign-up');
insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000c1', 'Later@example.com', 'authenticated', 'authenticated');
select ok(public.has_seat('00000000-0000-0000-0000-0000000000c1'), 'and gets the seat when it signs up');

-- Joining a team doesn't use its seats (migration 20261106110000) ----------------
-- T's owner has a paid team with two seats. A (comped) and M (not comped) are invited with a seat, as admins.
insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000d1', 't@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000e1', 'm@example.com', 'authenticated', 'authenticated');
insert into public.orgs (id, name, status, seats, current_period_end)
values ('00000000-0000-0000-0000-00000000f001', 'Team', 'active', 2, now() + interval '30 days');
insert into public.org_members (org_id, user_id, role)
values ('00000000-0000-0000-0000-00000000f001', '00000000-0000-0000-0000-0000000000d1', 'owner');
insert into public.org_invites (org_id, email, role, with_seat, secret_hash, invited_by)
values ('00000000-0000-0000-0000-00000000f001', 'a@example.com', 'admin', true, sha256('secret-a'::bytea),
        '00000000-0000-0000-0000-0000000000d1'),
       ('00000000-0000-0000-0000-00000000f001', 'm@example.com', 'member', true, sha256('secret-m'::bytea),
        '00000000-0000-0000-0000-0000000000d1');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}', true);
select is(public.accept_org_invite('secret-a') - 'org_id' - 'org_name',
          '{"has_seat": false, "free_access": true}'::jsonb, 'someone comped joins a team without using its seat');
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000e1","role":"authenticated"}', true);
select is(public.accept_org_invite('secret-m') - 'org_id' - 'org_name',
          '{"has_seat": true, "free_access": false}'::jsonb, 'someone else still gets the seat the invite promised');

select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000d1","role":"authenticated"}', true);
select is((select role from public.org_members_list('00000000-0000-0000-0000-00000000f001') l,
           jsonb_to_recordset(l -> 'members') as x(user_id uuid, role text)
           where x.user_id = '00000000-0000-0000-0000-0000000000a1'), 'admin', 'and can manage the team as an admin');
select throws_ok($$ select public.set_member_seat('00000000-0000-0000-0000-00000000f001',
                                                  '00000000-0000-0000-0000-0000000000a1', true) $$,
                 'P0001', 'has_free_access', 'an admin cannot give a seat to someone comped');
select throws_ok($$ select public.has_free_access('00000000-0000-0000-0000-0000000000a1') $$, '42501', null,
                 'and nobody can ask whether someone is comped directly');
reset role;

-- A comped buyer who ticked "Include me" gets no seat either.
insert into public.orgs (id, name) values ('00000000-0000-0000-0000-00000000f002', 'Second team');
insert into public.org_members (org_id, user_id, role)
values ('00000000-0000-0000-0000-00000000f002', '00000000-0000-0000-0000-0000000000a1', 'owner');
select public.sync_org_subscription('00000000-0000-0000-0000-00000000f002', 'cus_t', 'sub_t', 'active', 3, 'month',
                                    now() + interval '30 days', '00000000-0000-0000-0000-0000000000a1');
select ok(not (select has_seat from public.org_members where org_id = '00000000-0000-0000-0000-00000000f002'),
          '"Include me" leaves the seat free for someone comped');

-- Giving up the comp's seat means a team seat can be given again.
update public.org_members set has_seat = false
where user_id = '00000000-0000-0000-0000-0000000000a1'
  and org_id = (select o.id from public.orgs o join public.org_members m on m.org_id = o.id
                where o.personal and m.user_id = '00000000-0000-0000-0000-0000000000a1');
select ok(not public.has_free_access('00000000-0000-0000-0000-0000000000a1'),
          'a comp whose seat was given up no longer counts as free access');
update public.org_members set has_seat = true
where user_id = '00000000-0000-0000-0000-0000000000a1'
  and org_id = (select o.id from public.orgs o join public.org_members m on m.org_id = o.id
                where o.personal and m.user_id = '00000000-0000-0000-0000-0000000000a1');

-- Revoking ---------------------------------------------------------------------
select is(public.revoke_comp('a@example.com') ->> 'status', 'revoked', 'revoking a comp');
select ok(not public.has_seat('00000000-0000-0000-0000-0000000000a1'), 'takes the seat back');

select * from finish();
rollback;
