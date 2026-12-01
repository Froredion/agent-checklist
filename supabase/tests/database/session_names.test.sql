-- Session names: the computer's AI renames a session's alerts (migration 20261124010000, docs/PLAN.md §3c).
-- Run with: npx supabase test db
begin;
select plan(8);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000000e1', 'names@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000000e3', '00000000-0000-0000-0000-0000000000e1', 'Names laptop', 'darwin',
        '\xe3', 'pb_m_eee'),
       ('00000000-0000-0000-0000-0000000000e4', '00000000-0000-0000-0000-0000000000e1', 'Names desktop', 'darwin',
        '\xe4', 'pb_m_ee4');

select public.ingest_event('\xe3', 'claude', 'finished', 'web', 'n1', 'Users/me/.config/x.json <<…', 't1', 60);
select public.ingest_event('\xe3', 'claude', 'finished', 'web', 'n1', 'Users/me/.config/x.json <<…', 't2', 60);
select public.ingest_event('\xe4', 'claude', 'finished', 'web', 'n1', 'Other computer', 't1', 60);
select public.ingest_event('\xe3', 'codex', 'finished', 'web', 'n1', 'Codex thread', 't1', 60);

select is(public.rename_session_from_machine('\xff', 'claude', 'n1', 'Play key setup') ->> 'status', 'unauthorized',
          'an unknown token renames nothing');
select is((public.rename_session_from_machine('\xe3', 'claude', 'n1', '  Play   key setup ') ->> 'renamed')::int, 2,
          'the session''s alerts are renamed');
select is((select array_agg(distinct session_label) from public.events
            where machine_id = '00000000-0000-0000-0000-0000000000e3' and tool = 'claude'), '{"Play key setup"}',
          'tidied to one line');
select is((select session_label from public.events where machine_id = '00000000-0000-0000-0000-0000000000e4'),
          'Other computer', 'the same session id on another computer is left alone');
select is((select session_label from public.events where tool = 'codex' and session_id = 'n1'), 'Codex thread',
          'and so is another tool''s');
select is((public.rename_session_from_machine('\xe3', 'claude', 'n1', 'Play key setup') ->> 'renamed')::int, 0,
          'the same name again changes nothing');
select is(char_length(public.rename_session_from_machine('\xe3', 'claude', 'n1', repeat('a', 200)) ->> 'status'), 2,
          'a long name is accepted');
select is((select max(char_length(session_label)) from public.events where session_id = 'n1' and tool = 'claude'
             and machine_id = '00000000-0000-0000-0000-0000000000e3'), 60, 'and cut to 60 characters');

select * from finish();
rollback;
