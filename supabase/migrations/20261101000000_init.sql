-- Phase 1 schema: machines, channels, subscriptions, rules, events, device-code login.
-- See docs/PLAN.md §4 (channels), §6–7 and §10. Every table has RLS; clients only ever see their own rows,
-- and anything that issues credentials or changes billing runs as the service role.

-- ---------------------------------------------------------------------------
-- Tables
-- ---------------------------------------------------------------------------

create table public.machines (
  id            uuid primary key default gen_random_uuid(),
  user_id       uuid not null references auth.users on delete cascade,
  name          text not null check (char_length(name) between 1 and 64),
  hostname      text check (char_length(hostname) <= 255),
  platform      text not null check (platform in ('darwin', 'windows', 'linux')),
  token_hash    bytea not null unique,          -- sha256(machine token); the token itself is never stored
  token_prefix  text not null,                  -- first characters of the token, for display
  last_seen_at  timestamptz,
  revoked_at    timestamptz,
  created_at    timestamptz not null default now()
);
create index machines_user_id_idx on public.machines (user_id);

-- Where alerts go. Email, WhatsApp and iMessage first; app push kinds arrive in phase 4.
-- Nothing is ever sent to a channel until verified_at is set, and clients can't set it themselves.
create table public.channels (
  id            uuid primary key default gen_random_uuid(),
  user_id       uuid not null default auth.uid() references auth.users on delete cascade,
  kind          text not null check (kind in ('email', 'whatsapp', 'imessage', 'expo', 'apns', 'fcm', 'ws')),
  address       text check (char_length(address) <= 512),   -- email, E.164 number, iMessage handle, push token
  machine_id    uuid references public.machines on delete cascade,  -- iMessage: the Mac that sends it
  name          text not null check (char_length(name) between 1 and 64),
  event_types   text[] not null default '{finished,needs_input,failed}'
                check (event_types <@ '{finished,needs_input,failed}'),
  public_key    bytea,                          -- app channels, for E2E encryption (v2)
  verified_at   timestamptz,
  opted_out_at  timestamptz,
  disabled_at   timestamptz,
  last_used_at  timestamptz,
  created_at    timestamptz not null default now(),
  check ((kind = 'ws') = (address is null)),
  check (kind <> 'email' or address ~* '^[^@\s]+@[^@\s]+\.[^@\s]+$'),
  check (kind <> 'whatsapp' or address ~ '^\+[1-9][0-9]{6,14}$'),
  check (kind <> 'imessage' or (machine_id is not null and
         (address ~ '^\+[1-9][0-9]{6,14}$' or address ~* '^[^@\s]+@[^@\s]+\.[^@\s]+$')))
);
create index channels_user_id_idx on public.channels (user_id);
create unique index channels_user_kind_address_idx on public.channels (user_id, kind, lower(address))
  where address is not null;
create unique index channels_push_token_idx on public.channels (kind, address) where kind in ('expo', 'apns', 'fcm');

-- One-time verification secrets (email link tokens, WhatsApp/iMessage codes), hashed.
create table public.channel_verifications (
  id           uuid primary key default gen_random_uuid(),
  channel_id   uuid not null references public.channels on delete cascade,
  secret_hash  bytea not null unique,           -- sha256(secret)
  attempts     int not null default 0,
  created_at   timestamptz not null default now(),
  expires_at   timestamptz not null,
  used_at      timestamptz
);
create index channel_verifications_channel_idx on public.channel_verifications (channel_id);

-- Messages sent per user, per channel kind, per calendar month (UTC). Drives the WhatsApp allowance.
create table public.channel_usage (
  user_id  uuid not null references auth.users on delete cascade,
  kind     text not null,
  period   date not null,                       -- first day of the month
  count    int not null default 0,
  primary key (user_id, kind, period)
);

create table public.subscriptions (
  user_id                uuid primary key references auth.users on delete cascade,
  stripe_customer_id     text unique,
  stripe_subscription_id text unique,
  plan                   text not null default 'free' check (plan in ('free', 'pro')),
  status                 text not null default 'active'
                         check (status in ('trialing', 'active', 'past_due', 'canceled')),
  trial_ends_at          timestamptz,
  current_period_end     timestamptz,
  updated_at             timestamptz not null default now()
);

create table public.rules (
  user_id          uuid primary key references auth.users on delete cascade,
  min_duration_s   int not null default 30 check (min_duration_s between 0 and 86400),
  quiet_hours      jsonb,                       -- {"tz":"Asia/Manila","from":"23:00","to":"08:00"}
  muted_projects   text[] not null default '{}',
  event_types      text[] not null default '{finished,needs_input,failed}'
);

create table public.events (
  id          uuid primary key default gen_random_uuid(),
  user_id     uuid not null references auth.users on delete cascade,
  machine_id  uuid not null references public.machines on delete cascade,
  tool        text not null,
  type        text not null check (type in ('finished', 'needs_input', 'failed')),
  project     text,
  session_id  text,                             -- tells apart sessions in the same project on one machine
  session_label text,                           -- session title or first prompt, <= 60 chars; off if the user opts out
  turn_id     text,
  duration_s  int,
  payload     bytea,                            -- ciphertext once E2E is on
  created_at  timestamptz not null default now()
);
create index events_user_created_idx on public.events (user_id, created_at desc);
-- A hook and the backup watcher may both report one turn; the second insert is a no-op.
create unique index events_dedupe_idx on public.events (machine_id, tool, session_id, turn_id)
  where session_id is not null and turn_id is not null;

-- Device-code login (like `gh auth login`): the CLI holds device_code, the human types user_code in the browser.
create table public.device_codes (
  id                uuid primary key default gen_random_uuid(),
  device_code_hash  bytea not null unique,
  user_code         text not null unique check (user_code ~ '^[A-Z0-9]{4}-[A-Z0-9]{4}$'),
  hostname          text check (char_length(hostname) <= 255),
  platform          text not null check (platform in ('darwin', 'windows', 'linux')),
  status            text not null default 'pending' check (status in ('pending', 'approved', 'denied', 'consumed')),
  user_id           uuid references auth.users on delete cascade,
  machine_name      text check (char_length(machine_name) between 1 and 64),
  machine_id        uuid references public.machines on delete set null,
  created_at        timestamptz not null default now(),
  expires_at        timestamptz not null default now() + interval '15 minutes',
  last_polled_at    timestamptz
);

-- ---------------------------------------------------------------------------
-- Privileges: start from nothing, grant only what clients need.
-- ---------------------------------------------------------------------------

revoke all on public.machines, public.channels, public.channel_verifications, public.channel_usage,
  public.subscriptions, public.rules, public.events, public.device_codes from anon, authenticated;

grant select (id, user_id, name, hostname, platform, token_prefix, last_seen_at, revoked_at, created_at)
  on public.machines to authenticated;               -- token_hash stays hidden
grant update (name, revoked_at) on public.machines to authenticated;
grant delete on public.machines to authenticated;

grant select, delete on public.channels to authenticated;
grant insert (kind, address, machine_id, name, event_types, public_key) on public.channels to authenticated;
grant update (name, event_types, public_key, disabled_at) on public.channels to authenticated;  -- address is fixed
grant select on public.channel_usage to authenticated;
-- channel_verifications: no client access; only the RPCs below touch it.

grant select on public.subscriptions to authenticated;   -- written only by the Stripe webhook (service role)
grant select, update on public.rules to authenticated;
grant select on public.events to authenticated;
-- device_codes: no client access at all; only the RPCs below touch it.

alter table public.machines      enable row level security;
alter table public.channels      enable row level security;
alter table public.channel_verifications enable row level security;
alter table public.channel_usage enable row level security;
alter table public.subscriptions enable row level security;
alter table public.rules         enable row level security;
alter table public.events        enable row level security;
alter table public.device_codes  enable row level security;

create policy "own machines" on public.machines for all to authenticated
  using (user_id = (select auth.uid())) with check (user_id = (select auth.uid()));
create policy "own channels" on public.channels for all to authenticated
  using (user_id = (select auth.uid())) with check (user_id = (select auth.uid()));
create policy "own usage" on public.channel_usage for select to authenticated
  using (user_id = (select auth.uid()));
create policy "own subscription" on public.subscriptions for select to authenticated
  using (user_id = (select auth.uid()));
create policy "own rules" on public.rules for all to authenticated
  using (user_id = (select auth.uid())) with check (user_id = (select auth.uid()));
create policy "own events" on public.events for select to authenticated
  using (user_id = (select auth.uid()));

-- ---------------------------------------------------------------------------
-- Plans and limits (docs/PLAN.md §9)
-- ---------------------------------------------------------------------------

-- Effective plan: Pro while trialing, active, or within 7 days of a failed payment; otherwise Free.
create function public.effective_plan(p_user_id uuid)
returns text
language sql stable security definer set search_path = ''
as $$
  select coalesce((
    select case
      when s.plan = 'pro' and s.status = 'active' then 'pro'
      when s.status = 'trialing' and s.trial_ends_at > now() then 'pro'
      when s.plan = 'pro' and s.status = 'past_due' and s.current_period_end + interval '7 days' > now() then 'pro'
      else 'free'
    end
    from public.subscriptions s where s.user_id = p_user_id
  ), 'free')
$$;

-- Limits per plan; null means unlimited.
--   machines           source machines
--   email, whatsapp,   channels of that kind ('app' covers expo/apns/fcm/ws, phase 4)
--   imessage, app
--   whatsapp_messages  WhatsApp sends per calendar month (Meta charges per message; docs/PLAN.md §4.2)
create function public.plan_limit(p_plan text, p_resource text)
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
      when 'app' then 2
      else null end
  end
$$;

create function public.channel_limit_key(p_kind text)
returns text
language sql immutable set search_path = ''
as $$
  select case when p_kind in ('expo', 'apns', 'fcm', 'ws') then 'app' else p_kind end
$$;

create function public.check_new_channel()
returns trigger
language plpgsql security definer set search_path = ''
as $$
declare
  v_key   text := public.channel_limit_key(new.kind);
  v_limit int := public.plan_limit(public.effective_plan(new.user_id), v_key);
begin
  if new.machine_id is not null and not exists (
    select 1 from public.machines m where m.id = new.machine_id and m.user_id = new.user_id
  ) then
    raise exception 'machine_not_found' using errcode = 'P0001';
  end if;

  if v_limit is not null and (
    select count(*) from public.channels c
    where c.user_id = new.user_id and public.channel_limit_key(c.kind) = v_key and c.disabled_at is null
  ) >= v_limit then
    raise exception 'channel_limit_reached' using errcode = 'P0001',
      hint = case when v_limit = 0 then initcap(v_key) || ' is a Pro feature.'
                  else 'Your plan allows ' || v_limit || ' ' || v_key || ' channel(s).' end;
  end if;

  -- WhatsApp costs us per message: default it to the events that need attention.
  if new.kind = 'whatsapp' and new.event_types = '{finished,needs_input,failed}' then
    new.event_types := '{needs_input,failed}';
  end if;
  return new;
end
$$;
create trigger channels_check before insert on public.channels
  for each row execute function public.check_new_channel();

-- New users get a 14-day Pro trial, default rules, and their sign-in email as a verified channel
-- (signing in through the magic link already proved they own it).
create function public.handle_new_user()
returns trigger
language plpgsql security definer set search_path = ''
as $$
begin
  insert into public.subscriptions (user_id, plan, status, trial_ends_at)
    values (new.id, 'free', 'trialing', now() + interval '14 days');
  insert into public.rules (user_id) values (new.id);
  if new.email is not null then
    insert into public.channels (user_id, kind, address, name, verified_at)
      values (new.id, 'email', lower(new.email), 'Account email', now());
  end if;
  return new;
end
$$;
create trigger on_auth_user_created after insert on auth.users
  for each row execute function public.handle_new_user();

-- ---------------------------------------------------------------------------
-- Device-code login RPCs
-- ---------------------------------------------------------------------------

-- Called by the signed-in human from the /activate page. Checks the machine limit here so the
-- person sees the upgrade prompt in the browser rather than as a CLI failure.
create function public.approve_device_code(p_user_code text, p_machine_name text)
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
    select count(*) from public.machines m where m.user_id = v_uid and m.revoked_at is null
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

-- Called by the Worker (service role) when the CLI polls with an approved device code.
-- Creates the machine with the token hash the Worker generated and marks the code used, atomically.
create function public.consume_device_code(p_device_code_hash bytea, p_token_hash bytea, p_token_prefix text)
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
  if v_code.status <> 'approved' then
    return jsonb_build_object('status', v_code.status);   -- pending | denied | consumed
  end if;

  insert into public.machines (user_id, name, hostname, platform, token_hash, token_prefix)
    values (v_code.user_id, v_code.machine_name, v_code.hostname, v_code.platform, p_token_hash, p_token_prefix)
    returning * into v_machine;
  update public.device_codes set status = 'consumed', machine_id = v_machine.id where id = v_code.id;

  return jsonb_build_object('status', 'approved', 'machine_id', v_machine.id, 'user_id', v_machine.user_id,
                            'machine_name', v_machine.name);
end
$$;

-- ---------------------------------------------------------------------------
-- Channel verification RPCs
-- ---------------------------------------------------------------------------

-- Worker (service role): store a new hashed secret before sending the link/code. Limited to 5 sends per channel
-- per hour so nobody can use us to flood a stranger's inbox or phone.
create function public.start_channel_verification(p_channel_id uuid, p_secret_hash bytea, p_ttl interval)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_channel public.channels;
begin
  select * into v_channel from public.channels where id = p_channel_id for update;
  if not found or v_channel.disabled_at is not null then
    return jsonb_build_object('status', 'not_found');
  end if;
  if v_channel.verified_at is not null then
    return jsonb_build_object('status', 'already_verified');
  end if;
  if (select count(*) from public.channel_verifications
      where channel_id = p_channel_id and created_at > now() - interval '1 hour') >= 5 then
    return jsonb_build_object('status', 'rate_limited');
  end if;

  update public.channel_verifications set used_at = now() where channel_id = p_channel_id and used_at is null;
  insert into public.channel_verifications (channel_id, secret_hash, expires_at)
    values (p_channel_id, p_secret_hash, now() + p_ttl);

  return jsonb_build_object('status', 'sent', 'kind', v_channel.kind, 'address', v_channel.address,
                            'user_id', v_channel.user_id, 'machine_id', v_channel.machine_id);
end
$$;

-- Signed-in user: submit a code (WhatsApp / iMessage). Returns a status instead of raising so the
-- attempt counter is kept on a wrong code. Five wrong tries burn the code.
create function public.confirm_channel_code(p_channel_id uuid, p_code text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_ver public.channel_verifications;
begin
  if not exists (select 1 from public.channels c where c.id = p_channel_id and c.user_id = auth.uid()) then
    return jsonb_build_object('status', 'not_found');
  end if;

  select * into v_ver from public.channel_verifications
    where channel_id = p_channel_id and used_at is null and expires_at > now()
    order by created_at desc limit 1
    for update;
  if not found then
    return jsonb_build_object('status', 'expired');
  end if;

  if v_ver.secret_hash <> sha256(convert_to(btrim(p_code), 'UTF8')) then
    update public.channel_verifications
      set attempts = attempts + 1, used_at = case when attempts + 1 >= 5 then now() end
      where id = v_ver.id;
    return jsonb_build_object('status', 'wrong_code', 'attempts_left', greatest(0, 4 - v_ver.attempts));
  end if;

  update public.channel_verifications set used_at = now() where id = v_ver.id;
  update public.channels set verified_at = now() where id = p_channel_id;
  return jsonb_build_object('status', 'verified');
end
$$;

-- Worker (service role): an email verification link was opened.
create function public.confirm_channel_link(p_secret_hash bytea)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_ver public.channel_verifications;
begin
  select * into v_ver from public.channel_verifications
    where secret_hash = p_secret_hash and used_at is null and expires_at > now()
    for update;
  if not found then
    return jsonb_build_object('status', 'expired');
  end if;
  update public.channel_verifications set used_at = now() where id = v_ver.id;
  update public.channels set verified_at = now() where id = v_ver.channel_id;
  return jsonb_build_object('status', 'verified', 'channel_id', v_ver.channel_id);
end
$$;

-- Worker (service role): count a send against this month's allowance. Atomic: returns allowed=false, and
-- counts nothing, once the plan's limit is reached. Kinds without a limit are always allowed.
create function public.record_channel_usage(p_user_id uuid, p_kind text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_limit  int := public.plan_limit(public.effective_plan(p_user_id), p_kind || '_messages');
  v_period date := date_trunc('month', now() at time zone 'utc')::date;
  v_count  int;
begin
  if v_limit = 0 then
    return jsonb_build_object('allowed', false, 'limit', 0);
  end if;

  insert into public.channel_usage as u (user_id, kind, period, count)
    values (p_user_id, p_kind, v_period, 1)
    on conflict (user_id, kind, period) do update set count = u.count + 1
      where v_limit is null or u.count < v_limit
    returning count into v_count;

  if v_count is null then
    return jsonb_build_object('allowed', false, 'limit', v_limit);
  end if;
  return jsonb_build_object('allowed', true, 'count', v_count, 'limit', v_limit);
end
$$;

-- Retention: 24h of history on Free, 30 days on Pro. Run from a scheduled Worker.
create function public.purge_old_events()
returns int
language sql security definer set search_path = ''
as $$
  with deleted as (
    delete from public.events e
    where e.created_at < now() - case when public.effective_plan(e.user_id) = 'pro'
                                      then interval '30 days' else interval '24 hours' end
    returning 1
  )
  select count(*)::int from deleted
$$;

-- Hot path, called by the Worker for every event: authenticate the machine token, record the event (once per
-- turn), apply the user's rules, and return the verified channels it should go to. One round trip.
create function public.ingest_event(
  p_token_hash bytea, p_tool text, p_type text, p_project text, p_session_id text, p_session_label text,
  p_turn_id text, p_duration_s int)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine  public.machines;
  v_rules    public.rules;
  v_event_id uuid;
  v_channels jsonb;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  if v_machine.last_seen_at is null or v_machine.last_seen_at < now() - interval '5 minutes' then
    update public.machines set last_seen_at = now() where id = v_machine.id;
  end if;

  insert into public.events (user_id, machine_id, tool, type, project, session_id, session_label, turn_id,
                             duration_s)
    values (v_machine.user_id, v_machine.id, p_tool, p_type, p_project, p_session_id, p_session_label, p_turn_id,
            p_duration_s)
    on conflict (machine_id, tool, session_id, turn_id) where session_id is not null and turn_id is not null
      do nothing
    returning id into v_event_id;
  if v_event_id is null then
    return jsonb_build_object('status', 'deduped');
  end if;

  select * into v_rules from public.rules where user_id = v_machine.user_id;
  if not (p_type = any (coalesce(v_rules.event_types, '{finished,needs_input,failed}')))
     or p_project = any (coalesce(v_rules.muted_projects, '{}'))
     or (p_type = 'finished' and p_duration_s is not null and p_duration_s < coalesce(v_rules.min_duration_s, 0)) then
    return jsonb_build_object('status', 'filtered', 'event_id', v_event_id, 'machine_name', v_machine.name);
  end if;

  with sent as (
    update public.channels c set last_used_at = now()
    where c.user_id = v_machine.user_id and c.verified_at is not null and c.opted_out_at is null
      and c.disabled_at is null and p_type = any (c.event_types)
      and (c.kind <> 'imessage' or c.machine_id = v_machine.id)
    returning c.id, c.kind, c.address
  )
  select coalesce(jsonb_agg(jsonb_build_object('id', id, 'kind', kind, 'address', address)), '[]') into v_channels
    from sent;

  return jsonb_build_object('status', 'accepted', 'event_id', v_event_id, 'machine_name', v_machine.name,
                            'channels', v_channels);
end
$$;

revoke execute on function public.effective_plan(uuid), public.plan_limit(text, text),
  public.channel_limit_key(text), public.check_new_channel(), public.handle_new_user(),
  public.approve_device_code(text, text), public.consume_device_code(bytea, bytea, text),
  public.start_channel_verification(uuid, bytea, interval), public.confirm_channel_code(uuid, text),
  public.confirm_channel_link(bytea), public.record_channel_usage(uuid, text), public.purge_old_events(),
  public.ingest_event(bytea, text, text, text, text, text, text, int)
  from public, anon, authenticated;
grant execute on function public.approve_device_code(text, text), public.confirm_channel_code(uuid, text)
  to authenticated;
grant execute on function public.effective_plan(uuid), public.consume_device_code(bytea, bytea, text),
  public.start_channel_verification(uuid, bytea, interval), public.confirm_channel_link(bytea),
  public.record_channel_usage(uuid, text), public.purge_old_events(),
  public.ingest_event(bytea, text, text, text, text, text, text, int) to service_role;
