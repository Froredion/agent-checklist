-- The person's own note on a checklist item (migration 20261124030000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(16);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000f1a01', 'note@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000f1a02', 'note-other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000f1b01', '00000000-0000-0000-0000-0000000f1a01', 'Laptop', 'darwin', '\xf101', 'pb_m_f101');

insert into public.checklist_items (id, user_id, project, title, created_at, active_at) values
  ('00000000-0000-0000-0000-0000000f1c01', '00000000-0000-0000-0000-0000000f1a01', 'web', 'Seat checkout', now() - interval '3 hours', now() - interval '3 hours'),
  ('00000000-0000-0000-0000-0000000f1c02', '00000000-0000-0000-0000-0000000f1a01', 'web', 'Checkout page', now() - interval '2 hours', now() - interval '2 hours'),
  ('00000000-0000-0000-0000-0000000f1c03', '00000000-0000-0000-0000-0000000f1a01', 'web', 'Stripe seats', now() - interval '1 hour', now() - interval '1 hour');
insert into public.checklist_sessions (machine_id, tool, session_id, user_id, item_id, project, label)
values ('00000000-0000-0000-0000-0000000f1b01', 'claude', 's1', '00000000-0000-0000-0000-0000000f1a01',
        '00000000-0000-0000-0000-0000000f1c01', 'web', 'Seat checkout');

create function pg_temp.as_user(p_user text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated')::text, true);
$$;
create function pg_temp.note(p_id text) returns text language sql as $$
  select note from public.checklist_items where id = p_id::uuid
$$;

-- Only the person, signed in, and only on their own items.
select throws_ok($$ select public.set_checklist_item_note('00000000-0000-0000-0000-0000000f1c01', 'x') $$, '42501',
                 'not signed in', 'a note needs a signed-in person');
select pg_temp.as_user('00000000-0000-0000-0000-0000000f1a02');
select throws_ok($$ select public.set_checklist_item_note('00000000-0000-0000-0000-0000000f1c01', 'x') $$, 'P0002',
                 'item not found', 'nobody else can write one');
select is(pg_temp.note('00000000-0000-0000-0000-0000000f1c01'), null, 'and it stays empty');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f1a01');
select is(public.set_checklist_item_note('00000000-0000-0000-0000-0000000f1c01', E'\n  Wait for Stripe''s reply.  \r\n\nThen test on Windows.\t\n\n'),
          E'Wait for Stripe''s reply.\n\nThen test on Windows.', 'line breaks kept, the edges and trailing spaces tidied');
select is(pg_temp.note('00000000-0000-0000-0000-0000000f1c01'), E'Wait for Stripe''s reply.\n\nThen test on Windows.', 'stored');
select throws_ok(format('select public.set_checklist_item_note(%L, %L)', '00000000-0000-0000-0000-0000000f1c02', repeat('a', 1001)),
                 '22001', 'notes are at most 1,000 characters', 'at most 1,000 characters');
select is(public.set_checklist_item_note('00000000-0000-0000-0000-0000000f1c02', '   '), null, 'an empty note clears it');

-- The app, the sorting job and the review job see it.
select is((select x ->> 'note' from jsonb_array_elements(public.my_checklist()) x where x ->> 'title' = 'Seat checkout'),
          E'Wait for Stripe''s reply.\n\nThen test on Windows.', 'my_checklist has it');
select is((select x ->> 'note' from jsonb_array_elements(public.checklist_open_items('00000000-0000-0000-0000-0000000f1a01', 'web')) x
           where x ->> 'title' = 'Seat checkout'),
          E'Wait for Stripe''s reply.\n\nThen test on Windows.', 'a sorting job offers it to the AI');
select ok((select not (x ? 'note') from jsonb_array_elements(public.checklist_open_items('00000000-0000-0000-0000-0000000f1a01', 'web')) x
           where x ->> 'title' = 'Checkout page'), 'and leaves it out when there is none');
select set_config('request.jwt.claims', '', true);
select is(public.checklist_claim((public.ingest_event('\xf101', 'claude', 'finished', 'web', 's1', 'Seat checkout', 't1', 60)
                                  ->> 'event_id')::uuid, true) -> 'item' ->> 'note',
          E'Wait for Stripe''s reply.\n\nThen test on Windows.', 'a review job carries it');

-- Merging keeps every note, the kept (oldest) item's first, each once.
select pg_temp.as_user('00000000-0000-0000-0000-0000000f1a01');
select public.set_checklist_item_note('00000000-0000-0000-0000-0000000f1c02', 'Copy from the pricing page.');
select public.set_checklist_item_note('00000000-0000-0000-0000-0000000f1c03', 'Copy from the pricing page.');
select set_config('request.jwt.claims', '', true);
select is(public.checklist_merge_from_machine('\xf101', 'claude', 's1', jsonb_build_array(jsonb_build_object('ids', jsonb_build_array(
            '00000000-0000-0000-0000-0000000f1c01', '00000000-0000-0000-0000-0000000f1c02', '00000000-0000-0000-0000-0000000f1c03'))))
          ->> 'merged', '2', 'three items merge into one');
select is(pg_temp.note('00000000-0000-0000-0000-0000000f1c01'),
          E'Wait for Stripe''s reply.\n\nThen test on Windows.\n\nCopy from the pricing page.', 'with both notes, each once');

-- The AI never writes it: the computer's own answers leave it alone.
select public.checklist_suggest_from_machine('\xf101', 'claude', 's1', true, 'Done.');
select is(pg_temp.note('00000000-0000-0000-0000-0000000f1c01'),
          E'Wait for Stripe''s reply.\n\nThen test on Windows.\n\nCopy from the pricing page.', 'a suggestion leaves the note');

-- No direct access from the app.
set local role authenticated;
select pg_temp.as_user('00000000-0000-0000-0000-0000000f1a01');
select throws_ok($$ update public.checklist_items set note = 'x' $$, '42501', null, 'the table itself stays closed');
reset role;
select is(pg_temp.note('00000000-0000-0000-0000-0000000f1c01'),
          E'Wait for Stripe''s reply.\n\nThen test on Windows.\n\nCopy from the pricing page.', 'unchanged');

select * from finish();
rollback;
