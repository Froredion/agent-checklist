-- Removing checked items at once (docs/PLAN.md §3b). A checked item is still deleted 4 days after it was checked
-- (purge_old_events), but the person can remove it now: one item, or every checked item of theirs. Only checked items
-- go, so an open item can't be lost by a stray tap; its sessions go with it (on delete cascade), as in the purge, and
-- one that alerts again is filed afresh.
create function public.remove_checked_items(p_item_id uuid default null)
returns int
language plpgsql security definer set search_path = ''
as $$
declare
  v_items int;
begin
  if auth.uid() is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  delete from public.checklist_items
    where user_id = auth.uid() and checked_at is not null and (p_item_id is null or id = p_item_id);
  get diagnostics v_items = row_count;
  return v_items;
end
$$;

revoke execute on function public.remove_checked_items(uuid) from public, anon;
grant execute on function public.remove_checked_items(uuid) to authenticated;
