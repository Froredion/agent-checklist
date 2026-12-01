-- Fixes from the security review of 2026-11-20 (docs/PLAN.md §5, §3a).
--
-- 1. No passwords at all, except App Review's account. Sign-in is by emailed code, so a password is only ever a way
--    in that the owner doesn't know about: one set at signup by a stranger (20261106060000 handled the unconfirmed
--    case, but only while the project's "Confirm email" setting stays on), or one set by somebody who held a session
--    for a while, which "sign out everywhere" didn't remove. Refusing them here doesn't depend on any Auth setting.
create function public.refuse_passwords()
returns trigger
language plpgsql security definer set search_path = ''
as $$
begin
  if lower(coalesce(new.email, '')) <> 'review@agent-ping.com' then
    new.encrypted_password := null;
  end if;
  return new;
end
$$;
revoke execute on function public.refuse_passwords() from public, anon, authenticated;

create trigger refuse_passwords before insert or update of encrypted_password on auth.users
  for each row execute function public.refuse_passwords();

update auth.users set encrypted_password = null
  where encrypted_password is not null and lower(email) <> 'review@agent-ping.com';

-- 2. Guessing a waiting computer's code. approve_device_code is called straight over PostgREST by any signed-in
--    user, with nothing counting wrong codes; a hit would connect a stranger's computer to the guesser's account.
--    Ten wrong codes in ten minutes now locks that account's approvals for the rest of the ten minutes.
create table public.approval_failures (
  user_id    uuid not null references auth.users on delete cascade,
  created_at timestamptz not null default now()
);
create index approval_failures_user_idx on public.approval_failures (user_id, created_at);
alter table public.approval_failures enable row level security;
revoke all on public.approval_failures from anon, authenticated;

create function public.approval_blocked(p_uid uuid)
returns boolean
language sql stable security definer set search_path = ''
as $$
  select count(*) >= 10 from public.approval_failures
    where user_id = p_uid and created_at > now() - interval '10 minutes'
$$;
revoke execute on function public.approval_blocked(uuid) from public, anon, authenticated;

create function public.note_approval_failure(p_uid uuid)
returns void
language sql security definer set search_path = ''
as $$
  delete from public.approval_failures where user_id = p_uid and created_at < now() - interval '1 day';
  insert into public.approval_failures (user_id) values (p_uid);
$$;
revoke execute on function public.note_approval_failure(uuid) from public, anon, authenticated;

-- A wrong code used to raise, which rolls back anything written, the count included. So it now answers the same
-- error without raising: PostgREST sends the status set here with the returned object as the body, which is exactly
-- what clients got before ({"code":"P0001","message":"invalid_or_expired_code"} with 400), and the count is kept.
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
  if public.approval_blocked(v_uid) then
    raise exception 'too_many_attempts' using errcode = 'P0001',
      hint = 'Too many wrong codes. Wait ten minutes, then try again.';
  end if;
  select id into v_id from public.device_codes
    where user_code = upper(btrim(p_user_code)) and status = 'pending' and expires_at > now();
  if not found then
    perform public.note_approval_failure(v_uid);
    perform set_config('response.status', '400', true);
    return jsonb_build_object('code', 'P0001', 'message', 'invalid_or_expired_code', 'details', null, 'hint', null);
  end if;
  return public.approve_device_code_as(v_uid, v_id, p_machine_name);
end
$$;

-- 3. Who is asking. The approve screens showed nothing about the computer until after it was approved (the app showed
--    whatever name the link or notification carried). They now ask for what the server knows about a code before
--    approving: the name the computer gave, its platform, roughly where the request came from, and how long ago.
alter table public.device_codes
  add column requested_from text check (char_length(requested_from) <= 80);
comment on column public.device_codes.requested_from is
  'City and country of the request that made the code, from Cloudflare; shown on the approve screen.';

-- null for a code that isn't waiting (counted like a wrong approval, since it is the same guess).
create function public.device_code_info(p_user_code text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid  uuid := auth.uid();
  v_code public.device_codes;
begin
  if v_uid is null then
    raise exception 'not_authenticated' using errcode = '28000';
  end if;
  if public.approval_blocked(v_uid) then
    raise exception 'too_many_attempts' using errcode = 'P0001',
      hint = 'Too many wrong codes. Wait ten minutes, then try again.';
  end if;
  select * into v_code from public.device_codes
    where user_code = upper(btrim(p_user_code)) and status = 'pending' and expires_at > now();
  if not found then
    perform public.note_approval_failure(v_uid);
    return null;
  end if;
  return jsonb_build_object(
    'hostname', left(v_code.hostname, 64),
    'platform', v_code.platform,
    'requested_from', v_code.requested_from,
    'age_s', greatest(0, extract(epoch from now() - v_code.created_at)::int));
end
$$;
revoke execute on function public.device_code_info(text) from public, anon;
grant execute on function public.device_code_info(text) to authenticated;

-- 4. Remote prompts. The table was the only one that didn't start from no privileges (RLS allowed reads only, so
--    nothing was open, but one careless policy later would have been).
revoke all on public.remote_prompts from anon, authenticated;
grant select on public.remote_prompts to authenticated;

-- And a prompt for a folder the computer has stopped allowing is no longer handed over (the computer refused it
-- anyway, cli/remote.go; now it says why instead).
create or replace function public.claim_remote_prompts(p_token_hash bytea, p_folders text[])
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine public.machines;
  v_folders text[];
  v_prompts jsonb;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;

  v_folders := (select array_agg(f order by f) from (
                  select distinct f from unnest(p_folders) f where char_length(f) between 1 and 1024 order by f limit 50
                ) allowed);
  if p_folders is not null and v_folders is null then
    v_folders := '{}';
  end if;
  if v_machine.remote_folders is distinct from v_folders then
    update public.machines set remote_folders = v_folders where id = v_machine.id;
  end if;

  delete from public.remote_prompts where machine_id = v_machine.id and created_at < now() - interval '7 days';

  if v_folders is null then
    delete from public.remote_prompts where machine_id = v_machine.id and claimed_at is null;
    return jsonb_build_object('status', 'ok', 'prompts', '[]'::jsonb);
  end if;

  update public.remote_prompts set claimed_at = now(), prompt = null,
         error = 'That folder isn''t allowed on the computer any more.'
   where machine_id = v_machine.id and claimed_at is null and not (folder = any (v_folders));

  with taken as (
    update public.remote_prompts r set claimed_at = now(), prompt = null
      from (select id, prompt from public.remote_prompts
             where machine_id = v_machine.id and claimed_at is null
               and created_at > now() - public.remote_prompt_ttl()
             order by created_at limit 5 for update skip locked) old
     where r.id = old.id
    returning r.id, r.folder, old.prompt, r.created_at
  )
  select coalesce(jsonb_agg(jsonb_build_object('id', id, 'folder', folder, 'prompt', prompt) order by created_at),
                  '[]'::jsonb)
    into v_prompts from taken;

  -- Ones that waited too long are marked, so the app says so instead of waiting forever.
  update public.remote_prompts set claimed_at = now(), prompt = null, error = 'The computer didn''t pick it up in time.'
   where machine_id = v_machine.id and claimed_at is null and created_at <= now() - public.remote_prompt_ttl();

  return jsonb_build_object('status', 'ok', 'prompts', v_prompts);
end;
$$;
