-- Fixes from the security review of 2026-11-20 (migration 20261120000000, docs/PLAN.md §5, §3a).
-- Run with: npx supabase test db
begin;
select plan(17);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000008a0', 'sa-a@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000008b0', 'sa-b@example.com', 'authenticated', 'authenticated');
insert into public.device_codes (device_code_hash, user_code, hostname, platform, requested_from, created_at)
values ('\x08c1', 'SAFE-0001', 'Studio Mac', 'darwin', 'Manila, PH', now() - interval '90 seconds'),
       ('\x08c2', 'SAFE-0002', null, 'windows', null, now());

-- Who is asking -------------------------------------------------------------------
set local role anon;
select throws_ok($$ select public.device_code_info('SAFE-0001') $$, '42501', null, 'signed out, nothing is told');
reset role;
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000008a0","role":"authenticated"}', true);
select is(public.device_code_info(' safe-0001 ') - 'age_s',
          '{"hostname":"Studio Mac","platform":"darwin","requested_from":"Manila, PH"}'::jsonb,
          'a waiting code says which computer asked and from where');
select cmp_ok((public.device_code_info('SAFE-0001') ->> 'age_s')::int, '>=', 90, 'and how long ago');
select is(public.device_code_info('SAFE-0002') ->> 'hostname', null, 'a computer that gave no name has none');
select is(public.device_code_info('NOPE-0000'), null, 'a code nobody is waiting on says nothing');
select throws_ok($$ select * from public.approval_failures $$, '42501', null, 'clients cannot read the count');
select throws_ok($$ select public.note_approval_failure('00000000-0000-0000-0000-0000000008a0') $$, '42501', null,
                 'or add to it');
reset role;
select is((select count(*)::int from public.approval_failures
            where user_id = '00000000-0000-0000-0000-0000000008a0'), 1, 'that wrong code was counted');

-- Ten wrong codes lock approvals for that account ------------------------------------
set local role authenticated;
select is(public.approve_device_code('NOPE-0001', null) ->> 'message', 'invalid_or_expired_code',
          'a wrong code answers the error clients already know');
select is(current_setting('response.status', true), '400', 'with the status PostgREST sends for it');
select public.approve_device_code('NOPE-0002', null) from generate_series(1, 8);
select throws_ok($$ select public.approve_device_code('SAFE-0001', null) $$, 'P0001', 'too_many_attempts',
                 'after ten, even the right code waits');
select throws_ok($$ select public.device_code_info('SAFE-0001') $$, 'P0001', 'too_many_attempts',
                 'and so does looking one up');
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000008b0","role":"authenticated"}', true);
select is(public.approve_device_code('SAFE-0001', null) ->> 'machine_name', 'Studio Mac',
          'another account is not held back by it');
reset role;
update public.approval_failures set created_at = now() - interval '11 minutes'
  where user_id = '00000000-0000-0000-0000-0000000008a0';
set local role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000008a0","role":"authenticated"}', true);
select is(public.device_code_info('SAFE-0002') ->> 'platform', 'windows', 'ten minutes later it works again');

-- Remote prompts ------------------------------------------------------------------
select throws_ok($$ insert into public.remote_prompts (user_id, machine_id, folder, prompt)
                    values ('00000000-0000-0000-0000-0000000008a0', gen_random_uuid(), '/w', 'x') $$, '42501', null,
                 'clients cannot write prompts directly');
reset role;
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix, remote_folders)
values ('00000000-0000-0000-0000-0000000008a1', '00000000-0000-0000-0000-0000000008a0', 'A Mac', 'darwin', '\x08a1',
        'pb_m_8a1', array['/w/app', '/w/old']);
insert into public.remote_prompts (id, user_id, machine_id, folder, prompt)
values ('00000000-0000-0000-0000-0000000008d1', '00000000-0000-0000-0000-0000000008a0',
        '00000000-0000-0000-0000-0000000008a1', '/w/old', 'in the old folder'),
       ('00000000-0000-0000-0000-0000000008d2', '00000000-0000-0000-0000-0000000008a0',
        '00000000-0000-0000-0000-0000000008a1', '/w/app', 'in the app folder');
select is(jsonb_path_query_array(public.claim_remote_prompts('\x08a1', array['/w/app']), '$.prompts[*].folder'),
          '["/w/app"]'::jsonb, 'a prompt for a folder no longer allowed is not handed over');
select is((select error from public.remote_prompts where id = '00000000-0000-0000-0000-0000000008d1'),
          'That folder isn''t allowed on the computer any more.', 'and the app is told why');

select * from finish();
rollback;
