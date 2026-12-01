-- Say what's true about seats (docs/PLAN.md §10).

-- Whoever buys seats for a team can take one of them. p_seat_for is the buyer who ticked "Include me"; the Worker reads
-- it from the subscription's metadata. Stripe keeps sending that metadata, so it only counts as the org starts paying:
-- a buyer who gave their seat up later doesn't get it back from the next event.
drop function public.sync_org_subscription(uuid, text, text, text, int, text, timestamptz);
create function public.sync_org_subscription(p_org_id uuid, p_customer_id text, p_subscription_id text, p_status text,
                                             p_seats int, p_interval text, p_period_end timestamptz,
                                             p_seat_for uuid default null)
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
     and (select count(*) from public.org_members where org_id = p_org_id and has_seat) < p_seats then
    update public.org_members set has_seat = true where org_id = p_org_id and user_id = p_seat_for and not has_seat;
  end if;
  return jsonb_build_object('status', 'synced');
end
$$;
revoke all on function public.sync_org_subscription(uuid, text, text, text, int, text, timestamptz, uuid)
  from public, anon, authenticated;
grant execute on function public.sync_org_subscription(uuid, text, text, text, int, text, timestamptz, uuid)
  to service_role;

-- seat_held: a free seat is left for this invite after the earlier ones that promised one, so the email may say so.
-- It isn't a reservation: seats still go to whoever joins first.
create or replace function public.create_org_invite(p_user_id uuid, p_org_id uuid, p_email text, p_role text,
                                                    p_with_seat boolean, p_secret_hash bytea)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_email text := lower(btrim(p_email));
  v_org   public.orgs;
  v_held  boolean;
begin
  if not exists (select 1 from public.org_members
                 where org_id = p_org_id and user_id = p_user_id and role in ('owner', 'admin')) then
    return jsonb_build_object('status', 'not_allowed');
  end if;
  if v_email !~* '^[^@\s]+@[^@\s]+\.[^@\s]+$' or p_role not in ('admin', 'member') then
    return jsonb_build_object('status', 'invalid');
  end if;
  select * into v_org from public.orgs where id = p_org_id;
  if v_org.personal then
    return jsonb_build_object('status', 'personal_org');
  end if;
  if exists (select 1 from public.org_members m join auth.users u on u.id = m.user_id
             where m.org_id = p_org_id and lower(u.email) = v_email) then
    return jsonb_build_object('status', 'already_member');
  end if;
  if (select count(*) from public.org_invites
      where org_id = p_org_id and created_at > now() - interval '1 day') >= 50 then
    return jsonb_build_object('status', 'rate_limited');
  end if;
  delete from public.org_invites where org_id = p_org_id and lower(email) = v_email and accepted_at is null;
  v_held := p_with_seat and public.org_is_paid(v_org) and v_org.seats
    > (select count(*) from public.org_members where org_id = p_org_id and has_seat)
    + (select count(*) from public.org_invites
       where org_id = p_org_id and with_seat and accepted_at is null and expires_at > now());
  insert into public.org_invites (org_id, email, role, with_seat, secret_hash, invited_by)
    values (p_org_id, v_email, p_role, p_with_seat, p_secret_hash, p_user_id);
  return jsonb_build_object('status', 'created', 'org_name', v_org.name, 'seat_held', v_held,
                            'invited_by', (select email from auth.users where id = p_user_id));
end
$$;

-- with_seat here is what the invite page promises, so it says whether a seat is free right now.
create or replace function public.org_invite_info(p_secret text)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce((
    select jsonb_build_object('status', 'open', 'org_name', o.name, 'with_seat',
      i.with_seat and public.org_is_paid(o)
      and o.seats > (select count(*) from public.org_members m where m.org_id = o.id and m.has_seat))
    from public.org_invites i join public.orgs o on o.id = i.org_id
    where i.secret_hash = sha256(convert_to(p_secret, 'UTF8')) and i.accepted_at is null and i.expires_at > now()
  ), jsonb_build_object('status', 'expired'))
$$;
