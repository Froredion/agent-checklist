-- Seats, organizations and the free tier (migrations 20261105020000 and 20261112000000, docs/PLAN.md §10).
-- Run with: npx supabase test db
begin;
select plan(59);

-- F is on the free alerts, O owns an org, M and N get invited to it.
insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000f0', 'f@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000c0', 'o@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000d0', 'm@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000e0', 'n@example.com', 'authenticated', 'authenticated');

insert into public.machines (id, user_id, name, platform, token_hash, token_prefix, machine_key)
values ('00000000-0000-0000-0000-0000000000f1', '00000000-0000-0000-0000-0000000000f0', 'F laptop', 'darwin',
        '\xf1', 'pb_m_fff', 'shared-computer-key-0001');
-- F's email alerts were on from before seats existed.
update public.channels set disabled_at = null where address = 'f@example.com';
insert into public.channels (user_id, kind, address, name, verified_at)
values ('00000000-0000-0000-0000-0000000000f0', 'expo', 'ExponentPushToken[f-phone]', 'iPhone', now());

-- Free alerts ----------------------------------------------------------------
select ok(not (public.ingest_event('\xf1', 'claude', 'finished', 'web', 's2', null, 't2', 600) -> 'channels'
               @> '[{"kind": "email"}]'),
          'without a seat, email channels are left out even when switched on');
select ok(public.ingest_event('\xf1', 'claude', 'finished', 'web', 's3', null, 't3', 600) -> 'channels'
          @> '[{"kind": "expo"}]', 'but the phone still gets the alert');
select is(public.ingest_event('\xf1', 'claude', 'finished', 'web', 's4', null, 't4', 600) ->> 'free_left', '1000',
          'ingest reports the free alerts left without counting one');

select is(public.claim_alerts(array(select id from public.events where turn_id in ('t2', 't3') order by turn_id))
            -> 1 ->> 'free_left', '998', 'claiming two alerts counts two');
select is(public.free_alerts_used('00000000-0000-0000-0000-0000000000f0'), 2, 'and stores this month''s count');

update public.events set resolved_at = now() where turn_id = 't4';
select is(public.claim_alerts(array(select id from public.events where turn_id = 't4')), '[]'::jsonb,
          'an alert resolved during its hold is not sent');
select is(public.free_alerts_used('00000000-0000-0000-0000-0000000000f0'), 2, 'and does not use a free alert');

select public.ingest_event('\xf1', 'cmd', 'finished', 'pingback test', null, 'Test alert', 'test1', null);
select is(public.claim_alerts(array(select id from public.events where turn_id = 'test1')) -> 0 -> 'free_left',
          'null'::jsonb, 'a pingback test alert is sent without counting');

update public.channel_usage set count = 999
  where user_id = '00000000-0000-0000-0000-0000000000f0' and kind = 'free_alerts';
select public.ingest_event('\xf1', 'claude', 'finished', 'web', 's5', null, 't5', 600);
select is(public.claim_alerts(array(select id from public.events where turn_id = 't5')) -> 0 ->> 'free_left', '0',
          'the 1,000th alert this month is sent, with none left');
select is(public.ingest_event('\xf1', 'claude', 'finished', 'web', 's6', null, 't6', 600) ->> 'status',
          'no_alerts_left', 'after 1,000, alerts are recorded but not sent');
select ok(exists(select 1 from public.events where turn_id = 't6'), 'the app still lists it');
select is(public.claim_alerts(array(select id from public.events where turn_id = 't6')), '[]'::jsonb,
          'and claiming it sends nothing');
select is(public.ingest_event('\xf1', 'cmd', 'finished', 'pingback test', null, 'Test alert', 'test2', null)
            ->> 'status', 'accepted', 'test alerts still work with none left');
select is(public.ingest_event('\xf1', 'cmd', 'finished', 'agentping test', null, 'Test alert', 'test3', null)
            ->> 'status', 'accepted', 'so do agentping test alerts, from the renamed CLI');

-- One computer, many accounts: free alerts for the first 3 only.
do $$
declare i int;
begin
  for i in 1..4 loop
    insert into auth.users (id, email, aud, role)
      values (('00000000-0000-0000-0000-00000000010' || i)::uuid, 'alt' || i || '@example.com', 'authenticated',
              'authenticated');
    insert into public.machines (user_id, name, platform, token_hash, token_prefix, machine_key, created_at)
      values (('00000000-0000-0000-0000-00000000010' || i)::uuid, 'Same Mac', 'darwin',
              ('\x0' || i)::bytea, 'pb_m_alt', 'shared-computer-key-0001', now() + i * interval '1 second');
  end loop;
end
$$;
select is(public.free_alerts_left('00000000-0000-0000-0000-000000000102',
            (select id from public.machines where token_hash = '\x02')), 1000,
          'a second account on the same computer gets its free alerts');
select is(public.free_alerts_left('00000000-0000-0000-0000-000000000103',
            (select id from public.machines where token_hash = '\x03')), 0,
          'the fourth account on one computer gets none');

-- Organizations --------------------------------------------------------------
select set_config('test.o_personal', (select org_id::text from public.org_members
                                      where user_id = '00000000-0000-0000-0000-0000000000c0'), true);
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000c0","role":"authenticated"}', true);
select ok(set_config('test.acme', public.create_org('  Acme  ')::text, true) is not null,
          'O creates an organization');
select is(public.my_billing() -> 'orgs' -> 1 ->> 'role', 'owner', 'and owns it');
select throws_ok($$ select public.create_org('') $$, '22023', 'invalid_name', 'an org needs a name');
select throws_ok($$ select public.set_member_seat(current_setting('test.acme')::uuid,
                      '00000000-0000-0000-0000-0000000000c0', true) $$,
                 'P0001', 'no_free_seat', 'no seats bought, none to hand out');
select is(jsonb_array_length(public.my_billing() -> 'orgs'), 2, 'my_billing lists the personal org and Acme');

-- Stripe reports a 2-seat subscription.
reset role;
select is(public.sync_org_subscription(current_setting('test.acme')::uuid, 'cus_acme', 'sub_acme',
            'active', 2, 'month', now() + interval '30 days') ->> 'status', 'synced', 'the webhook syncs a subscription');
select ok(public.org_is_paid((select o from public.orgs o where name = 'Acme')), 'an active subscription is paid');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000c0","role":"authenticated"}', true);
select lives_ok($$ select public.set_member_seat(current_setting('test.acme')::uuid,
                     '00000000-0000-0000-0000-0000000000c0', true) $$, 'O takes a seat');
select is(public.my_billing() ->> 'has_seat', 'true', 'and now has one');

-- Invites: the Worker stores the hash and emails the secret.
reset role;
select is(public.create_org_invite('00000000-0000-0000-0000-0000000000c0', current_setting('test.acme')::uuid,
            ' M@Example.com ', 'member', true, sha256(convert_to('invite-m', 'UTF8'))) ->> 'status', 'created',
          'an admin invites M');
select is(public.create_org_invite('00000000-0000-0000-0000-0000000000d0', current_setting('test.acme')::uuid,
            'x@example.com', 'member', true, '\x99') ->> 'status', 'not_allowed', 'a non-member cannot invite');
select public.create_org_invite('00000000-0000-0000-0000-0000000000c0', current_setting('test.acme')::uuid,
  'n@example.com', 'member', true, sha256(convert_to('invite-n', 'UTF8')));

set local role anon;
select is(public.org_invite_info('invite-m'), '{"status": "open", "org_name": "Acme", "with_seat": true}'::jsonb,
          'anyone with the link sees which org it is for');
select is(public.org_invite_info('nope') ->> 'status', 'expired', 'an unknown link says expired');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000e0","role":"authenticated"}', true);
select throws_ok($$ select public.accept_org_invite('invite-m') $$, 'P0001', 'invite_other_email',
                 'only the invited address can accept');
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000d0","role":"authenticated"}', true);
select is(public.accept_org_invite('invite-m') ->> 'has_seat', 'true', 'M joins Acme with the last seat');
select throws_ok($$ select public.accept_org_invite('invite-m') $$, 'P0001', 'invite_expired', 'an invite works once');
select throws_ok($$ select public.org_members_list(current_setting('test.acme')::uuid) $$,
                 '42501', 'not_allowed', 'members cannot list who else is in the org');
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000e0","role":"authenticated"}', true);
select is(public.accept_org_invite('invite-n') ->> 'has_seat', 'false', 'N joins without a seat when none is free');

-- Admin work.
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000c0","role":"authenticated"}', true);
select is(jsonb_array_length(public.org_members_list(current_setting('test.acme')::uuid) -> 'members'),
          3, 'the owner lists the members');
select throws_ok($$ select public.remove_member(current_setting('test.acme')::uuid,
                      '00000000-0000-0000-0000-0000000000c0') $$, 'P0001', 'last_owner',
                 'the last owner cannot leave');
select throws_ok($$ select public.remove_member(current_setting('test.o_personal')::uuid, '00000000-0000-0000-0000-0000000000c0') $$,
                 'P0001', 'personal_org', 'a personal org cannot be left');
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000d0","role":"authenticated"}', true);
select throws_ok($$ select public.set_member_seat(current_setting('test.acme')::uuid,
                      '00000000-0000-0000-0000-0000000000e0', true) $$, '42501', 'not_allowed',
                 'a member cannot hand out seats');

-- Lowering seats in Stripe's portal takes back the seat handed out last.
reset role;
-- now() doesn't move inside this test's transaction, so both seats carry the same time until they're told apart.
update public.org_members set seat_assigned_at = now() - interval '1 hour'
  where org_id = current_setting('test.acme')::uuid and user_id = '00000000-0000-0000-0000-0000000000c0';
select public.sync_org_subscription(current_setting('test.acme')::uuid, 'cus_acme', 'sub_acme',
  'active', 1, 'month', now() + interval '30 days');
select ok(public.has_seat('00000000-0000-0000-0000-0000000000c0') and not public.has_seat('00000000-0000-0000-0000-0000000000d0'),
          'fewer seats: the newest seat goes first');

-- Seat holders get email and don't use free alerts.
insert into public.machines (user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000c0', 'O desktop', 'linux', '\xc1', 'pb_m_ooo');
update public.channels set disabled_at = null where address = 'o@example.com';
select ok(public.ingest_event('\xc1', 'claude', 'finished', 'web', 's1', null, 'o1', 600) -> 'channels'
          @> '[{"kind": "email", "address": "o@example.com"}]', 'a seat holder gets email');
select is(public.claim_alerts(array(select id from public.events where turn_id = 'o1')) -> 0 -> 'free_left',
          'null'::jsonb, 'and their alerts are not counted');

-- Payment trouble.
update public.orgs set status = 'past_due', current_period_end = now() - interval '2 days' where name = 'Acme';
select ok(public.has_seat('00000000-0000-0000-0000-0000000000c0'), 'past due within 7 days keeps the seat');
update public.orgs set current_period_end = now() - interval '8 days' where name = 'Acme';
select ok(not public.has_seat('00000000-0000-0000-0000-0000000000c0'), 'after the grace, it stops counting');

-- An old subscription's event doesn't undo the current one.
update public.orgs set status = 'active', current_period_end = now() + interval '30 days' where name = 'Acme';
select is(public.sync_org_subscription(current_setting('test.acme')::uuid, 'cus_acme', 'sub_old',
            'canceled', 0, 'month', now()) ->> 'status', 'stale', 'events of a replaced subscription are ignored');

-- A personal org that pays gives its owner the seat.
select public.sync_org_subscription((select org_id from public.org_members
                                     where user_id = '00000000-0000-0000-0000-0000000000f0'),
  'cus_f', 'sub_f', 'active', 1, 'year', now() + interval '1 year');
select ok(public.has_seat('00000000-0000-0000-0000-0000000000f0'), 'buying for yourself is all it takes');
select is(public.ingest_event('\xf1', 'claude', 'finished', 'web', 's7', null, 't7', 600) ->> 'status', 'accepted',
          'and alerts resume');

-- Deleting an account while billing an org alone is refused.
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000c0","role":"authenticated"}', true);
select throws_ok($$ select public.delete_account() $$, 'P0001', 'owns_paid_org',
                 'the only owner of a paying org cancels first');
reset role;
update public.orgs set status = 'canceled', seats = 0 where name = 'Acme';
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000c0","role":"authenticated"}', true);
select lives_ok($$ select public.delete_account() $$, 'after canceling, the account can go');
reset role;
select ok(exists(select 1 from public.orgs where name = 'Acme'), 'Acme stays for its other members');
select is((select count(*)::int from public.org_members
           where org_id = current_setting('test.acme')::uuid and role = 'owner'), 1,
          'and a remaining member becomes its owner');
select ok(not exists(select 1 from public.orgs where id = current_setting('test.o_personal')::uuid),
          'O''s personal org went with the account');

-- What seats promise (migration 20261106030000). B buys for a new team and ticks "Include me"; T is a teammate.
insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000b0', 'b@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000b1', 't@example.com', 'authenticated', 'authenticated');
with o as (insert into public.orgs (name) values ('Team') returning id)
select set_config('test.team', id::text, true) from o;
insert into public.org_members (org_id, user_id, role)
values (current_setting('test.team')::uuid, '00000000-0000-0000-0000-0000000000b0', 'owner'),
       (current_setting('test.team')::uuid, '00000000-0000-0000-0000-0000000000b1', 'member');
select is(public.create_org_invite('00000000-0000-0000-0000-0000000000b0', current_setting('test.team')::uuid,
            'early@example.com', 'member', true, sha256(convert_to('invite-early', 'UTF8'))) ->> 'seat_held', 'false',
          'before buying, an invite holds no seat');
select is(public.org_invite_info('invite-early') ->> 'with_seat', 'false', 'and its page promises none');
delete from public.org_invites where org_id = current_setting('test.team')::uuid;

select public.sync_org_subscription(current_setting('test.team')::uuid, 'cus_team', 'sub_team', 'active', 2, 'month',
  now() + interval '30 days', '00000000-0000-0000-0000-0000000000b0');
select ok(public.has_seat('00000000-0000-0000-0000-0000000000b0'), 'the buyer who ticked Include me has a seat');
update public.org_members set has_seat = false
  where org_id = current_setting('test.team')::uuid and user_id = '00000000-0000-0000-0000-0000000000b0';
select public.sync_org_subscription(current_setting('test.team')::uuid, 'cus_team', 'sub_team', 'active', 2, 'month',
  now() + interval '30 days', '00000000-0000-0000-0000-0000000000b0');
select ok(not public.has_seat('00000000-0000-0000-0000-0000000000b0'), 'a later Stripe event doesn''t hand it back');

update public.org_members set has_seat = true
  where org_id = current_setting('test.team')::uuid and user_id = '00000000-0000-0000-0000-0000000000b0';
select is(public.create_org_invite('00000000-0000-0000-0000-0000000000b0', current_setting('test.team')::uuid,
            'first@example.com', 'member', true, sha256(convert_to('invite-first', 'UTF8'))) ->> 'seat_held', 'true',
          'one seat free: the first invite holds it');
select is(public.create_org_invite('00000000-0000-0000-0000-0000000000b0', current_setting('test.team')::uuid,
            'second@example.com', 'member', true, sha256(convert_to('invite-second', 'UTF8'))) ->> 'seat_held', 'false',
          'the second invite does not');
select is(public.org_invite_info('invite-second') ->> 'with_seat', 'true', 'its page says what is true right now');
update public.org_members set has_seat = true
  where org_id = current_setting('test.team')::uuid and user_id = '00000000-0000-0000-0000-0000000000b1';
select is(public.org_invite_info('invite-second') ->> 'with_seat', 'false', 'and stops promising once seats run out');

select * from finish();
rollback;
