-- Daily and monthly caps on alert emails (migration 20261105050000, docs/PLAN.md §4.1).
-- Run with: npx supabase test db
begin;
select plan(10);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000e1', 'cap@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000e2', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000e3', '00000000-0000-0000-0000-0000000000e1', 'Cap laptop', 'darwin',
        '\xe3', 'pb_m_eee');
insert into public.events (id, user_id, machine_id, tool, type, project)
values ('00000000-0000-0000-0000-0000000000e4', '00000000-0000-0000-0000-0000000000e1',
        '00000000-0000-0000-0000-0000000000e3', 'claude', 'finished', 'web');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000e1","role":"authenticated"}', true);
select throws_ok($$ select public.claim_emails('00000000-0000-0000-0000-0000000000e4', 1) $$, '42501', null,
                 'only the Worker claims emails, not a signed-in user');
reset role;
set local role service_role;

select is(public.claim_emails('00000000-0000-0000-0000-0000000000e4', 2), '{"allowed": 2, "capped": null}',
          'under the caps, every address gets the email');
select is(public.claim_emails('00000000-0000-0000-0000-0000000000e4', 0) ->> 'allowed', '0', 'zero asks for nothing');
select is(public.claim_emails('00000000-0000-0000-0000-000000000000', 1) ->> 'allowed', '0', 'an unknown alert gets none');

update public.channel_usage set count = 198 where kind = 'email_day';
select is(public.claim_emails('00000000-0000-0000-0000-0000000000e4', 5), '{"allowed": 2, "capped": "day"}',
          'near the daily cap, only what fits goes out, and it says the day is used up');
select is(public.claim_emails('00000000-0000-0000-0000-0000000000e4', 1), '{"allowed": 0, "capped": null}',
          'then nothing more today');

-- A new day: yesterday's row goes, and the month carries on.
update public.channel_usage set period = period - 1 where kind = 'email_day';
update public.channel_usage set count = 1999 where kind = 'email';
select is(public.claim_emails('00000000-0000-0000-0000-0000000000e4', 3), '{"allowed": 1, "capped": "month"}',
          'the monthly cap holds across days');
select is((select count(*)::int from public.channel_usage where kind = 'email_day'), 1, 'only today''s day row is kept');
select is(public.claim_emails('00000000-0000-0000-0000-0000000000e4', 1) ->> 'allowed', '0', 'and the month is done');
select is((select count(*)::int from public.channel_usage where user_id = '00000000-0000-0000-0000-0000000000e2'), 0,
          'other users are untouched');

select * from finish();
rollback;
