-- A free tier that doesn't run out (docs/PLAN.md §10, decided 2026-11-12), in place of 200 free alerts for life:
-- without a seat an account gets 1 computer, 1 phone and 1,000 push alerts a month (UTC calendar month). A seat lifts
-- all three and adds email. Like Supabase's free plan: small, but never a countdown.
--
-- Accounts already over a limit keep what they have; the limits only stop adding more. Accounts that used up the old
-- 200 start again at 0 this month. public.free_alerts (the lifetime count) is no longer read or written.

-- 1,000 a month, counted in channel_usage like the email caps (kind 'free_alerts', period = first of the month).
create or replace function public.free_alert_limit()
returns int
language sql immutable set search_path = ''
as $$ select 1000 $$;

create function public.free_alerts_used(p_user_id uuid)
returns int
language sql stable security definer set search_path = ''
as $$
  select coalesce((select count from public.channel_usage
                   where user_id = p_user_id and kind = 'free_alerts'
                     and period = date_trunc('month', now() at time zone 'utc')::date), 0)
$$;

-- As before (20261105020000): a computer only gives free alerts to the first 3 accounts that signed in on it.
create or replace function public.free_alerts_left(p_user_id uuid, p_machine_id uuid)
returns int
language sql stable security definer set search_path = ''
as $$
  select case
    when (select count(distinct o.user_id) from public.machines m join public.machines o on o.machine_key = m.machine_key
          where m.id = p_machine_id and o.user_id <> p_user_id and o.created_at < m.created_at) >= 3 then 0
    else greatest(0, public.free_alert_limit() - public.free_alerts_used(p_user_id))
  end
$$;

-- As before, counting this month's alerts instead of a lifetime total.
create or replace function public.claim_alerts(p_ids uuid[])
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_event public.events;
  v_used  int;
  v_out   jsonb := '[]';
begin
  for v_event in select * from public.events where id = any (p_ids) and resolved_at is null order by created_at loop
    if public.has_seat(v_event.user_id) or public.is_test_alert(v_event.tool, v_event.project) then
      v_out := v_out || jsonb_build_object('id', v_event.id, 'free_left', null);
    elsif public.free_alerts_left(v_event.user_id, v_event.machine_id) > 0 then
      insert into public.channel_usage as u (user_id, kind, period, count)
        values (v_event.user_id, 'free_alerts', date_trunc('month', now() at time zone 'utc')::date, 1)
        on conflict (user_id, kind, period) do update set count = u.count + 1
        returning count into v_used;
      v_out := v_out || jsonb_build_object('id', v_event.id, 'free_left', public.free_alert_limit() - v_used);
    end if;
  end loop;
  return v_out;
end
$$;

-- Free accounts get 1 computer and 1 phone again (the original free plan had a machine limit; 20261105020000 dropped
-- it while 200 lifetime alerts were the limit). Pro (a seat) has neither limit.
create or replace function public.plan_limit(p_plan text, p_resource text)
returns int
language sql immutable set search_path = ''
as $$
  select case p_plan
    when 'pro' then case p_resource
      when 'email' then 5
      when 'whatsapp' then 2
      when 'whatsapp_messages' then 100
      else null end
    else case p_resource
      when 'machines' then 1
      when 'email' then 1
      when 'whatsapp' then 0
      when 'whatsapp_messages' then 0
      when 'app' then 1
      else null end
  end
$$;

-- As in 20261106040000, with a hint that fits the new plan. The app and agent-ping.com/activate show their own text
-- for machine_limit_reached; the hint is for anything else that shows it.
create or replace function public.approve_device_code_as(p_uid uuid, p_code_id uuid, p_machine_name text)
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
      hint = 'Without a seat an account has ' || v_limit || ' computer. Remove the other one under Computers in '
             'Settings, or get a seat.';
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

-- As in 20261102000000, except that a phone whose channel was turned off (removed in Settings, or uninstalled and
-- reported by Expo) counts against the limit when it comes back, like a new one. The insert path was already checked
-- by channels_check.
create or replace function public.register_push_channel(p_token text, p_name text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid   uuid := auth.uid();
  v_name  text := left(coalesce(nullif(btrim(p_name), ''), 'Phone'), 64);
  v_id    uuid;
  v_off   boolean;
  v_limit int;
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  if p_token is null or p_token !~ '^(Exponent|Expo)PushToken\[[^\]]+\]$' then
    raise exception 'invalid_push_token' using errcode = 'P0001';
  end if;

  -- A phone that signs in to another account takes its token with it.
  delete from public.channels where kind = 'expo' and address = p_token and user_id <> v_uid;

  select id, disabled_at is not null into v_id, v_off
    from public.channels where kind = 'expo' and address = p_token and user_id = v_uid;
  if v_id is not null and v_off then
    v_limit := public.plan_limit(public.effective_plan(v_uid), 'app');
    if v_limit is not null and (
      select count(*) from public.channels c
      where c.user_id = v_uid and public.channel_limit_key(c.kind) = 'app' and c.disabled_at is null
    ) >= v_limit then
      raise exception 'channel_limit_reached' using errcode = 'P0001',
        hint = 'Your plan allows ' || v_limit || ' app channel(s).';
    end if;
  end if;

  if v_id is not null then
    update public.channels
      set name = v_name, verified_at = now(), disabled_at = null, opted_out_at = null
      where id = v_id;
  else
    -- channels_check enforces the plan's app-channel limit here.
    insert into public.channels (user_id, kind, address, name, verified_at)
      values (v_uid, 'expo', p_token, v_name, now())
      returning id into v_id;
  end if;

  return jsonb_build_object('channel_id', v_id, 'name', v_name);
end
$$;

-- As before, with this month's count, when it starts again, and the computer and phone limits (null with a seat).
create or replace function public.my_billing()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select jsonb_build_object(
    'has_seat', public.has_seat(auth.uid()),
    'email_on', exists (select 1 from public.channels c join auth.users u on u.id = c.user_id
                        where c.user_id = auth.uid() and c.kind = 'email' and lower(c.address) = lower(u.email)
                          and c.disabled_at is null and c.opted_out_at is null),
    'free_used', public.free_alerts_used(auth.uid()),
    'free_limit', public.free_alert_limit(),
    'free_resets_at', (date_trunc('month', now() at time zone 'utc') + interval '1 month') at time zone 'utc',
    'machine_limit', public.plan_limit(public.effective_plan(auth.uid()), 'machines'),
    'phone_limit', public.plan_limit(public.effective_plan(auth.uid()), 'app'),
    'orgs', coalesce((
      select jsonb_agg(jsonb_build_object(
        'id', o.id, 'name', o.name, 'personal', o.personal, 'role', m.role, 'has_seat', m.has_seat,
        'paid', public.org_is_paid(o), 'status', o.status, 'seats', o.seats,
        'seats_used', (select count(*) from public.org_members s where s.org_id = o.id and s.has_seat),
        'interval', o.billing_interval, 'current_period_end', o.current_period_end)
        order by o.personal desc, o.created_at)
      from public.org_members m join public.orgs o on o.id = m.org_id
      where m.user_id = auth.uid()), '[]'))
$$;

revoke execute on function public.free_alerts_used(uuid) from public, anon, authenticated;
