-- Live updates (docs/PLAN.md §8): the Worker holds a WebSocket per app and per `agentping watch` in the user's UserHub,
-- and tells them when something changed, instead of each of them asking every few seconds. A computer connects with its
-- machine token, so the Worker needs the token's owner to find the user's hub. Also used to tell the user's apps about
-- changes made through machine routes whose RPCs don't return the user.

create function public.machine_owner(p_token_hash bytea)
returns uuid
language sql stable security definer set search_path = ''
as $$
  select user_id from public.machines where token_hash = p_token_hash and revoked_at is null;
$$;

revoke execute on function public.machine_owner(bytea) from public, anon, authenticated;
grant execute on function public.machine_owner(bytea) to service_role;
