-- The person's own priority of items within each project on the checklist (docs/PLAN.md §3b, user's ask 2026-11-26),
-- the same way projects are ranked (20261124040000_checklist_project_order.sql). The person drags an item, or picks
-- Top 1/2/3 on its page; the first three open items of a ranked project carry a #1, #2, #3 badge. Kept on the server so
-- the phone and the desktop app show the same order; the AI never reads or changes it.
--
-- - checklist_item_order.items: item ids, highest priority first. One list for the account; the app keeps each project's
--   items in the order they appear in it. Items not in it follow below the ranked ones in the automatic order (oldest
--   first), so an item the AI adds never jumps above ones the person ranked.
-- - set_checklist_item_order replaces the list, keeping only the person's own existing items (deduplicated, at most 500),
--   so ids of deleted items drop out the next time it's saved. An empty list goes back to the automatic order.
-- - A checked item keeps its place in the list, so reopening it brings its priority back.

create table public.checklist_item_order (
  user_id     uuid primary key references auth.users on delete cascade,
  items       uuid[] not null check (cardinality(items) between 1 and 500),
  updated_at  timestamptz not null default now()
);
alter table public.checklist_item_order enable row level security;
-- No policies: only the functions below touch it.

create function public.my_checklist_item_order()
returns uuid[]
language sql stable security definer set search_path = ''
as $$
  select coalesce((select items from public.checklist_item_order where user_id = auth.uid()), '{}');
$$;
revoke execute on function public.my_checklist_item_order() from public, anon;
grant execute on function public.my_checklist_item_order() to authenticated;

-- Returns the list as stored ('{}' once back to automatic).
create function public.set_checklist_item_order(p_items uuid[])
returns uuid[]
language plpgsql security definer set search_path = ''
as $$
declare
  v_items uuid[];
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  -- First mention wins; only the caller's items that still exist.
  select coalesce(array_agg(id order by n), '{}') into v_items
    from (select u.id, min(u.n) n
            from unnest(coalesce(p_items, '{}')) with ordinality u(id, n)
            join public.checklist_items i on i.id = u.id and i.user_id = auth.uid()
           group by u.id order by min(u.n) limit 500) d;
  if cardinality(v_items) = 0 then
    delete from public.checklist_item_order where user_id = auth.uid();
  else
    insert into public.checklist_item_order (user_id, items) values (auth.uid(), v_items)
      on conflict (user_id) do update set items = excluded.items, updated_at = now();
  end if;
  return v_items;
end
$$;
revoke execute on function public.set_checklist_item_order(uuid[]) from public, anon;
grant execute on function public.set_checklist_item_order(uuid[]) to authenticated;
