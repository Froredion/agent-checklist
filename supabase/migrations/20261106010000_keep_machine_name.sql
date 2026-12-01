-- A name given to a computer in the app survives signing in again from it (docs/PLAN.md F1). Signing in used to reset
-- the name to the hostname, so a reinstall undid a rename, and two computers with the same hostname ran together
-- again. An explicit name still wins: one typed at approval, or `agentping login --name`, which arrives as a hostname
-- different from the one the machine has.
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

  if v_name is null and v_code.machine_key is not null then
    select m.name into v_name from public.machines m
      where m.user_id = v_uid and m.machine_key = v_code.machine_key
        and m.hostname is not distinct from v_code.hostname;
  end if;

  update public.device_codes
    set status = 'approved', user_id = v_uid,
        machine_name = left(coalesce(v_name, v_code.hostname, 'My machine'), 64)
    where id = v_code.id;

  return jsonb_build_object('machine_name', left(coalesce(v_name, v_code.hostname, 'My machine'), 64));
end
$$;
