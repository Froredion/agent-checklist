-- Tags on checklist items, set by the person and the computer's AI (migration 20261124110000, docs/PLAN.md §3b).
begin;
select plan(14);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000a7a01', 'tags@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000a7a02', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000a7b01', '00000000-0000-0000-0000-0000000a7a01', 'Laptop', 'darwin', '\xa701', 'pb_m_a701'),
       ('00000000-0000-0000-0000-0000000a7b02', '00000000-0000-0000-0000-0000000a7a02', 'Other', 'darwin', '\xa702', 'pb_m_a702');
create function pg_temp.send(p_hash bytea, p_session text, p_turn text) returns uuid
language sql as $$
  select (public.ingest_event(p_hash, 'claude', 'finished', 'web', p_session, 'Seat checkout', p_turn, 60, 'Did ' || p_turn)
          ->> 'event_id')::uuid
$$;
create function pg_temp.tags() returns jsonb language sql as $$
  select tags from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000a7a01'
$$;
create function pg_temp.ai(p_tags text[]) returns jsonb language sql as $$
  select public.checklist_tags_from_machine('\xa701', 'claude', 's', p_tags)
$$;
create function pg_temp.me(p_tag text, p_on boolean) returns jsonb language plpgsql as $$
declare v jsonb;
begin
  perform set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a7a01", "role": "authenticated"}', true);
  v := public.set_checklist_item_tag((select id from public.checklist_items
                                      where user_id = '00000000-0000-0000-0000-0000000a7a01'), p_tag, p_on);
  perform set_config('request.jwt.claims', '', true);
  return v;
end
$$;

select public.checklist_claim(pg_temp.send('\xa701', 's', 't1'), true);
select public.checklist_file_from_machine('\xa701', 'claude', 's', null, 'Seat checkout');
select is(pg_temp.tags(), '{}'::jsonb, 'a new item has no tags');

-- The AI says which apply now.
select is(pg_temp.ai(array['verify', 'release', 'bogus']) ->> 'status', 'ok', 'the computer tags its session''s item');
select is(pg_temp.tags(), '{"verify": "ai", "release": "ai"}'::jsonb, 'known tags go on as the AI''s');
select pg_temp.ai(array['release']);
select is(pg_temp.tags(), '{"release": "ai"}'::jsonb, 'the AI takes its own tag off');
select is(public.checklist_tags_from_machine('\xa702', 'claude', 's', array['verify']) ->> 'status', 'unknown_session',
          'only for the computer''s own sessions');
select is(public.checklist_tags_from_machine('\xffff', 'claude', 's', array['verify']) ->> 'status', 'unauthorized',
          'only for a known computer');

-- The person's choices win.
select is(pg_temp.me('waiting', true), '{"release": "ai", "waiting": "person"}'::jsonb, 'the person turns a tag on');
select is(pg_temp.me('release', false), '{"release": "off", "waiting": "person"}'::jsonb,
          'and the AI''s off, remembered');
select pg_temp.ai(array['release']);
select is(pg_temp.tags(), '{"release": "off", "waiting": "person"}'::jsonb,
          'the AI neither takes the person''s off nor puts back one they took off');
select pg_temp.me('release', true);
select is(pg_temp.tags() ->> 'release', 'person', 'the person can turn it back on');
select throws_ok($$ select pg_temp.me('urgent', true) $$, '22023', 'unknown tag', 'only known tags');

-- Others can't; a checked item is left alone; the app sees them.
select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a7a02", "role": "authenticated"}', true);
select throws_ok(format('select public.set_checklist_item_tag(%L, %L, true)',
                        (select id from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000a7a01'),
                        'verify'), 'P0002', 'item not found', 'not someone else''s item');
select set_config('request.jwt.claims', '', true);
update public.checklist_items set checked_at = now() where user_id = '00000000-0000-0000-0000-0000000a7a01';
select pg_temp.ai(array['verify']);
select ok(not pg_temp.tags() ? 'verify', 'the AI doesn''t tag a checked item');
select set_config('request.jwt.claims', '{"sub": "00000000-0000-0000-0000-0000000a7a01", "role": "authenticated"}', true);
select is(public.my_checklist() -> 0 -> 'tags', '{"release": "person", "waiting": "person"}'::jsonb,
          'my_checklist has the tags');

select * from finish();
rollback;
