-- Delete account (App Store guideline 5.1.1(v): an app that creates accounts must let people delete them in the app).
-- Deleting the auth user cascades to everything the user owns: machines (and their tokens, so the CLI stops at
-- once), channels, events, rules, subscriptions, session notes. The app signs out locally afterwards.
create function public.delete_account()
returns void
language plpgsql security definer set search_path = ''
as $$
begin
  if auth.uid() is null then
    raise exception 'not_signed_in' using errcode = '42501';
  end if;
  delete from auth.users where id = auth.uid();
end;
$$;
revoke execute on function public.delete_account() from public, anon;
grant execute on function public.delete_account() to authenticated;
