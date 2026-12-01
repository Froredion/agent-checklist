-- Email alerts are off by default (2026-11-05): the app's push is enough for most people, so a new account's email
-- channel starts disabled and the app's Settings turns it on. Existing accounts keep what they had.
create or replace function public.handle_new_user()
returns trigger
language plpgsql security definer set search_path = ''
as $$
begin
  insert into public.subscriptions (user_id, plan, status, trial_ends_at)
    values (new.id, 'free', 'trialing', now() + interval '14 days');
  insert into public.rules (user_id) values (new.id);
  if new.email is not null then
    insert into public.channels (user_id, kind, address, name, verified_at, disabled_at)
      values (new.id, 'email', lower(new.email), 'Account email', now(), now());
  end if;
  return new;
end
$$;

-- Turns alerts to the account email on or off. Turning them on also undoes a one-click unsubscribe, which clients
-- can't clear themselves. Returns whether email alerts are now on.
create function public.set_email_alerts(p_on boolean)
returns boolean
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid   uuid := auth.uid();
  v_email text;
begin
  if v_uid is null then
    raise exception 'not_signed_in' using errcode = '42501';
  end if;
  select lower(email) into v_email from auth.users where id = v_uid;
  if v_email is null then
    raise exception 'no_email' using errcode = 'P0001';
  end if;
  update public.channels
    set disabled_at = case when p_on then null else now() end,
        opted_out_at = case when p_on then null else opted_out_at end
    where user_id = v_uid and kind = 'email' and lower(address) = v_email;
  if not found and p_on then
    -- An account from before the email channel was made at signup, or one that deleted it.
    insert into public.channels (user_id, kind, address, name, verified_at)
      values (v_uid, 'email', v_email, 'Account email', now());
  end if;
  return p_on;
end;
$$;
revoke execute on function public.set_email_alerts(boolean) from public, anon;
grant execute on function public.set_email_alerts(boolean) to authenticated;
