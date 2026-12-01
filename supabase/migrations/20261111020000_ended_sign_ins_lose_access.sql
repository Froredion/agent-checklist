-- A sign-in that was ended loses access at once (docs/PLAN.md §6).
-- Ending a session only stops it getting a new access token; the one it holds is good until it runs out (an hour,
-- jwt_expiry), and PostgREST checks nothing but its signature. For that hour a device that was just signed out
-- because it's lost could still read alerts, approve a computer and start a session on one (§3a). So PostgREST asks
-- before every request whether the token's session still exists: one primary-key lookup.
--
-- Tokens without a session_id (the publishable and secret keys, tests) pass: only Supabase Auth can sign a token, so
-- one can't be made without it. The Worker's own check of a user's token (auth/v1/user) already refuses ended ones.
create function public.check_session()
returns void
language plpgsql stable security definer set search_path = ''
as $$
declare
  v_sid text := nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'session_id';
begin
  if v_sid ~ '^[0-9a-fA-F-]{36}$' and not exists (select 1 from auth.sessions s where s.id = v_sid::uuid) then
    -- PostgREST answers 403 for this code when a token was sent; the app looks for the message (lib/supabase.ts).
    raise exception 'session_ended' using errcode = '28000', hint = 'This device was signed out. Sign in again.';
  end if;
end
$$;
revoke execute on function public.check_session() from public;
grant execute on function public.check_session() to anon, authenticated, service_role;

alter role authenticator set pgrst.db_pre_request = 'public.check_session';
notify pgrst, 'reload config';
