-- The invite limit counted open invites, and inviting an address again deletes its old row first, so the count never
-- rose and any account could mail one person without end from agent-ping.com. Sends are counted in their own log now,
-- which re-inviting doesn't touch: 50 a day per person inviting, and 5 a day per address from anyone, so that making
-- more accounts or teams doesn't help.
create table public.invite_sends (
  id         bigint generated always as identity primary key,
  inviter_id uuid not null references auth.users on delete cascade,
  email      text not null,
  sent_at    timestamptz not null default now()
);
create index invite_sends_inviter_idx on public.invite_sends (inviter_id, sent_at);
create index invite_sends_email_idx on public.invite_sends (email, sent_at);

-- No client access at all; only create_org_invite touches it.
alter table public.invite_sends enable row level security;
revoke all on public.invite_sends from anon, authenticated;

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

  -- One at a time per address, so a burst can't all pass the count together.
  perform pg_advisory_xact_lock(hashtext('invite_sends:' || v_email));
  delete from public.invite_sends where sent_at < now() - interval '2 days';
  if (select count(*) from public.invite_sends
      where inviter_id = p_user_id and sent_at > now() - interval '1 day') >= 50
     or (select count(*) from public.invite_sends
         where email = v_email and sent_at > now() - interval '1 day') >= 5 then
    return jsonb_build_object('status', 'rate_limited');
  end if;
  insert into public.invite_sends (inviter_id, email) values (p_user_id, v_email);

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
