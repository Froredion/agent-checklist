-- Run with: npx supabase test db
begin;
select plan(110);

-- Two users, created the way Supabase Auth would.
insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-00000000000a', 'A@Example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-00000000000b', 'b@example.com', 'authenticated', 'authenticated');

-- Signup defaults ----------------------------------------------------------
select ok(exists(select 1 from public.org_members m join public.orgs o on o.id = m.org_id
                 where m.user_id = '00000000-0000-0000-0000-00000000000a' and o.personal and m.role = 'owner'
                   and not m.has_seat and o.seats = 0),
          'new user owns a personal org with no seats');
select is(public.effective_plan('00000000-0000-0000-0000-00000000000a'), 'free', 'no trial: a new user is on Free');
select is((select used from public.free_alerts where user_id = '00000000-0000-0000-0000-00000000000a'), 0,
          'the lifetime count is no longer used');
-- A gets a seat for the tests below that need Pro (a comped org stands in for a paid one).
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-00000000000a');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-00000000000a';
select is(public.effective_plan('00000000-0000-0000-0000-00000000000a'), 'pro', 'a seat in a paid org is Pro');
select ok(exists(select 1 from public.rules where user_id = '00000000-0000-0000-0000-00000000000a'),
          'new user gets default rules');
select is((select address from public.channels
           where user_id = '00000000-0000-0000-0000-00000000000a' and kind = 'email' and verified_at is not null),
          'a@example.com', 'sign-in email becomes a verified, lower-cased email channel');
select ok((select disabled_at is not null from public.channels
           where user_id = '00000000-0000-0000-0000-00000000000a' and kind = 'email'),
          'email alerts start off');

-- B already has a machine.
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000b1', '00000000-0000-0000-0000-00000000000b', 'B laptop', 'linux',
        '\x0b', 'pb_m_bbb');

-- The CLI on A's machine started a login (the Worker inserts these as the service role).
insert into public.device_codes (device_code_hash, user_code, hostname, platform)
values ('\xd1', 'ABCD-1234', 'MacBook-Pro', 'darwin'),
       ('\xd2', 'EFGH-5678', 'Work-VM', 'linux');

-- Isolation and hidden columns, as user A ----------------------------------
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);

select is((select count(*)::int from public.machines), 0, 'A cannot see B''s machines');
select is((select count(*)::int from public.channels), 1, 'A sees only their own channels');
select throws_ok($$ select token_hash from public.machines $$, '42501', null, 'token_hash is hidden from clients');
select throws_ok($$ select * from public.device_codes $$, '42501', null, 'device_codes are not readable by clients');
select throws_ok($$ select * from public.channel_verifications $$, '42501', null,
                 'verification secrets are not readable by clients');
select throws_ok($$ select public.consume_device_code('\xd1', '\xaa', 'x') $$, '42501', null,
                 'clients cannot consume device codes');
select throws_ok($$ update public.orgs set status = 'active', seats = 99 $$, '42501', null,
                 'clients cannot change their own plan');
select throws_ok($$ update public.org_members set has_seat = true $$, '42501', null,
                 'clients cannot give themselves a seat');

-- Device-code login ---------------------------------------------------------
select is(public.approve_device_code('abcd-1234', '  Work MacBook  ') ->> 'machine_name', 'Work MacBook',
          'A approves the code with a custom name');
select is(public.approve_device_code('ABCD-1234', 'again') ->> 'message', 'invalid_or_expired_code',
          'an approved code cannot be approved twice');

reset role;
select is(public.consume_device_code('\xd1', '\xaa', 'pb_m_aaa') ->> 'status', 'approved', 'poll returns a machine');
select is(public.consume_device_code('\xd1', '\xab', 'pb_m_aab') ->> 'status', 'consumed', 'a code issues only one token');
select is(public.consume_device_code('\xd1', '\xaa', 'pb_m_aaa') ->> 'status', 'approved',
          'a poll whose reply was lost can be repeated with the same token');
select is(public.consume_device_code('\xd2', '\xac', 'pb_m_aac') ->> 'status', 'pending', 'unapproved code stays pending');
select is((select name from public.machines where token_hash = '\xaa'), 'Work MacBook', 'machine got the chosen name');

-- Events: the Worker's hot path ----------------------------------------------
select is(public.ingest_event('\xff', 'claude', 'finished', 'web', 's1', 'Fix login', 't1', 742) ->> 'status',
          'unauthorized', 'an unknown machine token is refused');
select is(public.ingest_event('\xaa', 'claude', 'finished', 'web', 's1', 'Fix login', 't0', 742) -> 'channels',
          '[]'::jsonb, 'with email alerts off, nothing is emailed');
update public.channels set disabled_at = null where address = 'a@example.com';  -- as set_email_alerts(true) does
select is(public.ingest_event('\xaa', 'claude', 'finished', 'web', 's1', 'Fix login', 't1', 742)
            -> 'channels' -> 0 ->> 'address', 'a@example.com', 'an event goes to the verified sign-in email');
select is(public.ingest_event('\xaa', 'claude', 'finished', 'web', 's1', 'Fix login', 't1', 742) ->> 'status',
          'deduped', 'the same session + turn is recorded once');
select is((select min_duration_s from public.rules where user_id = '00000000-0000-0000-0000-00000000000a'), 0,
          'a new user gets an alert for every finished turn, however short');
update public.rules set min_duration_s = 10 where user_id = '00000000-0000-0000-0000-00000000000a';
select is(public.ingest_event('\xaa', 'claude', 'finished', 'web', 's1', 'Fix login', 't2', 5) ->> 'status',
          'filtered', 'turns shorter than a minimum the user set are recorded but not sent');
update public.rules set min_duration_s = 0 where user_id = '00000000-0000-0000-0000-00000000000a';
select ok((select last_seen_at is not null from public.machines where token_hash = '\xaa'),
          'the machine''s last_seen_at is updated');

-- The Worker records events with the session they came from.
insert into public.events (user_id, machine_id, tool, type, project, session_id, session_label)
select user_id, id, 'claude', 'finished', 'web', 'a-sess', 'Fix login' from public.machines where token_hash = '\xaa';
insert into public.events (user_id, machine_id, tool, type, session_id, session_label)
values ('00000000-0000-0000-0000-00000000000b', '00000000-0000-0000-0000-0000000000b1', 'codex', 'finished',
        'b-sess', 'B secret');

-- Channels with a seat (Pro limits) ------------------------------------------
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select is((select count(*)::int from public.events where session_label = 'B secret'), 0,
          'A cannot see B''s events');

insert into public.channels (kind, address, name) values ('whatsapp', '+639171234567', 'My WhatsApp');
select is((select event_types from public.channels where kind = 'whatsapp'), '{needs_input,failed}'::text[],
          'WhatsApp defaults to the events that need attention');
insert into public.channels (kind, address, machine_id, name)
  values ('imessage', '+639171234567', (select id from public.machines limit 1), 'iMessage via Work MacBook');
select is((select count(*)::int from public.channels where verified_at is null), 2, 'new channels start unverified');

select throws_ok($$ insert into public.channels (kind, address, machine_id, name)
                    values ('imessage', '+15551234567', '00000000-0000-0000-0000-0000000000b1', 'x') $$,
                 'P0001', 'machine_not_found', 'cannot bind iMessage to someone else''s Mac');
select throws_ok($$ insert into public.channels (kind, address, name, verified_at)
                    values ('email', 'x@example.com', 'x', now()) $$,
                 '42501', null, 'clients cannot mark a channel verified');
select throws_ok($$ insert into public.channels (user_id, kind, address, name)
                    values ('00000000-0000-0000-0000-00000000000b', 'email', 'y@example.com', 'y') $$,
                 '42501', null, 'cannot add a channel for someone else');
select throws_ok($$ update public.channels set address = 'other@example.com' where kind = 'email' $$,
                 '42501', null, 'a channel''s address cannot be changed after verification');
select throws_ok($$ insert into public.channels (kind, address, name) values ('whatsapp', '0917', 'bad') $$,
                 '23514', null, 'WhatsApp numbers must be E.164');

-- Code verification (iMessage / WhatsApp) -----------------------------------
reset role;
select is(public.start_channel_verification((select id from public.channels where kind = 'imessage'),
            sha256(convert_to('482913', 'UTF8')), interval '10 minutes') ->> 'status', 'sent',
          'Worker stores a hashed code');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select is(public.confirm_channel_code((select id from public.channels where kind = 'imessage'), '000000'),
          '{"status": "wrong_code", "attempts_left": 4}'::jsonb, 'wrong code is counted');
select is(public.confirm_channel_code((select id from public.channels where kind = 'imessage'), ' 482913 ')
          ->> 'status', 'verified', 'right code verifies the channel');

-- Email link verification ---------------------------------------------------
insert into public.channels (kind, address, name) values ('email', 'work@example.com', 'Work email');
reset role;
select is(public.start_channel_verification((select id from public.channels where address = 'work@example.com'),
            '\xe1', interval '24 hours') ->> 'status', 'sent', 'Worker stores a hashed link token');
select is(public.confirm_channel_link('\xe1') ->> 'status', 'verified', 'opening the link verifies the email');
select is(public.confirm_channel_link('\xe1') ->> 'status', 'expired', 'a link works only once');

-- WhatsApp allowance ----------------------------------------------------------
insert into public.channel_usage (user_id, kind, period, count)
  values ('00000000-0000-0000-0000-00000000000a', 'whatsapp', date_trunc('month', now() at time zone 'utc')::date, 99);
select is(public.record_channel_usage('00000000-0000-0000-0000-00000000000a', 'whatsapp') ->> 'count', '100',
          'the 100th WhatsApp message of the month is allowed');
select is(public.record_channel_usage('00000000-0000-0000-0000-00000000000a', 'whatsapp') ->> 'allowed', 'false',
          'the 101st is refused');

-- App push channels (phase 2) -------------------------------------------------
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select ok((public.register_push_channel('ExponentPushToken[phone-a]', 'iPhone') ->> 'channel_id') is not null,
          'the signed-in app registers its push token');
select ok((select verified_at is not null from public.channels where address = 'ExponentPushToken[phone-a]'),
          'a registered push token is verified at once');
select is(public.register_push_channel('ExponentPushToken[phone-a]', 'My iPhone') ->> 'name', 'My iPhone',
          'registering again renames instead of duplicating');
select throws_ok($$ select public.register_push_channel('not-a-token', 'x') $$, 'P0001', 'invalid_push_token',
                 'only Expo push tokens are accepted');
reset role;
select ok(public.ingest_event('\xaa', 'claude', 'needs_input', 'web', 's9', null, 'n1', null) -> 'channels'
          @> '[{"kind": "expo", "address": "ExponentPushToken[phone-a]"}]', 'events go to the phone too');

-- The phone signs in to B's account: the token moves to B.
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000b","role":"authenticated"}', true);
select public.register_push_channel('ExponentPushToken[phone-a]', 'iPhone');
reset role;
select is((select user_id from public.channels where address = 'ExponentPushToken[phone-a]'),
          '00000000-0000-0000-0000-00000000000b'::uuid, 'a phone that switches accounts takes its token along');

-- Seat taken away: A is on Free ---------------------------------------------
update public.org_members set has_seat = false where user_id = '00000000-0000-0000-0000-00000000000a';
select is(public.record_channel_usage('00000000-0000-0000-0000-00000000000a', 'email') ->> 'allowed', 'true',
          'email has no monthly cap on Free');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select throws_ok($$ select public.approve_device_code('EFGH-5678', null) $$, 'P0001', 'machine_limit_reached',
                 'Free allows one computer');
update public.channels set disabled_at = now() where kind = 'whatsapp';
select throws_ok($$ insert into public.channels (kind, address, name) values ('whatsapp', '+639170000000', 'x') $$,
                 'P0001', 'channel_limit_reached', 'WhatsApp is Pro-only');

update public.machines set revoked_at = now();

-- Alert history: summary, archive, 7-day purge ------------------------------
reset role;
insert into public.machines (user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-00000000000a', 'A desktop', 'darwin', '\xa2', 'pb_m_aa2');
select is(public.ingest_event('\xa2', 'claude', 'needs_input', 'api', 'h1', 'Rate limits', 'h1', 60,
                              'Allow npm install?') ->> 'status', 'accepted', 'ingest takes a summary');
select is((select summary from public.events where session_id = 'h1'), 'Allow npm install?',
          'the summary is kept for the app');
insert into public.events (id, user_id, machine_id, tool, type, created_at, archived_at)
values ('00000000-0000-0000-0000-0000000000e1', '00000000-0000-0000-0000-00000000000b',
        '00000000-0000-0000-0000-0000000000b1', 'claude', 'finished', now() - interval '1 hour', null),
       ('00000000-0000-0000-0000-0000000000e2', '00000000-0000-0000-0000-00000000000b',
        '00000000-0000-0000-0000-0000000000b1', 'claude', 'finished', now() - interval '1 hour',
        now() - interval '8 days'),
       ('00000000-0000-0000-0000-0000000000e3', '00000000-0000-0000-0000-00000000000b',
        '00000000-0000-0000-0000-0000000000b1', 'claude', 'finished', now() - interval '1 hour',
        now() - interval '6 days');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
update public.events set archived_at = now() where session_id = 'h1';
select ok((select archived_at is not null from public.events where session_id = 'h1'), 'users archive their own alerts');
select throws_ok($$ update public.events set summary = 'x' where session_id = 'h1' $$, '42501', null,
                 'only archived_at is writable');
update public.events set archived_at = now() where id = '00000000-0000-0000-0000-0000000000e1';

reset role;
select ok((select archived_at is null from public.events where id = '00000000-0000-0000-0000-0000000000e1'),
          'nobody archives another user''s alerts');
select public.purge_old_events();
select ok(not exists(select 1 from public.events where id = '00000000-0000-0000-0000-0000000000e2'),
          'alerts archived over 7 days ago are deleted');
select ok(exists(select 1 from public.events where id = '00000000-0000-0000-0000-0000000000e3'),
          'recently archived alerts are kept');

-- Where sessions run, and alerts the user already handled ---------------------
select is(public.ingest_event('\xa2', 'claude', 'needs_input', 'api', 'r1', null, 'n1', null, null,
                              'iTerm', 'window 1, tab 2') ->> 'hold_s', '0', 'alerts go out at once by default');
select is((select app || ' / ' || tab from public.events where session_id = 'r1'), 'iTerm / window 1, tab 2',
          'the app and tab are stored');
select is(public.ingest_event('\xa2', 'claude', 'finished', 'api', 'r1', null, 't1', 120) ->> 'status', 'accepted',
          'a finished turn is still sent');
select ok((select resolved_at is not null from public.events where session_id = 'r1' and type = 'needs_input'),
          'finishing a turn resolves the session''s open needs_input alert');
select is(public.resolve_session('\xa2', 'claude', 'r1') ->> 'resolved', '1',
          'the user coming back resolves the rest');
select is(public.resolve_session('\xff', 'claude', 'r1') ->> 'status', 'unauthorized',
          'resolving needs a valid machine token');
select is(public.unresolved_events(array(select id from public.events where session_id in ('r1', 'h1')))::text,
          (select array_agg(id)::text from public.events where session_id = 'h1'),
          'only unresolved events are left to send');
set local role authenticated;
select throws_ok($$ select public.resolve_session('\xa2', 'claude', 'r1') $$, '42501', null,
                 'apps cannot resolve through the machine RPC');
reset role;

-- Signing in again from the same computer reuses its machine ------------------
-- B has a seat here, so the one-computer limit on Free doesn't get in the way.
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-00000000000b');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-00000000000b';
insert into public.device_codes (device_code_hash, user_code, hostname, platform, machine_key)
values ('\xe1', 'KEYB-0001', 'B-Mac', 'darwin', 'machine-key-of-b-mac'),
       ('\xe2', 'KEYB-0002', 'B-Mac', 'darwin', 'machine-key-of-b-mac');
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000b","role":"authenticated"}', true);
select public.approve_device_code('KEYB-0001', 'B Mac');
reset role;
select is(public.consume_device_code('\xe1', '\xe1', 'pb_m_e1') ->> 'status', 'approved', 'first sign-in makes a machine');
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000b","role":"authenticated"}', true);
select public.approve_device_code('KEYB-0002', 'B Mac renamed');
reset role;
select is(public.consume_device_code('\xe2', '\xe2', 'pb_m_e2') ->> 'machine_name', 'B Mac renamed',
          'second sign-in from the same computer');
select is((select count(*)::int from public.machines where machine_key = 'machine-key-of-b-mac'), 1,
          'the same computer keeps one machine');
select is((select name from public.machines where machine_key = 'machine-key-of-b-mac'), 'B Mac renamed',
          'and takes the new name');
select is((select count(*)::int from public.machines where token_hash = '\xe1'), 0, 'its old token stops working');

-- A name set in the app survives signing in again, unless a new one is given
update public.machines set hostname = 'B-Mac', name = 'Studio Mac' where machine_key = 'machine-key-of-b-mac';
insert into public.device_codes (device_code_hash, user_code, hostname, platform, machine_key)
values ('\xe3', 'KEYB-0003', 'B-Mac', 'darwin', 'machine-key-of-b-mac'),
       ('\xe4', 'KEYB-0004', 'Given-Name', 'darwin', 'machine-key-of-b-mac');
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000b","role":"authenticated"}', true);
select is(public.approve_device_code('KEYB-0003', null) ->> 'machine_name', 'Studio Mac', 'signing in again keeps the name');
select is(public.approve_device_code('KEYB-0004', null) ->> 'machine_name', 'Given-Name', 'login --name replaces it');
reset role;

-- Approve from the phone ------------------------------------------------------
insert into public.device_codes (device_code_hash, user_code, hostname, platform)
values ('\xf1', 'PUSH-0001', 'New-Mac', 'darwin'), ('\xf2', 'PUSH-0002', 'New-Mac', 'darwin'),
       ('\xf3', 'PUSH-0003', 'New-Mac', 'darwin'), ('\xf4', 'PUSH-0004', 'New-Mac', 'darwin');
select is(public.device_code_approvers('\xf1', '  B@Example.com '), array['ExponentPushToken[phone-a]'],
          'the account''s phones are asked, whatever the email''s case');
select is(public.device_code_approvers('\xf1', 'b@example.com'), '{}'::text[], 'each code asks once');
select is(public.device_code_approvers('\xf2', 'nobody@example.com'), '{}'::text[], 'an unknown email gets nothing');
select public.device_code_approvers('\xf2', 'b@example.com');
select public.device_code_approvers('\xf3', 'b@example.com');
select is(public.device_code_approvers('\xf4', 'b@example.com'), '{}'::text[], 'at most 3 asks per 10 minutes');
set local role authenticated;
select throws_ok($$ select public.device_code_approvers('\xf4', 'b@example.com') $$, '42501', null,
                 'clients cannot look up approvers');
reset role;
select is((select notified_user_id from public.device_codes where device_code_hash = '\xf1'),
          '00000000-0000-0000-0000-00000000000b'::uuid, 'the code records whom it asked');

-- Session links, and clearing resolved alerts from the phone -----------------
select is(public.ingest_event('\xa2', 'claude', 'needs_input', 'api', 'l1', null, 'n1', null, null, null, null,
                              'https://claude.ai/code/session_01AbC') ->> 'status', 'accepted', 'an alert takes a link');
select is((select link from public.events where session_id = 'l1'), 'https://claude.ai/code/session_01AbC',
          'the link is stored');
select is(public.ingest_event('\xa2', 'codex', 'finished', 'api', 'l3', null, 't1', 60, null, null, null,
                              'myviewer://s/l3?project=api') ->> 'status', 'accepted', 'an app''s own scheme is fine');
select throws_ok($$ select public.ingest_event('\xa2', 'claude', 'finished', 'api', 'l2', null, 't1', 60, null, null,
                                               null, 'javascript://%0aalert(1)') $$, '23514', null,
                 'script links are refused');
select throws_ok($$ select public.ingest_event('\xa2', 'claude', 'finished', 'api', 'l2', null, 't1', 60, null, null,
                                               null, 'JavaScript://%0aalert(1)') $$, '23514', null,
                 'in any case');
select throws_ok($$ select public.ingest_event('\xa2', 'claude', 'finished', 'api', 'l2', null, 't1', 60, null, null,
                                               null, 'https://x.example/"><script>') $$, '23514', null,
                 'and links that break out of an attribute');
select is(public.ingest_event('\xa2', 'claude', 'finished', 'api', 'l1', null, 't1', 60) -> 'resolved_ids',
          to_jsonb(array(select id from public.events where session_id = 'l1' and type = 'needs_input')),
          'a finished turn names the needs_input alerts it resolved');
select is(public.resolve_session('\xa2', 'claude', 'l1') -> 'resolved_ids',
          to_jsonb(array(select id from public.events where session_id = 'l1' and type = 'finished')),
          'resolving names the alerts it resolved');
select ok('ExponentPushToken[phone-a]' = any (public.push_addresses('00000000-0000-0000-0000-00000000000b')),
          'push_addresses lists the user''s phones');

-- Session notes: the user's own line on what a session is for ---------------
select is(public.ingest_event('\xa2', 'codex', 'finished', 'api', 'n1', 'add tests', 't1', 60) ->> 'session_note',
          null, 'no note until the user writes one');
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select is(public.set_session_note((select id from public.events where session_id = 'n1'),
                                  '  Stripe webhook   retries ') , 'Stripe webhook retries',
          'users note their own sessions, whitespace tidied');
select is((select session_note from public.events where session_id = 'n1'), 'Stripe webhook retries',
          'the session''s alerts show it');
select throws_ok($$ select * from public.session_notes $$, '42501', null, 'notes are read through events only');
select throws_ok($$ select public.set_session_note('00000000-0000-0000-0000-0000000000e3', 'mine now') $$, 'P0002',
                 null, 'nobody notes another user''s session');
select throws_ok($$ select public.set_session_note((select id from public.events where session_id = 'n1'),
                                                   repeat('x', 201)) $$, '22001', null, 'notes are capped at 200');
reset role;
select is(public.ingest_event('\xa2', 'codex', 'needs_input', 'api', 'n1', 'add tests', 'n2', null)
            ->> 'session_note', 'Stripe webhook retries', 'later alerts from the session carry the note');
select is(public.ingest_event('\xa2', 'claude', 'finished', 'api', 'n1', null, 't9', 60) ->> 'session_note', null,
          'the note belongs to one tool''s session');
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select public.set_session_note((select id from public.events where session_id = 'n1' and turn_id = 'n2'), '  ');
reset role;
select ok(not exists(select 1 from public.events where session_id = 'n1' and session_note is not null)
          and not exists(select 1 from public.session_notes where session_id = 'n1'),
          'an empty note clears it everywhere');

-- Email alerts on/off -------------------------------------------------------
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select throws_ok($$ select public.set_email_alerts(true) $$, 'P0001', 'email_needs_seat',
                 'email alerts need a seat');
reset role;
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-00000000000a';
update public.channels set opted_out_at = now()
  where user_id = '00000000-0000-0000-0000-00000000000a' and address = 'a@example.com';
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000a","role":"authenticated"}', true);
select is(public.set_email_alerts(true), true, 'A turns email alerts on');
select ok((select disabled_at is null and opted_out_at is null from public.channels where address = 'a@example.com'),
          'turning them on also undoes an unsubscribe');
select public.set_email_alerts(false);
select ok((select disabled_at is not null from public.channels where address = 'a@example.com'),
          'and off again');
select is((select disabled_at from public.channels where address = 'work@example.com'), null,
          'other email channels are left alone');
reset role;
set local role anon;
select throws_ok($$ select public.set_email_alerts(true) $$, '42501', null, 'anon cannot set email alerts');

-- Delete account ------------------------------------------------------------
reset role;
set local role anon;
select throws_ok($$ select public.delete_account() $$, '42501', null, 'anon cannot delete an account');
reset role;
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-00000000000b","role":"authenticated"}', true);
select lives_ok($$ select public.delete_account() $$, 'B deletes their own account');
reset role;
select ok(not exists(select 1 from auth.users where id = '00000000-0000-0000-0000-00000000000b')
          and not exists(select 1 from public.machines where user_id = '00000000-0000-0000-0000-00000000000b'),
          'deleting the account removes the user and their machines');
select ok(exists(select 1 from auth.users where id = '00000000-0000-0000-0000-00000000000a'), 'other users stay');

select * from finish();
rollback;
