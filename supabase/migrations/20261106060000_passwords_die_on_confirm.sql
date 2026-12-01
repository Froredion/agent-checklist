-- Closes an account takeover (docs/PLAN.md §5). Supabase's signup endpoint takes a password from anyone holding the
-- public key, and Auth has no setting for "codes only". So an attacker could sign up with someone else's address and a
-- password they chose. The account stayed unconfirmed until the real owner signed in by emailed code, which confirmed
-- it, and from then on the attacker's password worked too. Reproduced against a local stack with confirmations on.
--
-- Whoever set a password before the address was confirmed hasn't proved they own it, so confirming wipes it. App
-- Review's account is the one exception: it is the only account that signs in with a password, and Auth confirms a user
-- made under Authentication > Users in a separate update, which looks just like this. That address is already taken.
create function public.drop_password_set_before_confirmation()
returns trigger
language plpgsql security definer set search_path = ''
as $$
begin
  new.encrypted_password := null;
  return new;
end
$$;

revoke execute on function public.drop_password_set_before_confirmation() from public, anon, authenticated;

create trigger drop_password_on_confirm before update of email_confirmed_at on auth.users
  for each row
  when (old.email_confirmed_at is null and new.email_confirmed_at is not null
        and lower(new.email) <> 'review@agent-ping.com')
  execute function public.drop_password_set_before_confirmation();

-- Accounts confirmed before this trigger may already hold such a password. Nobody here signs in with one except App
-- Review's account (apps/mobile/src/app/sign-in.tsx), so the rest go. Sessions already open aren't ended by this.
update auth.users set encrypted_password = null
  where encrypted_password is not null and lower(email) <> 'review@agent-ping.com';
