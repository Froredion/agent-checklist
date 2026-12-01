-- Free seats for life, for the maintainer and contributors (docs/PLAN.md §10). A comp is granted to an email address:
-- the account's personal org becomes 'comped' with a seat for its owner, which Stripe syncing never overwrites. An
-- address with no account yet gets the seat when it signs up, which is safe because signing in proves the address
-- (an emailed code). Granted and revoked only with the service role, from the SQL editor:
--   select grant_comp('dev@example.com', 'contributor: PR #12');
--   select revoke_comp('dev@example.com');

create table public.comps (
  email       text primary key check (email = lower(email) and email ~* '^[^@\s]+@[^@\s]+\.[^@\s]+$'),
  reason      text not null check (char_length(reason) between 1 and 200),
  user_id     uuid references auth.users on delete set null,  -- the account it went to, once there is one
  granted_at  timestamptz not null default now(),
  revoked_at  timestamptz
);

revoke all on public.comps from anon, authenticated;
alter table public.comps enable row level security;

-- Comps a user's personal org. Refuses one still billed by Stripe: that subscription would keep charging them.
create function public.apply_comp(p_user_id uuid)
returns text
language plpgsql security definer set search_path = ''
as $$
declare
  v_org public.orgs;
begin
  select o.* into v_org from public.orgs o join public.org_members m on m.org_id = o.id
  where m.user_id = p_user_id and m.role = 'owner' and o.personal
  for update of o;
  if not found then
    return 'no_personal_org';
  end if;
  if v_org.status in ('active', 'trialing', 'past_due', 'unpaid') then
    return 'has_subscription';
  end if;
  update public.orgs set status = 'comped', seats = greatest(seats, 1), updated_at = now() where id = v_org.id;
  update public.org_members set has_seat = true where org_id = v_org.id and user_id = p_user_id and not has_seat;
  return 'comped';
end
$$;

create function public.grant_comp(p_email text, p_reason text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_email  text := lower(trim(p_email));
  v_user   uuid;
  v_result text;
begin
  select id into v_user from auth.users where lower(email) = v_email;
  if v_user is not null then
    v_result := public.apply_comp(v_user);
    if v_result <> 'comped' then
      raise exception '%', v_result using errcode = 'P0001',
        hint = case v_result when 'has_subscription' then 'Cancel their Stripe subscription first.' end;
    end if;
  end if;
  insert into public.comps (email, reason, user_id) values (v_email, p_reason, v_user)
  on conflict (email) do update
    set reason = excluded.reason, user_id = excluded.user_id, granted_at = now(), revoked_at = null;
  return jsonb_build_object('status', case when v_user is null then 'at_sign_up' else 'comped' end);
end
$$;

-- The seat goes (trim_seats takes it back when seats drop to 0); the account is back on whatever free alerts it has.
create function public.revoke_comp(p_email text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_email text := lower(trim(p_email));
  v_user  uuid;
begin
  update public.comps set revoked_at = now() where email = v_email and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'not_comped');
  end if;
  select id into v_user from auth.users where lower(email) = v_email;
  update public.orgs o set status = null, seats = 0, updated_at = now()
  from public.org_members m
  where m.org_id = o.id and m.user_id = v_user and m.role = 'owner' and o.personal and o.status = 'comped';
  return jsonb_build_object('status', 'revoked');
end
$$;

-- As before (20261105020000), plus a comp waiting for the new account's email.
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
    update public.comps set user_id = new.id where email = lower(new.email) and revoked_at is null;
    if found then
      perform public.apply_comp(new.id);
    end if;
  end if;
  return new;
end
$$;

revoke execute on function public.apply_comp(uuid), public.grant_comp(text, text), public.revoke_comp(text)
  from public, anon, authenticated;
grant execute on function public.grant_comp(text, text), public.revoke_comp(text) to service_role;
