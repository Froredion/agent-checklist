-- A computer shows the alerts of the account's other computers (migration 20261121000000, docs/PLAN.md §4.4).
-- Run with: npx supabase test db
begin;
select plan(19);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000a1', 'elsewhere@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000a2', 'stranger@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000000a3', 'free@example.com', 'authenticated', 'authenticated');
-- A seat, so two computers are allowed (Free has one).
update public.orgs set status = 'comped', seats = 1
  where id = (select org_id from public.org_members where user_id = '00000000-0000-0000-0000-0000000000a1');
update public.org_members set has_seat = true where user_id = '00000000-0000-0000-0000-0000000000a1';
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000b1', '00000000-0000-0000-0000-0000000000a1', 'Laptop', 'darwin', '\xb1', 'pb_m_b1'),
       ('00000000-0000-0000-0000-0000000000b2', '00000000-0000-0000-0000-0000000000a1', 'Mini', 'darwin', '\xb2', 'pb_m_b2'),
       ('00000000-0000-0000-0000-0000000000b3', '00000000-0000-0000-0000-0000000000a2', 'Stranger', 'darwin', '\xb3', 'pb_m_b3'),
       ('00000000-0000-0000-0000-0000000000b4', '00000000-0000-0000-0000-0000000000a3', 'Free one', 'darwin', '\xb4', 'pb_m_b4'),
       ('00000000-0000-0000-0000-0000000000b5', '00000000-0000-0000-0000-0000000000a3', 'Free two', 'darwin', '\xb5', 'pb_m_b5');

-- The laptop asks; `since` an hour ago unless said otherwise.
create function pg_temp.ask(p_hash bytea, p_shown uuid[] default '{}', p_since timestamptz default now() - interval '1 hour')
returns jsonb language sql as $$ select public.alerts_elsewhere(p_hash, p_since, p_shown) $$;
create function pg_temp.sessions(p_answer jsonb) returns text language sql as $$
  select coalesce(string_agg(e.session_id, ',' order by e.session_id), '')
  from jsonb_array_elements(p_answer -> 'alerts') a join public.events e on e.id = (a ->> 'id')::uuid
$$;

select is(pg_temp.ask('\xff') ->> 'status', 'unauthorized', 'an unknown token gets nothing');
select is((pg_temp.ask('\xb1') ->> 'poll_s')::int, 15, 'with another computer, ask often');
select is((pg_temp.ask('\xb3') ->> 'poll_s')::int, 600, 'with none, rarely');

select is(public.ingest_event('\xb2', 'claude', 'finished', 'web', 's1', 'Fix the tests', 't1', 60, 'All green', 'iTerm', null,
                              'https://claude.ai/code/session_01abc') ->> 'status', 'accepted', 'the mini finishes a turn');
select is(public.ingest_event('\xb1', 'claude', 'finished', 'web', 'own', null, 't1', 60) ->> 'status', 'accepted', 'so does the laptop');
select is(public.ingest_event('\xb3', 'claude', 'finished', 'web', 'theirs', null, 't1', 60) ->> 'status', 'accepted', 'and a stranger''s');

select is(pg_temp.sessions(pg_temp.ask('\xb1')), 's1', 'the laptop hears of the mini''s alert only');
select is((pg_temp.ask('\xb1') -> 'alerts' -> 0) - 'id' - 'created_s',
          '{"type": "finished", "tool": "claude", "machine": "Mini", "project": "web", "session_label": "Fix the tests",
            "session_note": null, "summary": "All green", "duration_s": 60, "app": "iTerm",
            "link": "https://claude.ai/code/session_01abc"}'::jsonb, 'with what a notification says');
select is(pg_temp.sessions(pg_temp.ask('\xb2')), 'own', 'and the mini of the laptop''s');
select is(pg_temp.ask('\xb1', '{}', null) -> 'alerts', '[]', 'the first time there is only a cursor: no backlog');
select ok((pg_temp.ask('\xb1', '{}', null) ->> 'cursor')::timestamptz between now() - interval '10 seconds' and now(),
          'the cursor is just behind now');
select is(pg_temp.ask('\xb1', '{}', now() + interval '1 second') -> 'alerts', '[]', 'nothing older than the cursor');

-- What goes away ---------------------------------------------------------------
create function pg_temp.id(p_session text) returns uuid language sql as $$
  select id from public.events where session_id = p_session
$$;
select is(pg_temp.ask('\xb1', array[pg_temp.id('s1')]) -> 'gone', '[]', 'an open alert stays');
-- In any order: the ids come back as the server finds them.
select is((select jsonb_agg(g order by g) from jsonb_array_elements_text(
             pg_temp.ask('\xb1', array[pg_temp.id('theirs'), '00000000-0000-0000-0000-00000000dead']) -> 'gone') g),
          (select jsonb_agg(g order by g) from unnest(array[pg_temp.id('theirs')::text,
                                                            '00000000-0000-0000-0000-00000000dead']) g),
          'someone else''s or an unknown one goes');
update public.events set archived_at = now() where session_id = 's1';
select is((pg_temp.ask('\xb1', array[pg_temp.id('s1')])) - 'cursor',
          jsonb_build_object('status', 'ok', 'alerts', '[]'::jsonb, 'gone', jsonb_build_array(pg_temp.id('s1')), 'poll_s', 15),
          'an archived one goes, and is no longer new');

-- Only what was sent -----------------------------------------------------------
update public.rules set event_types = '{needs_input,failed}', muted_projects = '{quiet}'
  where user_id = '00000000-0000-0000-0000-0000000000a1';
select public.ingest_event('\xb2', 'claude', 'finished', 'web', 'f1', null, 't1', 60);
select public.ingest_event('\xb2', 'claude', 'needs_input', 'quiet', 'q1', null, 't1', null);
select public.ingest_event('\xb2', 'claude', 'needs_input', 'web', 'n1', null, 't1', null);
select public.ingest_event('\xb2', 'cmd', 'finished', null, 'c1', null, 't1', 5);
select is(pg_temp.sessions(pg_temp.ask('\xb1')), 'c1,n1',
          'not "finished" when that is off, nor a muted project; a command still is');
select public.ingest_event('\xb2', 'claude', 'finished', 'web', 'n1', null, 't2', 60);
select is(pg_temp.sessions(pg_temp.ask('\xb1')), 'c1', 'an alert the session moved on from is no longer open');

-- Free: two computers from before the limit, then the month's alerts run out.
select is(public.ingest_event('\xb5', 'claude', 'finished', 'web', 'free1', null, 't1', 60) ->> 'status', 'accepted', 'a free alert');
insert into public.channel_usage (user_id, kind, period, count)
  values ('00000000-0000-0000-0000-0000000000a3', 'free_alerts', date_trunc('month', now() at time zone 'utc')::date, 1000)
  on conflict (user_id, kind, period) do update set count = 1000;
select is(pg_temp.ask('\xb4') -> 'alerts', '[]', 'with the month''s free alerts used up, nothing shows');

select * from finish();
rollback;
