-- Approve a computer from the phone (docs/PLAN.md §5). When `pingback login` names the account's email, the Worker
-- pushes "Approve <computer>?" with the code to that account's phones; tapping it opens Approve with the code filled
-- in, and the person checks it matches the terminal. Approval itself is unchanged (approve_device_code, signed in).

alter table public.device_codes
  add column notified_user_id uuid references auth.users on delete cascade;

-- Called by the Worker (service role) for a new device code: the Expo tokens to ask, or none. The caller can't tell
-- an unknown email from an account without phones. At most 3 asks per account per 10 minutes, so a stranger who
-- knows someone's email can't flood their phone.
create function public.device_code_approvers(p_device_code_hash bytea, p_email text)
returns text[]
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid    uuid;
  v_tokens text[];
begin
  select id into v_uid from auth.users where lower(email) = lower(btrim(p_email));
  if v_uid is null then
    return '{}';
  end if;
  if (select count(*) from public.device_codes
      where notified_user_id = v_uid and created_at > now() - interval '10 minutes') >= 3 then
    return '{}';
  end if;

  update public.device_codes set notified_user_id = v_uid
    where device_code_hash = p_device_code_hash and status = 'pending' and notified_user_id is null;
  if not found then
    return '{}';
  end if;

  select coalesce(array_agg(address), '{}') into v_tokens from public.channels
    where user_id = v_uid and kind = 'expo' and verified_at is not null and disabled_at is null;
  return v_tokens;
end
$$;

revoke execute on function public.device_code_approvers(bytea, text) from public, anon, authenticated;
grant execute on function public.device_code_approvers(bytea, text) to service_role;
