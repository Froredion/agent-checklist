-- Remote prompts (migration 20261111000000, docs/PLAN.md §3a).
-- Run with: npx supabase test db
begin;
select plan(26);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000007a0', 'rp-a@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000007b0', 'rp-b@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000007a1', '00000000-0000-0000-0000-0000000007a0', 'A Mac', 'darwin', '\x07a1', 'pb_m_7a1'),
       ('00000000-0000-0000-0000-0000000007b1', '00000000-0000-0000-0000-0000000007b0', 'B PC', 'windows', '\x07b1', 'pb_m_7b1');

-- Off by default ---------------------------------------------------------------
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007a0","role":"authenticated"}', true);
select throws_ok($$ select public.send_remote_prompt('00000000-0000-0000-0000-0000000007a1', '/w/app', 'hi') $$,
                 '42501', 'remote prompts are off on this computer', 'a computer that never turned it on refuses prompts');
reset role;

-- The watcher turns it on --------------------------------------------------------
select is(public.claim_remote_prompts('\x07a1', array['/w/app', '/w/app', '/w/site']) ->> 'status', 'ok',
          'the watcher reports its folders');
select is((select remote_folders from public.machines where id = '00000000-0000-0000-0000-0000000007a1'),
          array['/w/app', '/w/site'], 'and they are stored once each');
select is(public.claim_remote_prompts('\xdead', array['/w/app']) ->> 'status', 'unauthorized',
          'an unknown token is refused');

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007a0","role":"authenticated"}', true);
select throws_ok($$ select public.send_remote_prompt('00000000-0000-0000-0000-0000000007a1', '/w/other', 'hi') $$,
                 '42501', 'that folder is not allowed on this computer', 'only listed folders');
select throws_ok($$ select public.send_remote_prompt('00000000-0000-0000-0000-0000000007a1', '/w/app', '   ') $$,
                 '22023', 'empty prompt', 'an empty prompt is refused');
select throws_ok($$ select public.send_remote_prompt('00000000-0000-0000-0000-0000000007b1', '/w/app', 'hi') $$,
                 'P0002', 'no such computer', 'another account''s computer is refused');
select lives_ok($$ select public.send_remote_prompt('00000000-0000-0000-0000-0000000007a1', '/w/app', 'Fix the tests') $$,
                'a listed folder on your own computer works');
select is((select count(*)::int from public.remote_prompts), 1, 'the sender sees the prompt');
select is((select remote_folders from public.machines where id = '00000000-0000-0000-0000-0000000007a1'),
          array['/w/app', '/w/site'], 'the app can see which folders a computer allows');
select throws_ok($$ update public.machines set remote_folders = array['/'] where id = '00000000-0000-0000-0000-0000000007a1' $$,
                 '42501', null, 'but only the computer can change them');
select throws_ok($$ insert into public.remote_prompts (user_id, machine_id, folder, prompt)
                    values ('00000000-0000-0000-0000-0000000007a0', '00000000-0000-0000-0000-0000000007a1', '/w/other', 'x') $$,
                 '42501', null, 'the app cannot insert around the checks');
select throws_ok($$ select public.claim_remote_prompts('\x07a1', array['/w/app']) $$, '42501', null,
                 'the app cannot claim prompts');
reset role;

set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000007b0","role":"authenticated"}', true);
select is((select count(*)::int from public.remote_prompts), 0, 'other accounts see none of it');
reset role;

-- The watcher picks it up ----------------------------------------------------------
select is(public.claim_remote_prompts('\x07b1', array['/b']) -> 'prompts', '[]'::jsonb, 'another computer gets nothing');
select is(public.claim_remote_prompts('\x07a1', array['/w/app', '/w/site']) -> 'prompts' -> 0 ->> 'prompt', 'Fix the tests',
          'the computer gets the prompt');
select is((select prompt from public.remote_prompts), null, 'and its text is wiped from the server');
select is(public.claim_remote_prompts('\x07a1', array['/w/app', '/w/site']) -> 'prompts', '[]'::jsonb,
          'a prompt is handed over once');

select is(public.report_remote_prompt('\x07a1', (select id from public.remote_prompts),
            'https://claude.ai/code/session_01abc', null) ->> 'status', 'ok', 'the computer reports the session');
select is((select link from public.remote_prompts), 'https://claude.ai/code/session_01abc', 'its link is kept');
select is(public.report_remote_prompt('\x07b1', (select id from public.remote_prompts), null, 'nope') ->> 'status',
          'not_found', 'another computer cannot report on it');
select is(public.report_remote_prompt('\x07a1', (select id from public.remote_prompts), 'javascript:alert(1)', null)
            -> 'status', '"ok"'::jsonb, 'a link that is not claude.ai ...');
select is((select link from public.remote_prompts), null, '... is not stored');

-- Late and off ----------------------------------------------------------------------
insert into public.remote_prompts (user_id, machine_id, folder, prompt, created_at)
values ('00000000-0000-0000-0000-0000000007a0', '00000000-0000-0000-0000-0000000007a1', '/w/app', 'old', now() - interval '11 minutes');
select is(public.claim_remote_prompts('\x07a1', array['/w/app']) -> 'prompts', '[]'::jsonb,
          'a prompt that waited over 10 minutes is not started');
select is((select error from public.remote_prompts where created_at < now() - interval '10 minutes'),
          'The computer didn''t pick it up in time.', 'and the app is told why');

select public.claim_remote_prompts('\x07a1', null);
select is((select remote_folders from public.machines where id = '00000000-0000-0000-0000-0000000007a1'), null,
          'turning it off on the computer clears its folders');

select * from finish();
rollback;
