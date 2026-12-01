-- One machine per computer, and a sign-in that survives a lost reply (docs/PLAN.md §5).
-- The CLI sends a stable machine_key (a hash of the computer's hardware id): signing in again from the same computer
-- reuses its machine and replaces its token instead of adding another. The CLI also makes the token itself and sends
-- it with every poll, so a poll whose reply was lost can be repeated and gets the same machine back.

alter table public.machines
  add column machine_key text check (char_length(machine_key) between 16 and 128);
create unique index machines_user_machine_key_idx on public.machines (user_id, machine_key)
  where machine_key is not null;

alter table public.device_codes
  add column machine_key text check (char_length(machine_key) between 16 and 128);

-- The machine limit doesn't count the computer being signed in again.
create or replace function public.approve_device_code(p_user_code text, p_machine_name text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid   uuid := auth.uid();
  v_code  public.device_codes;
  v_limit int;
  v_name  text := nullif(btrim(p_machine_name), '');
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;

  select * into v_code from public.device_codes
    where user_code = upper(btrim(p_user_code)) and status = 'pending' and expires_at > now()
    for update;
  if not found then
    raise exception 'invalid_or_expired_code' using errcode = 'P0001';
  end if;

  v_limit := public.plan_limit(public.effective_plan(v_uid), 'machines');
  if v_limit is not null and (
    select count(*) from public.machines m
      where m.user_id = v_uid and m.revoked_at is null
        and (v_code.machine_key is null or m.machine_key is distinct from v_code.machine_key)
  ) >= v_limit then
    raise exception 'machine_limit_reached' using errcode = 'P0001',
      hint = 'The Free plan allows ' || v_limit || ' machine. Upgrade to Pro for unlimited machines.';
  end if;

  update public.device_codes
    set status = 'approved', user_id = v_uid,
        machine_name = left(coalesce(v_name, v_code.hostname, 'My machine'), 64)
    where id = v_code.id;

  return jsonb_build_object('machine_name', left(coalesce(v_name, v_code.hostname, 'My machine'), 64));
end
$$;

-- Called by the Worker (service role) when the CLI polls. An approved code gives the computer's machine the token:
-- the existing one for its machine_key (un-revoked, renamed, old token replaced) or a new one. A consumed code
-- answers again for the same token, so a retried poll works; any other token gets 'consumed'.
create or replace function public.consume_device_code(p_device_code_hash bytea, p_token_hash bytea, p_token_prefix text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_code    public.device_codes;
  v_machine public.machines;
begin
  select * into v_code from public.device_codes
    where device_code_hash = p_device_code_hash
    for update;
  if not found or v_code.expires_at <= now() then
    return jsonb_build_object('status', 'expired');
  end if;

  update public.device_codes set last_polled_at = now() where id = v_code.id;
  if v_code.status = 'consumed' then
    select * into v_machine from public.machines where id = v_code.machine_id and token_hash = p_token_hash;
    if not found then
      return jsonb_build_object('status', 'consumed');
    end if;
  elsif v_code.status <> 'approved' then
    return jsonb_build_object('status', v_code.status);   -- pending | denied
  else
    if v_code.machine_key is not null then
      update public.machines
        set token_hash = p_token_hash, token_prefix = p_token_prefix, name = v_code.machine_name,
            hostname = v_code.hostname, platform = v_code.platform, revoked_at = null
        where user_id = v_code.user_id and machine_key = v_code.machine_key
        returning * into v_machine;
    end if;
    if v_machine.id is null then
      insert into public.machines (user_id, name, hostname, platform, token_hash, token_prefix, machine_key)
        values (v_code.user_id, v_code.machine_name, v_code.hostname, v_code.platform, p_token_hash, p_token_prefix,
                v_code.machine_key)
        returning * into v_machine;
    end if;
    update public.device_codes set status = 'consumed', machine_id = v_machine.id where id = v_code.id;
  end if;

  return jsonb_build_object('status', 'approved', 'machine_id', v_machine.id, 'user_id', v_machine.user_id,
                            'machine_name', v_machine.name);
end
$$;
