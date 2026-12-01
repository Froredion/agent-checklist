-- Adding checklist items from the CLI (migration 20261126020000, docs/PLAN.md §3b).
begin;
select plan(22);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000c1a01', 'cli@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000c1a02', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000c1b01', '00000000-0000-0000-0000-0000000c1a01', 'Laptop', 'darwin', '\xc101', 'pb_m_c101'),
       ('00000000-0000-0000-0000-0000000c1b02', '00000000-0000-0000-0000-0000000c1a02', 'Other', 'darwin', '\xc102', 'pb_m_c102');
create function pg_temp.add(p_project text, p_title text, p_session text default null, p_move boolean default false)
returns jsonb language sql as $$
  select public.checklist_add_from_machine('\xc101', p_project, p_title, 'What it is.',
           case when p_session is null then null else 'claude' end, p_session, p_move)
$$;
create function pg_temp.item_of(p_session text) returns uuid language sql as $$
  select item_id from public.checklist_sessions
  where machine_id = '00000000-0000-0000-0000-0000000c1b01' and tool = 'claude' and session_id = p_session
$$;

select is(public.checklist_add_from_machine('\xffff', 'web', 'X') ->> 'status', 'unauthorized', 'only a known computer');
select is(pg_temp.add('web', '   ') ->> 'status', 'invalid_title', 'a title is needed');

-- An item alone.
select is(pg_temp.add('web', 'Dark  mode') ->> 'created', 'true', 'adds an item');
select is((select title || '|' || description from public.checklist_items
           where user_id = '00000000-0000-0000-0000-0000000c1a01'), 'Dark mode|What it is.',
          'with the title tidied and the description');
select is(pg_temp.add('web', 'dark mode') ->> 'created', 'false', 'the same title in the project is reused');
select is(pg_temp.add('api', 'Dark mode') ->> 'created', 'true', 'another project gets its own');

-- A session the server never heard of is filed under it.
select is(pg_temp.add('web', 'Billing page', 's1') ->> 'session', 'filed', 'a new session is put on it');
select is(pg_temp.item_of('s1'), (select id from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000c1a01' and title = 'Billing page'),
          'and is on that item');
select is(pg_temp.add('web', 'Billing page', 's1') ->> 'session', 'already', 'adding it again changes nothing');

-- A session the AI skipped, alerting with its own project: filed there whatever project was given.
select public.ingest_event('\xc101', 'claude', 'finished', 'mobile', 's2', 'Fix login', 't1', 60, 'Fixed it');
select public.checklist_claim((select id from public.events where session_id = 's2' and machine_id = '00000000-0000-0000-0000-0000000c1b01'));
select public.checklist_file_from_machine('\xc101', 'claude', 's2', null, null, null, true);
select is(pg_temp.add('wrong-folder', 'Login fix', 's2') ->> 'project', 'mobile', 'a known session keeps its project');
select is((select skipped_at from public.checklist_sessions where session_id = 's2' and machine_id = '00000000-0000-0000-0000-0000000c1b01'), null, 'and is no longer skipped');
select isnt(pg_temp.item_of('s2'), null, 'and is on the item');

-- A session already on another item stays unless moved.
select is(pg_temp.add('web', 'Invoices', 's1') ->> 'session', 'elsewhere', 'a session on another item stays there');
select is(pg_temp.add('web', 'Invoices', 's1') ->> 'session_item_title', 'Billing page', 'and says which');
select is(pg_temp.item_of('s1'), (select id from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000c1a01' and title = 'Billing page'), 'not moved');
select is(pg_temp.add('web', 'Invoices', 's1', true) ->> 'session', 'moved', 'with move it moves');
select is(pg_temp.item_of('s1'), (select id from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000c1a01' and title = 'Invoices'), 'to the new item');
select is((select count(*)::int from public.checklist_session_history where session_id = 's1' and machine_id = '00000000-0000-0000-0000-0000000c1b01'), 1,
          'the item it left keeps its stretch');

-- Listing.
select is(jsonb_array_length(public.checklist_list_from_machine('\xc101') -> 'items'), 5, 'every open item');
select is(jsonb_array_length(public.checklist_list_from_machine('\xc101', 'web') -> 'items'), 3, 'or one project''s');
select is(jsonb_array_length(public.checklist_list_from_machine('\xc102') -> 'items'), 0, 'never another account''s');

-- No flooding.
insert into public.checklist_items (user_id, project, title)
  select '00000000-0000-0000-0000-0000000c1a01', 'web', 'Filler ' || g from generate_series(1, 60) g;
select is(pg_temp.add('web', 'One more') ->> 'status', 'too_many', 'at most 60 new items an hour');

select * from finish();
rollback;
