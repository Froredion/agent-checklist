-- Fewer seats: take back the seats handed out last, as docs/PLAN.md §10 says. The first version sorted newest first
-- and skipped new.seats rows, so the newest stayed and the oldest went, usually the owner who pays.
create or replace function public.trim_seats()
returns trigger
language plpgsql security definer set search_path = ''
as $$
begin
  update public.org_members set has_seat = false
  where org_id = new.id and has_seat and user_id in (
    select user_id from public.org_members where org_id = new.id and has_seat
    order by seat_assigned_at asc nulls first, created_at asc, user_id   -- the seats that stay, oldest first
    offset new.seats
  );
  return new;
end
$$;
