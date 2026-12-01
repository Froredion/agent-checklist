-- Someone with a comp doesn't need a team's seat, so joining a team to manage it doesn't use one the team pays for
-- (docs/PLAN.md §10). A comp given up with "Give up seat" no longer counts, so that person can hold a team seat.
create function public.has_free_access(p_user_id uuid)
returns boolean
language sql stable security definer set search_path = ''
as $$
  select exists (
    select 1 from public.org_members m join public.orgs o on o.id = m.org_id
    where m.user_id = p_user_id and m.has_seat and o.personal and o.status = 'comped'
  )
$$;
revoke execute on function public.has_free_access(uuid) from public, anon, authenticated;

-- As in 20261105020000, plus: someone with free access joins without a seat, and free_access tells the page why.
create or replace function public.accept_org_invite(p_secret text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_invite public.org_invites;
  v_email  text;
  v_free   boolean;
begin
  if auth.uid() is null then
    raise exception 'not_signed_in' using errcode = '42501';
  end if;
  select * into v_invite from public.org_invites
    where secret_hash = sha256(convert_to(p_secret, 'UTF8')) and accepted_at is null and expires_at > now()
    for update;
  if not found then
    raise exception 'invite_expired' using errcode = 'P0001',
      hint = 'This invite has expired or was already used. Ask for a new one.';
  end if;
  select lower(email) into v_email from auth.users where id = auth.uid();
  if v_email is distinct from lower(v_invite.email) then
    raise exception 'invite_other_email' using errcode = 'P0001',
      hint = 'This invite was sent to ' || v_invite.email || '. Sign in with that address to accept it.';
  end if;

  update public.org_invites set accepted_at = now() where id = v_invite.id;
  insert into public.org_members (org_id, user_id, role) values (v_invite.org_id, auth.uid(), v_invite.role)
    on conflict (org_id, user_id) do nothing;

  v_free := public.has_free_access(auth.uid());
  if v_invite.with_seat and not v_free then
    begin
      update public.org_members set has_seat = true where org_id = v_invite.org_id and user_id = auth.uid();
    exception when sqlstate 'P0001' then
      null;                                          -- no free seat; joined without one
    end;
  end if;
  return jsonb_build_object('org_id', v_invite.org_id,
                            'org_name', (select name from public.orgs where id = v_invite.org_id),
                            'free_access', v_free,
                            'has_seat', (select has_seat from public.org_members
                                         where org_id = v_invite.org_id and user_id = auth.uid()));
end
$$;

-- As in 20261105020000, plus: refuses to give a seat to someone with free access.
create or replace function public.set_member_seat(p_org_id uuid, p_user_id uuid, p_on boolean)
returns void
language plpgsql security definer set search_path = ''
as $$
begin
  perform public.require_org_role(p_org_id, '{owner,admin}');
  if p_on and public.has_free_access(p_user_id) then
    raise exception 'has_free_access' using errcode = 'P0001',
      hint = 'This person already has free access from Agent Ping, so they don''t need a seat.';
  end if;
  update public.org_members set has_seat = p_on where org_id = p_org_id and user_id = p_user_id;
  if not found then
    raise exception 'member_not_found' using errcode = 'P0002';
  end if;
end
$$;

-- As in 20261106030000, plus: "Include me" gives no seat to a buyer with free access.
create or replace function public.sync_org_subscription(p_org_id uuid, p_customer_id text, p_subscription_id text,
                                                        p_status text, p_seats int, p_interval text,
                                                        p_period_end timestamptz, p_seat_for uuid default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_org public.orgs;
begin
  select * into v_org from public.orgs where id = p_org_id for update;
  if not found then
    return jsonb_build_object('status', 'org_not_found');
  end if;
  if v_org.status = 'comped' then
    return jsonb_build_object('status', 'comped');
  end if;
  -- An event for an older, replaced subscription doesn't undo the current one.
  if v_org.stripe_subscription_id is not null and v_org.stripe_subscription_id <> p_subscription_id
     and public.org_is_paid(v_org) and p_status not in ('active', 'trialing') then
    return jsonb_build_object('status', 'stale');
  end if;
  update public.orgs set
    stripe_customer_id = coalesce(stripe_customer_id, p_customer_id),
    stripe_subscription_id = p_subscription_id,
    status = p_status,
    seats = case when p_status in ('canceled', 'incomplete_expired') then 0 else greatest(p_seats, 0) end,
    billing_interval = p_interval,
    current_period_end = p_period_end,
    updated_at = now()
  where id = p_org_id;
  -- A personal org that buys a seat gives it to its owner, so paying is all it takes.
  if v_org.personal and p_status in ('active', 'trialing') and p_seats > 0 then
    update public.org_members set has_seat = true where org_id = p_org_id and role = 'owner' and not has_seat;
  end if;
  -- The seat check would refuse a full org, and Stripe would keep retrying the webhook, so look first.
  if p_seat_for is not null and not public.org_is_paid(v_org) and p_status in ('active', 'trialing')
     and not public.has_free_access(p_seat_for)
     and (select count(*) from public.org_members where org_id = p_org_id and has_seat) < p_seats then
    update public.org_members set has_seat = true where org_id = p_org_id and user_id = p_seat_for and not has_seat;
  end if;
  return jsonb_build_object('status', 'synced');
end
$$;
