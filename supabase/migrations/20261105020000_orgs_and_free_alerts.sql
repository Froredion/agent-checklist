-- Billing by seats, and 200 free alerts instead of a trial (docs/PLAN.md §10, decided 2026-11-05).
-- Organizations buy seats through Stripe and hand them to members; someone paying for themselves is an org of one
-- (their personal org, made at sign-up). Holding a seat in an org that's paid up is what "Pro" means now. Without
-- one, an account gets 200 alerts in all, sent by push only: email alerts come with a seat.
-- The subscription lives on the org (one Stripe subscription per org, seats = its quantity), so the per-user
-- subscriptions table and its 14-day trial go.

-- ---------------------------------------------------------------------------
-- Tables
-- ---------------------------------------------------------------------------

create table public.orgs (
  id                     uuid primary key default gen_random_uuid(),
  name                   text not null check (char_length(name) between 1 and 80),
  personal               boolean not null default false,  -- made at sign-up for its owner; can't be left
  stripe_customer_id     text unique,
  stripe_subscription_id text unique,
  -- Stripe's subscription status, plus 'comped' for seats we give away (set by hand, never by Stripe).
  status                 text check (status in ('incomplete', 'incomplete_expired', 'trialing', 'active',
                                                'past_due', 'unpaid', 'paused', 'canceled', 'comped')),
  seats                  int not null default 0 check (seats between 0 and 10000),
  billing_interval       text check (billing_interval in ('month', 'year')),
  current_period_end     timestamptz,
  created_at             timestamptz not null default now(),
  updated_at             timestamptz not null default now()
);

create table public.org_members (
  org_id            uuid not null references public.orgs on delete cascade,
  user_id           uuid not null references auth.users on delete cascade,
  role              text not null default 'member' check (role in ('owner', 'admin', 'member')),
  has_seat          boolean not null default false,
  seat_assigned_at  timestamptz,
  created_at        timestamptz not null default now(),
  primary key (org_id, user_id)
);
create index org_members_user_idx on public.org_members (user_id);

-- Invites go by email; the link carries a secret whose hash is kept here. Only the invited address can accept.
create table public.org_invites (
  id           uuid primary key default gen_random_uuid(),
  org_id       uuid not null references public.orgs on delete cascade,
  email        text not null check (email ~* '^[^@\s]+@[^@\s]+\.[^@\s]+$'),
  role         text not null default 'member' check (role in ('admin', 'member')),
  with_seat    boolean not null default true,
  secret_hash  bytea not null unique,
  invited_by   uuid references auth.users on delete set null,
  created_at   timestamptz not null default now(),
  expires_at   timestamptz not null default now() + interval '14 days',
  accepted_at  timestamptz
);
create unique index org_invites_open_idx on public.org_invites (org_id, lower(email)) where accepted_at is null;

-- Alerts sent to an account while it had no seat, for its lifetime. Counted when an alert is actually sent, so ones
-- held and resolved at the keyboard (§3), rate limited or filtered by rules don't use any.
create table public.free_alerts (
  user_id  uuid primary key references auth.users on delete cascade,
  used     int not null default 0 check (used >= 0)
);

-- Free alerts are per account; this finds the other accounts that signed in on the same computer.
create index machines_machine_key_idx on public.machines (machine_key) where machine_key is not null;

-- Everything here is read and changed through the RPCs below, so clients get no table access at all.
revoke all on public.orgs, public.org_members, public.org_invites, public.free_alerts from anon, authenticated;
alter table public.orgs        enable row level security;
alter table public.org_members enable row level security;
alter table public.org_invites enable row level security;
alter table public.free_alerts enable row level security;

-- ---------------------------------------------------------------------------
-- Entitlement
-- ---------------------------------------------------------------------------

create function public.free_alert_limit()
returns int
language sql immutable set search_path = ''
as $$ select 200 $$;

-- Whether an org's seats count: paid up, comped, or within 7 days of a failed payment.
create function public.org_is_paid(p_org public.orgs)
returns boolean
language sql stable set search_path = ''
as $$
  select coalesce(p_org.status in ('active', 'trialing', 'comped')
                  or (p_org.status = 'past_due' and p_org.current_period_end + interval '7 days' > now()), false)
$$;

create function public.has_seat(p_user_id uuid)
returns boolean
language sql stable security definer set search_path = ''
as $$
  select exists (
    select 1 from public.org_members m join public.orgs o on o.id = m.org_id
    where m.user_id = p_user_id and m.has_seat and public.org_is_paid(o)
  )
$$;

-- Pro is holding a seat now; the plan limits (history, channels) keep keying off it.
create or replace function public.effective_plan(p_user_id uuid)
returns text
language sql stable security definer set search_path = ''
as $$
  select case when public.has_seat(p_user_id) then 'pro' else 'free' end
$$;

-- Free accounts are no longer held to one machine: the 200 alerts are the limit, and an org trying us out runs us on
-- every computer it has. The rest is as before.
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
      when 'email' then 1
      when 'whatsapp' then 0
      when 'whatsapp_messages' then 0
      when 'app' then 2
      else null end
  end
$$;

-- `pingback test` alerts never use a free alert, so checking the setup always works.
create function public.is_test_alert(p_tool text, p_project text)
returns boolean
language sql immutable set search_path = ''
as $$ select p_tool = 'cmd' and p_project = 'pingback test' $$;

-- Free alerts a user may still get from a machine. A computer only gives free alerts to the first 3 accounts that
-- signed in on it, so a new email address every 200 alerts doesn't pay off.
create function public.free_alerts_left(p_user_id uuid, p_machine_id uuid)
returns int
language sql stable security definer set search_path = ''
as $$
  select case
    when (select count(distinct o.user_id) from public.machines m join public.machines o on o.machine_key = m.machine_key
          where m.id = p_machine_id and o.user_id <> p_user_id and o.created_at < m.created_at) >= 3 then 0
    else greatest(0, public.free_alert_limit()
                     - coalesce((select used from public.free_alerts where user_id = p_user_id), 0))
  end
$$;

-- ---------------------------------------------------------------------------
-- Seats
-- ---------------------------------------------------------------------------

-- An org can't hand out more seats than it bought. Locks the org row so two admins can't both take the last seat.
create function public.check_seat()
returns trigger
language plpgsql security definer set search_path = ''
as $$
declare
  v_seats int;
begin
  if new.has_seat and (tg_op = 'INSERT' or not old.has_seat) then
    select seats into v_seats from public.orgs where id = new.org_id for update;
    if (select count(*) from public.org_members
        where org_id = new.org_id and has_seat and user_id <> new.user_id) >= v_seats then
      raise exception 'no_free_seat' using errcode = 'P0001',
        hint = 'Every seat is taken. Add seats first.';
    end if;
    new.seat_assigned_at := now();
  elsif not new.has_seat then
    new.seat_assigned_at := null;
  end if;
  return new;
end
$$;
create trigger org_members_seat before insert or update of has_seat on public.org_members
  for each row execute function public.check_seat();

-- Fewer seats (lowered in Stripe's portal, or a canceled subscription's 0): the seats handed out last go first.
create function public.trim_seats()
returns trigger
language plpgsql security definer set search_path = ''
as $$
begin
  update public.org_members set has_seat = false
  where org_id = new.id and has_seat and user_id in (
    select user_id from public.org_members where org_id = new.id and has_seat
    order by seat_assigned_at desc nulls last offset new.seats
  );
  return new;
end
$$;
create trigger orgs_trim_seats after update of seats on public.orgs
  for each row when (new.seats < old.seats) execute function public.trim_seats();

-- ---------------------------------------------------------------------------
-- Sign-up, and the accounts that exist already
-- ---------------------------------------------------------------------------

-- New users get a personal org (with no seats until they buy one), default rules, and their sign-in email as a
-- verified channel that stays off: email alerts come with a seat.
create or replace function public.handle_new_user()
returns trigger
language plpgsql security definer set search_path = ''
as $$
declare
  v_org uuid;
begin
  insert into public.orgs (name, personal) values ('Personal', true) returning id into v_org;
  insert into public.org_members (org_id, user_id, role) values (v_org, new.id, 'owner');
  insert into public.free_alerts (user_id) values (new.id);
  insert into public.rules (user_id) values (new.id);
  if new.email is not null then
    insert into public.channels (user_id, kind, address, name, verified_at, disabled_at)
      values (new.id, 'email', lower(new.email), 'Account email', now(), now());
  end if;
  return new;
end
$$;

do $$
declare
  v_user record;
  v_org  uuid;
begin
  for v_user in select id from auth.users loop
    insert into public.orgs (name, personal) values ('Personal', true) returning id into v_org;
    insert into public.org_members (org_id, user_id, role) values (v_org, v_user.id, 'owner');
    insert into public.free_alerts (user_id) values (v_user.id);
  end loop;
end
$$;

drop table public.subscriptions;

-- ---------------------------------------------------------------------------
-- Hot path
-- ---------------------------------------------------------------------------

-- As before (20261104010000), plus: without a seat, email channels are left out, and once the free alerts are used up
-- the alert is recorded (so the app lists it) but nothing is sent: status 'no_alerts_left'. The alert isn't counted
-- here; claim_alerts does that when it's sent. `free_left` is null with a seat.
create or replace function public.ingest_event(
  p_token_hash bytea, p_tool text, p_type text, p_project text, p_session_id text, p_session_label text,
  p_turn_id text, p_duration_s int, p_summary text default null, p_app text default null, p_tab text default null,
  p_link text default null)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_rules    public.rules;
  v_event_id uuid;
  v_resolved uuid[] := '{}';
  v_channels jsonb;
  v_note     text;
  v_paid     boolean;
  v_left     int;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if v_machine.last_seen_at is null or v_machine.last_seen_at < now() - interval '5 minutes' then
    update public.machines set last_seen_at = now() where id = v_machine.id;
  end if;

  select note into v_note from public.session_notes
    where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id;

  insert into public.events (user_id, machine_id, tool, type, project, session_id, session_label, turn_id,
                             duration_s, summary, app, tab, link, session_note)
    values (v_machine.user_id, v_machine.id, p_tool, p_type, p_project, p_session_id, p_session_label, p_turn_id,
            p_duration_s, left(p_summary, 200), left(p_app, 40), left(p_tab, 40), p_link, v_note)
    on conflict (machine_id, tool, session_id, turn_id) where session_id is not null and turn_id is not null
      do nothing
    returning id into v_event_id;
  if v_event_id is null then
    return jsonb_build_object('status', 'deduped');
  end if;

  if p_type = 'finished' and p_session_id is not null then
    with r as (
      update public.events set resolved_at = now()
      where machine_id = v_machine.id and tool = p_tool and session_id = p_session_id
        and type = 'needs_input' and resolved_at is null
      returning id
    )
    select coalesce(array_agg(id), '{}') into v_resolved from r;
  end if;

  select * into v_rules from public.rules where user_id = v_machine.user_id;
  if not (p_type = any (coalesce(v_rules.event_types, '{finished,needs_input,failed}')))
     or p_project = any (coalesce(v_rules.muted_projects, '{}'))
     or (p_type = 'finished' and p_duration_s is not null and p_duration_s < coalesce(v_rules.min_duration_s, 0)) then
    return jsonb_build_object('status', 'filtered', 'event_id', v_event_id, 'machine_name', v_machine.name,
                              'user_id', v_machine.user_id, 'resolved_ids', to_jsonb(v_resolved));
  end if;

  v_paid := public.has_seat(v_machine.user_id);
  if not v_paid then
    v_left := public.free_alerts_left(v_machine.user_id, v_machine.id);
    if v_left = 0 and not public.is_test_alert(p_tool, p_project) then
      return jsonb_build_object('status', 'no_alerts_left', 'event_id', v_event_id, 'machine_name', v_machine.name,
                                'user_id', v_machine.user_id, 'resolved_ids', to_jsonb(v_resolved));
    end if;
  end if;

  with sent as (
    update public.channels c set last_used_at = now()
    where c.user_id = v_machine.user_id and c.verified_at is not null and c.opted_out_at is null
      and c.disabled_at is null and p_type = any (c.event_types)
      and (c.kind <> 'imessage' or c.machine_id = v_machine.id)
      and (v_paid or c.kind <> 'email')
    returning c.id, c.kind, c.address
  )
  select coalesce(jsonb_agg(jsonb_build_object('id', id, 'kind', kind, 'address', address)), '[]') into v_channels
    from sent;

  return jsonb_build_object('status', 'accepted', 'event_id', v_event_id, 'machine_name', v_machine.name,
                            'user_id', v_machine.user_id, 'hold_s', coalesce(v_rules.hold_s, 30),
                            'channels', v_channels, 'resolved_ids', to_jsonb(v_resolved), 'session_note', v_note,
                            'free_left', v_left);
end
$$;

-- Called by the Worker just before it sends alerts (after the hold, or at once with no hold): of these, the ones to
-- send, each with how many free alerts its user has left after it (null with a seat, or for a test alert). Resolved
-- alerts are dropped, and so are free ones past the limit. Counting here rather than in ingest_event means an alert
-- answered at the keyboard during its hold never uses a free alert.
create function public.claim_alerts(p_ids uuid[])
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
      insert into public.free_alerts as f (user_id, used) values (v_event.user_id, 1)
        on conflict (user_id) do update set used = f.used + 1
        returning used into v_used;
      v_out := v_out || jsonb_build_object('id', v_event.id, 'free_left', public.free_alert_limit() - v_used);
    end if;
  end loop;
  return v_out;
end
$$;

-- ---------------------------------------------------------------------------
-- Email needs a seat
-- ---------------------------------------------------------------------------

create or replace function public.set_email_alerts(p_on boolean)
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
  if p_on and not public.has_seat(v_uid) then
    raise exception 'email_needs_seat' using errcode = 'P0001',
      hint = 'Email alerts come with a paid seat.';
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
    insert into public.channels (user_id, kind, address, name, verified_at)
      values (v_uid, 'email', v_email, 'Account email', now());
  end if;
  return p_on;
end;
$$;

-- ---------------------------------------------------------------------------
-- Signed-in user RPCs (the app and agent-ping.com/billing)
-- ---------------------------------------------------------------------------

create function public.require_org_role(p_org_id uuid, p_roles text[])
returns public.org_members
language plpgsql stable security definer set search_path = ''
as $$
declare
  v_member public.org_members;
begin
  select * into v_member from public.org_members where org_id = p_org_id and user_id = auth.uid();
  if not found then
    raise exception 'org_not_found' using errcode = 'P0002';
  end if;
  if not (v_member.role = any (p_roles)) then
    raise exception 'not_allowed' using errcode = '42501', hint = 'Only an admin of this organization can do that.';
  end if;
  return v_member;
end
$$;

-- Everything the app and the billing page show about the signed-in user's plan: the seat they hold (if any), their
-- free alerts, and their orgs.
create function public.my_billing()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select jsonb_build_object(
    'has_seat', public.has_seat(auth.uid()),
    'email_on', exists (select 1 from public.channels c join auth.users u on u.id = c.user_id
                        where c.user_id = auth.uid() and c.kind = 'email' and lower(c.address) = lower(u.email)
                          and c.disabled_at is null and c.opted_out_at is null),
    'free_used', coalesce((select used from public.free_alerts where user_id = auth.uid()), 0),
    'free_limit', public.free_alert_limit(),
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

create function public.create_org(p_name text)
returns uuid
language plpgsql security definer set search_path = ''
as $$
declare
  v_org  uuid;
  v_name text := nullif(btrim(p_name), '');
begin
  if auth.uid() is null then
    raise exception 'not_signed_in' using errcode = '42501';
  end if;
  if v_name is null or char_length(v_name) > 80 then
    raise exception 'invalid_name' using errcode = '22023', hint = 'Give the organization a name (up to 80 characters).';
  end if;
  if (select count(*) from public.org_members where user_id = auth.uid() and role = 'owner') >= 10 then
    raise exception 'too_many_orgs' using errcode = 'P0001', hint = 'You can own up to 10 organizations.';
  end if;
  insert into public.orgs (name) values (v_name) returning id into v_org;
  insert into public.org_members (org_id, user_id, role) values (v_org, auth.uid(), 'owner');
  return v_org;
end
$$;

create function public.rename_org(p_org_id uuid, p_name text)
returns void
language plpgsql security definer set search_path = ''
as $$
declare
  v_name text := nullif(btrim(p_name), '');
begin
  perform public.require_org_role(p_org_id, '{owner,admin}');
  if v_name is null or char_length(v_name) > 80 then
    raise exception 'invalid_name' using errcode = '22023', hint = 'Give the organization a name (up to 80 characters).';
  end if;
  update public.orgs set name = v_name, updated_at = now() where id = p_org_id;
end
$$;

-- Admins see who is in the org and who holds a seat. Members don't: it lists email addresses.
create function public.org_members_list(p_org_id uuid)
returns jsonb
language plpgsql stable security definer set search_path = ''
as $$
begin
  perform public.require_org_role(p_org_id, '{owner,admin}');
  return jsonb_build_object(
    'members', coalesce((
      select jsonb_agg(jsonb_build_object('user_id', m.user_id, 'email', u.email, 'role', m.role,
                                          'has_seat', m.has_seat, 'joined_at', m.created_at)
                       order by m.created_at)
      from public.org_members m join auth.users u on u.id = m.user_id where m.org_id = p_org_id), '[]'),
    'invites', coalesce((
      select jsonb_agg(jsonb_build_object('id', i.id, 'email', i.email, 'role', i.role, 'with_seat', i.with_seat,
                                          'expires_at', i.expires_at) order by i.created_at)
      from public.org_invites i where i.org_id = p_org_id and i.accepted_at is null and i.expires_at > now()), '[]'));
end
$$;

create function public.set_member_seat(p_org_id uuid, p_user_id uuid, p_on boolean)
returns void
language plpgsql security definer set search_path = ''
as $$
begin
  perform public.require_org_role(p_org_id, '{owner,admin}');
  update public.org_members set has_seat = p_on where org_id = p_org_id and user_id = p_user_id;
  if not found then
    raise exception 'member_not_found' using errcode = 'P0002';
  end if;
end
$$;

-- Owners make admins and other owners. An org always keeps at least one owner.
create function public.set_member_role(p_org_id uuid, p_user_id uuid, p_role text)
returns void
language plpgsql security definer set search_path = ''
as $$
begin
  perform public.require_org_role(p_org_id, '{owner}');
  if p_role not in ('owner', 'admin', 'member') then
    raise exception 'invalid_role' using errcode = '22023';
  end if;
  if p_role <> 'owner' and not exists (select 1 from public.org_members
       where org_id = p_org_id and role = 'owner' and user_id <> p_user_id) then
    raise exception 'last_owner' using errcode = 'P0001', hint = 'Make someone else an owner first.';
  end if;
  update public.org_members set role = p_role where org_id = p_org_id and user_id = p_user_id;
  if not found then
    raise exception 'member_not_found' using errcode = 'P0002';
  end if;
end
$$;

-- Admins remove members (not owners; an owner steps down first); anyone can leave. Their seat frees up, and they go
-- back to what's left of their free alerts. A personal org can't be left.
create function public.remove_member(p_org_id uuid, p_user_id uuid)
returns void
language plpgsql security definer set search_path = ''
as $$
declare
  v_target public.org_members;
begin
  if p_user_id is distinct from auth.uid() then
    perform public.require_org_role(p_org_id, '{owner,admin}');
  end if;
  select * into v_target from public.org_members where org_id = p_org_id and user_id = p_user_id;
  if not found then
    raise exception 'member_not_found' using errcode = 'P0002';
  end if;
  if (select personal from public.orgs where id = p_org_id) then
    raise exception 'personal_org' using errcode = 'P0001', hint = 'Your personal organization can''t be left.';
  end if;
  if v_target.role = 'owner' and p_user_id is distinct from auth.uid() then
    raise exception 'not_allowed' using errcode = '42501', hint = 'Owners can only leave by themselves.';
  end if;
  if v_target.role = 'owner' and not exists (select 1 from public.org_members
       where org_id = p_org_id and role = 'owner' and user_id <> p_user_id) then
    raise exception 'last_owner' using errcode = 'P0001', hint = 'Make someone else an owner first.';
  end if;
  delete from public.org_members where org_id = p_org_id and user_id = p_user_id;
end
$$;

create function public.cancel_org_invite(p_invite_id uuid)
returns void
language plpgsql security definer set search_path = ''
as $$
declare
  v_org uuid;
begin
  select org_id into v_org from public.org_invites where id = p_invite_id and accepted_at is null;
  if not found then
    raise exception 'invite_not_found' using errcode = 'P0002';
  end if;
  perform public.require_org_role(v_org, '{owner,admin}');
  delete from public.org_invites where id = p_invite_id;
end
$$;

-- What an invite link is for, so the page can say "Join Acme" before the person signs in. Says nothing about who
-- was invited.
create function public.org_invite_info(p_secret text)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select coalesce((
    select jsonb_build_object('status', 'open', 'org_name', o.name, 'with_seat', i.with_seat)
    from public.org_invites i join public.orgs o on o.id = i.org_id
    where i.secret_hash = sha256(convert_to(p_secret, 'UTF8')) and i.accepted_at is null and i.expires_at > now()
  ), jsonb_build_object('status', 'expired'))
$$;

-- Accept an invite: only the address it was sent to can. Joins with a seat if the invite came with one and one is
-- free; otherwise joins without, and an admin can assign one later.
create function public.accept_org_invite(p_secret text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_invite public.org_invites;
  v_email  text;
  v_seat   boolean;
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

  v_seat := false;
  if v_invite.with_seat then
    begin
      update public.org_members set has_seat = true where org_id = v_invite.org_id and user_id = auth.uid();
      v_seat := true;
    exception when sqlstate 'P0001' then
      v_seat := false;                               -- no free seat; joined without one
    end;
  end if;
  return jsonb_build_object('org_id', v_invite.org_id,
                            'org_name', (select name from public.orgs where id = v_invite.org_id),
                            'has_seat', (select has_seat from public.org_members
                                         where org_id = v_invite.org_id and user_id = auth.uid()));
end
$$;

-- ---------------------------------------------------------------------------
-- Worker (service role) RPCs: invites and Stripe
-- ---------------------------------------------------------------------------

-- The Worker checked the user's session; this checks their role in the org and returns the org's billing state.
create function public.org_for_admin(p_user_id uuid, p_org_id uuid)
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select jsonb_build_object('org_id', o.id, 'name', o.name, 'role', m.role, 'paid', public.org_is_paid(o),
                            'status', o.status, 'seats', o.seats,
                            'seats_used', (select count(*) from public.org_members s where s.org_id = o.id and s.has_seat),
                            'stripe_customer_id', o.stripe_customer_id,
                            'stripe_subscription_id', o.stripe_subscription_id,
                            'email', (select email from auth.users where id = p_user_id))
  from public.org_members m join public.orgs o on o.id = m.org_id
  where m.org_id = p_org_id and m.user_id = p_user_id and m.role in ('owner', 'admin')
$$;

-- Stores a new invite's secret hash (the Worker emails the secret). Re-inviting an address replaces its open invite.
-- At most 50 invites per org per day.
create function public.create_org_invite(p_user_id uuid, p_org_id uuid, p_email text, p_role text, p_with_seat boolean,
                                         p_secret_hash bytea)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_email text := lower(btrim(p_email));
begin
  if not exists (select 1 from public.org_members
                 where org_id = p_org_id and user_id = p_user_id and role in ('owner', 'admin')) then
    return jsonb_build_object('status', 'not_allowed');
  end if;
  if v_email !~* '^[^@\s]+@[^@\s]+\.[^@\s]+$' or p_role not in ('admin', 'member') then
    return jsonb_build_object('status', 'invalid');
  end if;
  if (select personal from public.orgs where id = p_org_id) then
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
  insert into public.org_invites (org_id, email, role, with_seat, secret_hash, invited_by)
    values (p_org_id, v_email, p_role, p_with_seat, p_secret_hash, p_user_id);
  return jsonb_build_object('status', 'created', 'org_name', (select name from public.orgs where id = p_org_id),
                            'invited_by', (select email from auth.users where id = p_user_id));
end
$$;

create function public.set_org_stripe_customer(p_org_id uuid, p_customer_id text)
returns void
language sql security definer set search_path = ''
as $$
  update public.orgs set stripe_customer_id = p_customer_id, updated_at = now()
  where id = p_org_id and stripe_customer_id is null
$$;

-- The Stripe webhook (and the seats route) report a subscription's state. A comped org keeps its status.
create function public.sync_org_subscription(p_org_id uuid, p_customer_id text, p_subscription_id text, p_status text,
                                             p_seats int, p_interval text, p_period_end timestamptz)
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
  return jsonb_build_object('status', 'synced');
end
$$;

-- ---------------------------------------------------------------------------
-- Deleting an account
-- ---------------------------------------------------------------------------

-- An org still being billed needs an owner, so its last owner cancels or hands it over first. Orgs the user leaves
-- with no members go with the account; others pass to whoever joined first.
create or replace function public.delete_account()
returns void
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid uuid := auth.uid();
begin
  if v_uid is null then
    raise exception 'not_signed_in' using errcode = '42501';
  end if;
  if exists (
    select 1 from public.org_members m join public.orgs o on o.id = m.org_id
    where m.user_id = v_uid and m.role = 'owner' and o.status in ('active', 'trialing', 'past_due', 'unpaid')
      and not exists (select 1 from public.org_members x where x.org_id = o.id and x.role = 'owner' and x.user_id <> v_uid)
  ) then
    raise exception 'owns_paid_org' using errcode = 'P0001',
      hint = 'Cancel your subscription at agent-ping.com/billing (or make someone else an owner) first.';
  end if;
  -- Orgs it leaves without an owner get one: whoever joined first.
  update public.org_members m set role = 'owner'
  from (select distinct on (x.org_id) x.org_id, x.user_id from public.org_members x
        where x.user_id <> v_uid
          and exists (select 1 from public.org_members me
                      where me.org_id = x.org_id and me.user_id = v_uid and me.role = 'owner')
          and not exists (select 1 from public.org_members o
                          where o.org_id = x.org_id and o.role = 'owner' and o.user_id <> v_uid)
        order by x.org_id, x.created_at) heir
  where m.org_id = heir.org_id and m.user_id = heir.user_id;
  delete from public.orgs o
    where exists (select 1 from public.org_members m where m.org_id = o.id and m.user_id = v_uid)
      and not exists (select 1 from public.org_members m where m.org_id = o.id and m.user_id <> v_uid);
  delete from auth.users where id = v_uid;
end;
$$;

-- ---------------------------------------------------------------------------
-- Privileges
-- ---------------------------------------------------------------------------

revoke execute on function public.free_alert_limit(), public.org_is_paid(public.orgs), public.has_seat(uuid),
  public.is_test_alert(text, text), public.free_alerts_left(uuid, uuid), public.check_seat(), public.trim_seats(),
  public.claim_alerts(uuid[]), public.require_org_role(uuid, text[]), public.my_billing(), public.create_org(text),
  public.rename_org(uuid, text), public.org_members_list(uuid), public.set_member_seat(uuid, uuid, boolean),
  public.set_member_role(uuid, uuid, text), public.remove_member(uuid, uuid), public.cancel_org_invite(uuid),
  public.org_invite_info(text), public.accept_org_invite(text), public.org_for_admin(uuid, uuid),
  public.create_org_invite(uuid, uuid, text, text, boolean, bytea), public.set_org_stripe_customer(uuid, text),
  public.sync_org_subscription(uuid, text, text, text, int, text, timestamptz)
  from public, anon, authenticated;

grant execute on function public.my_billing(), public.create_org(text), public.rename_org(uuid, text),
  public.org_members_list(uuid), public.set_member_seat(uuid, uuid, boolean), public.set_member_role(uuid, uuid, text),
  public.remove_member(uuid, uuid), public.cancel_org_invite(uuid), public.accept_org_invite(text)
  to authenticated;
grant execute on function public.org_invite_info(text) to anon, authenticated;
grant execute on function public.has_seat(uuid), public.claim_alerts(uuid[]), public.org_for_admin(uuid, uuid),
  public.create_org_invite(uuid, uuid, text, text, boolean, bytea), public.set_org_stripe_customer(uuid, text),
  public.sync_org_subscription(uuid, text, text, text, int, text, timestamptz)
  to service_role;
