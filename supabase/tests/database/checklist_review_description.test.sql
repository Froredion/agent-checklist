-- A review rewrites its item's description once a decision is made (migration 20261126010000, docs/PLAN.md §3b).
begin;
select plan(7);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000d5a01', 'describe@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000d5a02', 'other@example.com', 'authenticated', 'authenticated');
insert into public.machines (id, user_id, name, platform, token_hash, token_prefix)
values ('00000000-0000-0000-0000-0000000d5b01', '00000000-0000-0000-0000-0000000d5a01', 'Laptop', 'darwin', '\xd501', 'pb_m_d501'),
       ('00000000-0000-0000-0000-0000000d5b02', '00000000-0000-0000-0000-0000000d5a02', 'Other', 'darwin', '\xd502', 'pb_m_d502');
create function pg_temp.desc() returns text language sql as $$
  select description from public.checklist_items where user_id = '00000000-0000-0000-0000-0000000d5a01'
$$;

select public.checklist_claim((public.ingest_event('\xd501', 'claude', 'needs_input', 'web', 's', 'Dark mode', 't1', 60,
                                                   'Which mode?') ->> 'event_id')::uuid);
select public.checklist_file_from_machine('\xd501', 'claude', 's', null, 'Dark mode',
                                          'Dark theme for Settings; still to decide: system or manual switch.');

select is(public.checklist_describe_from_machine('\xd501', 'claude', 's', '  Dark theme for Settings,
  with a manual switch. ') ->> 'status', 'ok', 'the computer rewrites its session''s item');
select is(pg_temp.desc(), 'Dark theme for Settings, with a manual switch.', 'cleaned like any description');
select is(public.checklist_describe_from_machine('\xd501', 'claude', 's', '  ') ->> 'status', 'unchanged',
          'an empty one changes nothing');
select is(pg_temp.desc(), 'Dark theme for Settings, with a manual switch.', 'and keeps the old one');
select is(public.checklist_describe_from_machine('\xd502', 'claude', 's', 'Hijack') ->> 'status', 'unchanged',
          'only for the computer''s own sessions');
select is(public.checklist_describe_from_machine('\xffff', 'claude', 's', 'Hijack') ->> 'status', 'unauthorized',
          'only for a known computer');
update public.checklist_items set checked_at = now() where user_id = '00000000-0000-0000-0000-0000000d5a01';
select public.checklist_describe_from_machine('\xd501', 'claude', 's', 'Changed after');
select is(pg_temp.desc(), 'Dark theme for Settings, with a manual switch.', 'a checked item is left alone');

select * from finish();
rollback;
