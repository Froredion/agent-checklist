-- A pairing link connects a computer to whichever account made it, so a link from someone else would quietly send that
-- computer's alerts to them. The CLI now names the account and asks before spending the code (docs/PLAN.md §5); this
-- is the look-up it asks with. It changes nothing, so answering "no" leaves the code unused.
create function public.pairing_code_account(p_code text)
returns text
language sql stable security definer set search_path = ''
as $$
  select u.email from public.pairing_codes c join auth.users u on u.id = c.user_id
    where c.code = upper(btrim(p_code)) and c.used_at is null and c.expires_at > now()
$$;

revoke execute on function public.pairing_code_account(text) from public, anon, authenticated;
grant execute on function public.pairing_code_account(text) to service_role;
