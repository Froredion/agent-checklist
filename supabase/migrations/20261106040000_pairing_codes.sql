-- Adding a computer from the app with one link (docs/PLAN.md §5). The signed-in app gets a short-lived, single-use
-- code and sends itself agent-ping.com/add#CODE; the install command on that page carries the code, so the computer
-- needs no email and no approval: the person already said yes by asking from their signed-in app. Redeeming it
-- approves an ordinary device code, so everything after that (machine, token, machine_key) is the existing path.

create table public.pairing_codes (
  id         uuid primary key default gen_random_uuid(),
  user_id    uuid not null references auth.users on delete cascade,
  code       text not null unique,
  expires_at timestamptz not null,
  used_at    timestamptz,
  emailed_at timestamptz,
  created_at timestamptz not null default now()
);
create index pairing_codes_user_id_idx on public.pairing_codes (user_id);

-- No client access at all; only the RPCs below touch it, like device_codes.
alter table public.pairing_codes enable row level security;
revoke all on public.pairing_codes from anon, authenticated;

-- The approval itself, shared by the two ways to give it. Same rules as before: names survive signing in again, an
-- explicit name wins.
create function public.approve_device_code_as(p_uid uuid, p_code_id uuid, p_machine_name text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_code  public.device_codes;
  v_limit int;
  v_name  text := nullif(btrim(p_machine_name), '');
begin
  select * into v_code from public.device_codes
    where id = p_code_id and status = 'pending' and expires_at > now()
    for update;
  if not found then
    raise exception 'invalid_or_expired_code' using errcode = 'P0001';
  end if;

  v_limit := public.plan_limit(public.effective_plan(p_uid), 'machines');
  if v_limit is not null and (
    select count(*) from public.machines m
      where m.user_id = p_uid and m.revoked_at is null
        and (v_code.machine_key is null or m.machine_key is distinct from v_code.machine_key)
  ) >= v_limit then
    raise exception 'machine_limit_reached' using errcode = 'P0001',
      hint = 'The Free plan allows ' || v_limit || ' machine. Upgrade to Pro for unlimited machines.';
  end if;

  if v_name is null and v_code.machine_key is not null then
    select m.name into v_name from public.machines m
      where m.user_id = p_uid and m.machine_key = v_code.machine_key
        and m.hostname is not distinct from v_code.hostname;
  end if;

  update public.device_codes
    set status = 'approved', user_id = p_uid,
        machine_name = left(coalesce(v_name, v_code.hostname, 'My machine'), 64)
    where id = v_code.id;

  return jsonb_build_object('machine_name', left(coalesce(v_name, v_code.hostname, 'My machine'), 64));
end
$$;

create or replace function public.approve_device_code(p_user_code text, p_machine_name text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid uuid := auth.uid();
  v_id  uuid;
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  select id into v_id from public.device_codes
    where user_code = upper(btrim(p_user_code)) and status = 'pending' and expires_at > now();
  if not found then
    raise exception 'invalid_or_expired_code' using errcode = 'P0001';
  end if;
  return public.approve_device_code_as(v_uid, v_id, p_machine_name);
end
$$;

-- The account's code: the one it already has, so a link sent a moment ago keeps working when the screen opens again,
-- or a new one when that has under 10 minutes left. Codes last an hour. XXXX-XXXX from the same alphabet as device
-- codes (no 0/O or 1/I), 40 random bits; guessing is held back by the rate limit on /v1/device/code.
create function public.pairing_code_for(p_uid uuid)
returns public.pairing_codes
language plpgsql security definer set search_path = ''
as $$
declare
  v_row      public.pairing_codes;
  v_alphabet constant text := 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
  v_bytes    bytea;
  v_code     text;
begin
  delete from public.pairing_codes where user_id = p_uid and expires_at < now();

  select * into v_row from public.pairing_codes
    where user_id = p_uid and used_at is null and expires_at > now() + interval '10 minutes'
    order by expires_at desc limit 1;
  if found then
    return v_row;
  end if;

  for attempt in 1..3 loop
    -- Random bytes of a v4 UUID, skipping the two that hold its version and variant bits.
    v_bytes := substring(uuid_send(gen_random_uuid()) from 1 for 6) || substring(uuid_send(gen_random_uuid()) from 10 for 2);
    v_code := '';
    for i in 0..7 loop
      v_code := v_code || substr(v_alphabet, (get_byte(v_bytes, i) & 31) + 1, 1);
      if i = 3 then v_code := v_code || '-'; end if;
    end loop;
    begin
      insert into public.pairing_codes (user_id, code, expires_at)
        values (p_uid, v_code, now() + interval '1 hour')
        returning * into v_row;
      return v_row;
    exception when unique_violation then
      null; -- the rare collision; try another
    end;
  end loop;
  raise exception 'try_again' using errcode = 'P0001';
end
$$;

-- Called by the signed-in app.
create function public.get_pairing_code()
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid uuid := auth.uid();
  v_row public.pairing_codes;
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  v_row := public.pairing_code_for(v_uid);
  return jsonb_build_object('code', v_row.code, 'expires_at', v_row.expires_at);
end
$$;

-- Called by the Worker to email the link to the account's own address: at most once a minute, so the button can't
-- be used to fill anyone's inbox. Null means it's too soon.
create function public.claim_pairing_email(p_uid uuid)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_row   public.pairing_codes;
  v_email text;
begin
  select email into v_email from auth.users where id = p_uid;
  if v_email is null then
    return null;
  end if;
  if exists (select 1 from public.pairing_codes
             where user_id = p_uid and emailed_at > now() - interval '1 minute') then
    return null;
  end if;
  v_row := public.pairing_code_for(p_uid);
  update public.pairing_codes set emailed_at = now() where id = v_row.id;
  return jsonb_build_object('code', v_row.code, 'email', v_email);
end
$$;

-- Called by the Worker for a new device code that came with a pairing code: spends the pairing code and approves the
-- device code as its owner. Returns the owner's email (the terminal says which account this computer joined) and
-- phones (they're told a computer connected, which is what catches a link that got out). A code that's wrong, used
-- or expired changes nothing, and the computer falls back to asking for approval.
create function public.redeem_pairing_code(p_code text, p_device_code_hash bytea)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid     uuid;
  v_code_id uuid;
  v_result  jsonb;
  v_tokens  text[];
begin
  select id into v_code_id from public.device_codes where device_code_hash = p_device_code_hash;
  if not found then
    return jsonb_build_object('status', 'invalid');
  end if;

  update public.pairing_codes set used_at = now()
    where code = upper(btrim(p_code)) and used_at is null and expires_at > now()
    returning user_id into v_uid;
  if not found then
    return jsonb_build_object('status', 'invalid');
  end if;

  v_result := public.approve_device_code_as(v_uid, v_code_id, null);

  select coalesce(array_agg(address), '{}') into v_tokens from public.channels
    where user_id = v_uid and kind = 'expo' and verified_at is not null and disabled_at is null;

  return v_result || jsonb_build_object(
    'status', 'approved',
    'email', (select email from auth.users where id = v_uid),
    'tokens', to_jsonb(v_tokens));
end
$$;

revoke execute on function public.approve_device_code_as(uuid, uuid, text), public.pairing_code_for(uuid),
  public.get_pairing_code(), public.claim_pairing_email(uuid), public.redeem_pairing_code(text, bytea)
  from public, anon, authenticated;
grant execute on function public.get_pairing_code() to authenticated;
grant execute on function public.claim_pairing_email(uuid), public.redeem_pairing_code(text, bytea) to service_role;
