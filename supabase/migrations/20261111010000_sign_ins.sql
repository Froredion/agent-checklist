-- Where the account is signed in (docs/PLAN.md §6).
-- Until now the app listed computers (agentping's machine tokens) and phones that get push, but not the sign-ins
-- themselves: a desktop app, a browser, or a phone with notifications off had full access to the account and showed
-- nowhere. Supabase keeps one auth.sessions row per sign-in; this adds what each app says about itself, lists both
-- together, and ends a sign-in from another device.
--
-- A desktop app sends the same machine_key agentping does (a hash of the computer's hardware id), so a sign-in can be
-- matched to a row in Computers. Clients can't read machines.machine_key, so a sign-in can't claim to be a computer
-- it isn't on just by holding the account.

create table public.sign_ins (
  session_id   uuid primary key references auth.sessions (id) on delete cascade,
  user_id      uuid not null references auth.users (id) on delete cascade,
  kind         text not null check (kind in ('ios', 'android', 'desktop', 'web')),
  name         text check (char_length(name) <= 64),
  os           text check (char_length(os) <= 32),
  app_version  text check (char_length(app_version) <= 32),
  machine_key  text check (char_length(machine_key) between 16 and 128),
  channel_id   uuid references public.channels (id) on delete set null,  -- a phone's push channel
  created_at   timestamptz not null default now(),
  last_seen_at timestamptz not null default now()
);
create index sign_ins_user_id_idx on public.sign_ins (user_id);

-- RPCs only.
alter table public.sign_ins enable row level security;
revoke all on public.sign_ins from public, anon, authenticated;

-- The session this request is signed in with. Null for anything that isn't a user's own token.
create function public.current_session_id()
returns uuid
language sql stable set search_path = ''
as $$
  select case when (auth.jwt() ->> 'session_id') ~ '^[0-9a-fA-F-]{36}$' then (auth.jwt() ->> 'session_id')::uuid end
$$;

-- The app calls this on every start. What kind of app it is and which computer it's on are kept from the first
-- call: a sign-in doesn't turn into another device later.
create function public.register_sign_in(
  p_kind text, p_name text, p_os text, p_app_version text, p_machine_key text default null,
  p_channel_id uuid default null
)
returns void
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid     uuid := auth.uid();
  v_sid     uuid := public.current_session_id();
  v_key     text := case when char_length(p_machine_key) between 16 and 128 then p_machine_key end;
  v_channel uuid;
begin
  if v_uid is null or v_sid is null
     or not exists (select 1 from auth.sessions s where s.id = v_sid and s.user_id = v_uid) then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  if p_kind is null or p_kind not in ('ios', 'android', 'desktop', 'web') then
    raise exception 'invalid_kind' using errcode = 'P0001';
  end if;
  select c.id into v_channel from public.channels c
    where c.id = p_channel_id and c.user_id = v_uid and c.kind = 'expo';

  insert into public.sign_ins as si (session_id, user_id, kind, name, os, app_version, machine_key, channel_id)
    values (v_sid, v_uid, p_kind, left(nullif(btrim(p_name), ''), 64), left(nullif(btrim(p_os), ''), 32),
            left(nullif(btrim(p_app_version), ''), 32), v_key, v_channel)
  on conflict (session_id) do update
    set name = coalesce(excluded.name, si.name),
        os = coalesce(excluded.os, si.os),
        app_version = coalesce(excluded.app_version, si.app_version),
        machine_key = coalesce(si.machine_key, excluded.machine_key),
        channel_id = coalesce(excluded.channel_id, si.channel_id),
        last_seen_at = now();
end
$$;

-- Every sign-in on the account, this one first. One the app never described (a browser on agent-ping.com, an app
-- from before this) still shows, with only what Supabase recorded: when, the user agent and the IP address.
create function public.my_sign_ins()
returns table (
  id uuid, current boolean, kind text, name text, os text, app_version text, user_agent text, ip text,
  signed_in_at timestamptz, last_active_at timestamptz, machine_id uuid, machine_name text, gets_alerts boolean
)
language sql stable security definer set search_path = ''
as $$
  select s.id,
         coalesce(s.id = public.current_session_id(), false),
         si.kind, si.name, si.os, si.app_version,
         left(s.user_agent, 300),
         host(s.ip),
         s.created_at,
         greatest(s.created_at, s.updated_at, s.refreshed_at at time zone 'utc', si.last_seen_at),
         m.id, m.name,
         exists (select 1 from public.channels c
                   where c.id = si.channel_id and c.disabled_at is null and c.opted_out_at is null)
    from auth.sessions s
    left join public.sign_ins si on si.session_id = s.id
    left join lateral (
      select m.id, m.name from public.machines m
        where m.user_id = s.user_id and m.machine_key = si.machine_key and m.revoked_at is null
        limit 1
    ) m on true
    where s.user_id = auth.uid()
      and (s.not_after is null or s.not_after > now())
    order by 2 desc, 10 desc
    limit 100
$$;

-- Sign another device out. Its refresh token dies with the session, so it can't get a new access token, and the one
-- it holds is refused from now on (check_session, the next migration). A phone's push channel goes too, or it would
-- keep getting alerts while signed out.
create function public.end_sign_in(p_session_id uuid)
returns boolean
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid uuid := auth.uid();
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  delete from public.channels c
    using public.sign_ins si
    where si.session_id = p_session_id and si.user_id = v_uid and c.id = si.channel_id and c.user_id = v_uid;
  delete from auth.sessions s where s.id = p_session_id and s.user_id = v_uid;
  return found;
end
$$;

-- Sign out everywhere but here. Every phone's push channel goes except this one's: a phone on an app from before
-- sign-ins were recorded has a channel that's linked to no sign-in, and must not keep getting alerts either.
create function public.end_other_sign_ins()
returns integer
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid   uuid := auth.uid();
  v_sid   uuid := public.current_session_id();
  v_count integer;
begin
  if v_uid is null or v_sid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  delete from public.channels c
    where c.user_id = v_uid and c.kind = 'expo'
      and c.id is distinct from (select si.channel_id from public.sign_ins si where si.session_id = v_sid);
  delete from auth.sessions s where s.user_id = v_uid and s.id <> v_sid;
  get diagnostics v_count = row_count;
  return v_count;
end
$$;

revoke execute on function public.current_session_id() from public, anon;
revoke execute on function public.register_sign_in(text, text, text, text, text, uuid) from public, anon;
revoke execute on function public.my_sign_ins() from public, anon;
revoke execute on function public.end_sign_in(uuid) from public, anon;
revoke execute on function public.end_other_sign_ins() from public, anon;
grant execute on function public.current_session_id() to authenticated;
grant execute on function public.register_sign_in(text, text, text, text, text, uuid) to authenticated;
grant execute on function public.my_sign_ins() to authenticated;
grant execute on function public.end_sign_in(uuid) to authenticated;
grant execute on function public.end_other_sign_ins() to authenticated;
