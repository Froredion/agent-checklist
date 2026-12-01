-- The person's own priority of checklist items (migration 20261126000000, docs/PLAN.md §3b).
-- Run with: npx supabase test db
begin;
select plan(9);

insert into auth.users (id, email, aud, role)
values ('00000000-0000-0000-0000-0000000f2b01', 'prio@example.com', 'authenticated', 'authenticated'),
       ('00000000-0000-0000-0000-0000000f2b02', 'prio-other@example.com', 'authenticated', 'authenticated');
insert into public.checklist_items (id, user_id, project, title)
values ('00000000-0000-0000-0000-00000000a001', '00000000-0000-0000-0000-0000000f2b01', 'web', 'one'),
       ('00000000-0000-0000-0000-00000000a002', '00000000-0000-0000-0000-0000000f2b01', 'web', 'two'),
       ('00000000-0000-0000-0000-00000000a003', '00000000-0000-0000-0000-0000000f2b01', 'api', 'three'),
       ('00000000-0000-0000-0000-00000000b001', '00000000-0000-0000-0000-0000000f2b02', 'web', 'theirs');

create function pg_temp.as_user(p_user text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated')::text, true);
$$;

select throws_ok($$ select public.set_checklist_item_order('{00000000-0000-0000-0000-00000000a001}') $$, '42501',
                 'not signed in', 'an order needs a signed-in person');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f2b01');
select is(public.my_checklist_item_order(), '{}'::uuid[], 'automatic until the person sets one');
select is(public.set_checklist_item_order(array[
            '00000000-0000-0000-0000-00000000a002', '00000000-0000-0000-0000-00000000b001',
            '00000000-0000-0000-0000-00000000a001', '00000000-0000-0000-0000-00000000a002', null,
            '00000000-0000-0000-0000-00000000ffff', '00000000-0000-0000-0000-00000000a003']::uuid[]),
          array['00000000-0000-0000-0000-00000000a002', '00000000-0000-0000-0000-00000000a001',
                '00000000-0000-0000-0000-00000000a003']::uuid[],
          'deduplicated in first-mention order; someone else''s, missing and null ids dropped');
select is(public.my_checklist_item_order(),
          array['00000000-0000-0000-0000-00000000a002', '00000000-0000-0000-0000-00000000a001',
                '00000000-0000-0000-0000-00000000a003']::uuid[], 'stored');
select is(public.set_checklist_item_order('{00000000-0000-0000-0000-00000000a001}'),
          '{00000000-0000-0000-0000-00000000a001}'::uuid[], 'replaced, not merged');

delete from public.checklist_items where id = '00000000-0000-0000-0000-00000000a001';
select is(public.set_checklist_item_order('{00000000-0000-0000-0000-00000000a001,00000000-0000-0000-0000-00000000a003}'),
          '{00000000-0000-0000-0000-00000000a003}'::uuid[], 'a deleted item drops out when the order is saved');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f2b02');
select is(public.my_checklist_item_order(), '{}'::uuid[], 'nobody else sees it');

select pg_temp.as_user('00000000-0000-0000-0000-0000000f2b01');
select is(public.set_checklist_item_order('{}'), '{}'::uuid[], 'an empty list goes back to automatic');
select is((select count(*) from public.checklist_item_order where user_id = '00000000-0000-0000-0000-0000000f2b01')::int,
          0, 'and deletes the row');

select * from finish();
rollback;
