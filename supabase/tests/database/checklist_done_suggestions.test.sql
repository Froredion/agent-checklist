-- The AI suggests an item looks done; only the person checks it off (migration 20261124020000, docs/PLAN.md §3b).
begin;
select plan(18);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000a3a01', 'done@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000a3a02', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000a3b01', '00000000-0000-0000-0000-0000000a3a01', 'Laptop', 'darwin', '\xa301', 'pb_m_a301'),
       ('00000000-0000-0000-0000-0000000a3b02', '00000000-0000-0000-0000-0000000a3a02', 'Other', 'darwin', '\xa302', 'pb_m_a302');
create function pg_temp.send(p_hash bytea, p_session text, p_turn text, p_type text default 'finished') returns uuid
language sql as $$
  select (public.ingest_event(p_hash, 'claude', p_type, 'web', p_session, 'Seat checkout', p_turn, 60, 'Did ' || p_turn)
          ->> 'event_id')::uuid
$$;
create function pg_temp.item() returns public.checklist_items language sql as $$
  select * from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000a3a01'
$$;

select public.checklist_claim(pg_temp.send('\xa301', 's', 't1'), true);
select public.checklist_file_from_machine('\xa301', 'claude', 's', null, 'Seat checkout');

-- The sort's answer says it looks done.
select is(public.checklist_suggest_from_machine('\xa301', 'claude', 's', true, E'  Checkout works\nand tests pass. ') ->> 'suggested',
          'true', 'the computer suggests the item looks done');
select is((pg_temp.item()).done_reason, 'Checkout works and tests pass.', 'with its reason, tidied');
select ok((pg_temp.item()).checked_at is null, 'a suggestion never checks the item');
select is(public.checklist_suggest_from_machine('\xa302', 'claude', 's', true, 'x') ->> 'status', 'unknown_session',
          'only for the computer''s own sessions');
select is(public.checklist_suggest_from_machine('\xffff', 'claude', 's', true, 'x') ->> 'status', 'unauthorized',
          'only for a known computer');

-- A later finished turn hands a reviewing CLI a review job; an older CLI gets nothing.
select is(public.checklist_claim(pg_temp.send('\xa301', 's', 't2')) ->> 'status', 'filed', 'no review for an older CLI');
update public.checklist_sessions set reviewed_at = null;
select is(public.checklist_claim(pg_temp.send('\xa301', 's', 't3'), true) ->> 'kind', 'review',
          'a review job for a CLI that can');
select is(public.checklist_claim(pg_temp.send('\xa301', 's', 't4'), true) -> 'item' ->> 'title', null,
          'at most one every 3 minutes per session');
update public.checklist_sessions set reviewed_at = now() - interval '4 minutes';
select is(public.checklist_claim(pg_temp.send('\xa301', 's', 't5'), true) -> 'item' ->> 'title', 'Seat checkout',
          'the job carries the item');
select ok((pg_temp.item()).done_suggested_at is not null, 'a finished turn keeps the suggestion');

-- The AI changes its mind, or the session needs the person: the suggestion goes.
select public.checklist_suggest_from_machine('\xa301', 'claude', 's', false, 'ignored');
select ok((pg_temp.item()).done_suggested_at is null and (pg_temp.item()).done_reason is null, 'not done clears it');
select public.checklist_suggest_from_machine('\xa301', 'claude', 's', true, 'Done.');
select public.checklist_claim(pg_temp.send('\xa301', 's', 't6', 'needs_input'), true);
select ok((pg_temp.item()).done_suggested_at is null, 'an alert that needs the person clears it');
update public.checklist_sessions set reviewed_at = now() - interval '4 minutes';
select is(public.checklist_claim(pg_temp.send('\xa301', 's', 't7', 'needs_input'), true) ->> 'status', 'filed',
          'and gets no review');

-- The daily allowance.
delete from public.checklist_reviews;
insert into public.checklist_reviews (user_id) select '00000000-0000-0000-0000-0000000a3a01' from generate_series(1, 200);
update public.checklist_sessions set reviewed_at = null;
select is(public.checklist_claim(pg_temp.send('\xa301', 's', 't8'), true) ->> 'status', 'filed',
          'none past the daily allowance');

-- The app shows it; the person dismisses it, or checks the item off.
select public.checklist_suggest_from_machine('\xa301', 'claude', 's', true, 'Done.');
select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a3a01", "role": "authenticated"}', true);
select is(public.my_checklist() -> 0 ->> 'done_reason', 'Done.', 'my_checklist has the suggestion');
select ok(public.dismiss_checklist_suggestion((pg_temp.item()).id) and (pg_temp.item()).done_suggested_at is null,
          'the person dismisses it');
select set_config('request.jwt.claims', '', true);
select public.checklist_suggest_from_machine('\xa301', 'claude', 's', true, 'Done.');
select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a3a01", "role": "authenticated"}', true);
select public.set_checklist_item_checked((pg_temp.item()).id, true);
select ok((pg_temp.item()).done_suggested_at is null and (pg_temp.item()).checked_at is not null,
          'checking it off clears it');
select set_config('request.jwt.claims', '', true);
select is(public.checklist_suggest_from_machine('\xa301', 'claude', 's', true, 'Done.') ->> 'suggested', 'false',
          'a checked item gets no suggestion');

select * from finish();
rollback;
