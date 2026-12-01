-- Combining checklist items (migration 20261123010000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(12);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000c2a01', 'merge@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000c2a02', 'someone@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000c2b01', '00000000-0000-0000-0000-0000000c2a01', 'Laptop', 'darwin', '\xc201', 'pb_m_c201'),
       ('00000000-0000-0000-0000-0000000c2b02', '00000000-0000-0000-0000-0000000c2a02', 'Theirs', 'linux', '\xc202', 'pb_m_c202');

-- Items and one session each, made directly: a1 oldest.
insert into public.checklist_items (id, user_id, project, title, created_at, active_at, checked_at) values
  ('00000000-0000-0000-0000-0000000c2c01', '00000000-0000-0000-0000-0000000c2a01', 'web', 'Fix login redirect', now() - interval '3 hours', now() - interval '3 hours', null),
  ('00000000-0000-0000-0000-0000000c2c02', '00000000-0000-0000-0000-0000000c2a01', 'web', 'Login loop on Safari', now() - interval '2 hours', now() - interval '10 minutes', null),
  ('00000000-0000-0000-0000-0000000c2c03', '00000000-0000-0000-0000-0000000c2a01', 'web', 'Login redirect tests', now() - interval '1 hour', now() - interval '1 hour', null),
  ('00000000-0000-0000-0000-0000000c2c04', '00000000-0000-0000-0000-0000000c2a01', 'web', 'Login (done)', now() - interval '4 hours', now() - interval '4 hours', now()),
  ('00000000-0000-0000-0000-0000000c2c05', '00000000-0000-0000-0000-0000000c2a01', 'api', 'Login API', now() - interval '5 hours', now() - interval '5 hours', null),
  ('00000000-0000-0000-0000-0000000c2c06', '00000000-0000-0000-0000-0000000c2a02', 'web', 'Their login', now() - interval '6 hours', now() - interval '6 hours', null);
insert into public.checklist_sessions (machine_id, tool, session_id, user_id, item_id, project, label)
select '00000000-0000-0000-0000-0000000c2b01', 'claude', 's' || right(id::text, 2), '00000000-0000-0000-0000-0000000c2a01', id, project, title
  from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000c2a01';

create function pg_temp.merge(p_hash bytea, p_ids text[], p_title text default null) returns jsonb language sql as $$
  select public.checklist_merge_from_machine(p_hash, 'claude', 's01',
    jsonb_build_array(jsonb_build_object('ids', to_jsonb(p_ids), 'title', p_title)))
$$;
create function pg_temp.item_of(p_session text) returns uuid language sql as $$
  select item_id from public.checklist_sessions where session_id = p_session
$$;

select is(pg_temp.merge('\xffff', array['00000000-0000-0000-0000-0000000c2c01', '00000000-0000-0000-0000-0000000c2c02']) ->> 'status',
          'unauthorized', 'an unknown token merges nothing');
select is(pg_temp.merge('\xc202', array['00000000-0000-0000-0000-0000000c2c01', '00000000-0000-0000-0000-0000000c2c02']) ->> 'status',
          'unknown_session', 'another account''s computer merges nothing');
select is((public.checklist_merge_from_machine('\xc201', 'claude', 's01', '[{"ids": ["not-a-uuid", "x"]}, {"ids": "nope"}, 3]') ->> 'status'),
          'ok', 'junk is skipped');
select is((public.checklist_merge_from_machine('\xc201', 'claude', 'nope', '[]') ->> 'status'), 'unknown_session',
          'only for a session of this computer');

select is((pg_temp.merge('\xc201', array['00000000-0000-0000-0000-0000000c2c03', '00000000-0000-0000-0000-0000000c2c02',
          '00000000-0000-0000-0000-0000000c2c01', '00000000-0000-0000-0000-0000000c2c04', '00000000-0000-0000-0000-0000000c2c05',
          '00000000-0000-0000-0000-0000000c2c06'], 'Login redirect loop') ->> 'merged')::int, 2,
          'the two other open items of the project are merged');
select is(pg_temp.item_of('s01'), '00000000-0000-0000-0000-0000000c2c01'::uuid, 'into the oldest');
select is(array[pg_temp.item_of('s02'), pg_temp.item_of('s03')],
          array['00000000-0000-0000-0000-0000000c2c01'::uuid, '00000000-0000-0000-0000-0000000c2c01'::uuid],
          'their sessions move with them');
select is((select title from public.checklist_items where id = '00000000-0000-0000-0000-0000000c2c01'), 'Login redirect loop',
          'it takes the AI''s title for the whole');
select ok((select active_at > now() - interval '11 minutes' from public.checklist_items
           where id = '00000000-0000-0000-0000-0000000c2c01'), 'and the latest activity of the ones it took in');
select is((select count(*)::int from public.checklist_items where id in ('00000000-0000-0000-0000-0000000c2c02', '00000000-0000-0000-0000-0000000c2c03')),
          0, 'the merged ones are gone');
select is((select count(*)::int from public.checklist_items where id in ('00000000-0000-0000-0000-0000000c2c04',
          '00000000-0000-0000-0000-0000000c2c05', '00000000-0000-0000-0000-0000000c2c06')), 3,
          'a checked item, another project''s and another account''s are left alone');
select is((pg_temp.merge('\xc201', array['00000000-0000-0000-0000-0000000c2c01']) ->> 'merged')::int, 0,
          'a group of one merges nothing');

select * from finish();
rollback;
