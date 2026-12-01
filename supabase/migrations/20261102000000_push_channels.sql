-- Phase 2: the mobile app registers its own push token as a channel (docs/PLAN.md §4.4).
-- Only the device can get its push token, so registering it while signed in proves the destination: the channel is
-- verified at once. Clients still can't set verified_at themselves; this function does it for push kinds only.

create function public.register_push_channel(p_token text, p_name text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid  uuid := auth.uid();
  v_name text := left(coalesce(nullif(btrim(p_name), ''), 'Phone'), 64);
  v_id   uuid;
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  if p_token is null or p_token !~ '^(Exponent|Expo)PushToken\[[^\]]+\]$' then
    raise exception 'invalid_push_token' using errcode = 'P0001';
  end if;

  -- A phone that signs in to another account takes its token with it.
  delete from public.channels where kind = 'expo' and address = p_token and user_id <> v_uid;

  update public.channels
    set name = v_name, verified_at = now(), disabled_at = null, opted_out_at = null
    where kind = 'expo' and address = p_token and user_id = v_uid
    returning id into v_id;
  if v_id is null then
    -- channels_check enforces the plan's app-channel limit here.
    insert into public.channels (user_id, kind, address, name, verified_at)
      values (v_uid, 'expo', p_token, v_name, now())
      returning id into v_id;
  end if;

  return jsonb_build_object('channel_id', v_id, 'name', v_name);
end
$$;

revoke execute on function public.register_push_channel(text, text) from public, anon;
grant execute on function public.register_push_channel(text, text) to authenticated;
