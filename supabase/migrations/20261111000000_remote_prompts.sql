-- Remote prompts (docs/PLAN.md §3a): start a new Claude Code session on one of your computers from the app.
--
-- Off unless the computer turns it on: `agentping config set remote-prompts on` makes its watcher report the folders it
-- allows (machines.remote_folders), and only then can the app send it a prompt, and only for one of those folders. The
-- watcher picks prompts up by polling (claim_remote_prompts), starts `claude --remote-control` there and reports the
-- session's link back. A prompt's text is wiped once it's picked up; the row stays a week so the app can show the link.

alter table public.machines add column remote_folders text[]
  check (remote_folders is null or cardinality(remote_folders) <= 50);
comment on column public.machines.remote_folders is
  'Folders this computer lets the app start sessions in; null means remote prompts are off. Set by its watcher.';
-- The app reads machines through column grants; it may see this one, never set it.
grant select (remote_folders) on public.machines to authenticated;

create table public.remote_prompts (
  id          uuid primary key default gen_random_uuid(),
  user_id     uuid not null references auth.users on delete cascade,
  machine_id  uuid not null references public.machines on delete cascade,
  folder      text not null check (char_length(folder) between 1 and 1024),
  prompt      text check (char_length(prompt) between 1 and 20000),   -- null once the computer has it
  created_at  timestamptz not null default now(),
  claimed_at  timestamptz,
  started_at  timestamptz,
  link        text check (char_length(link) <= 512),
  error       text check (char_length(error) <= 500)
);
create index remote_prompts_machine_idx on public.remote_prompts (machine_id, created_at) where claimed_at is null;
create index remote_prompts_user_idx on public.remote_prompts (user_id, created_at desc);

alter table public.remote_prompts enable row level security;
create policy "own remote prompts" on public.remote_prompts for select to authenticated
  using (user_id = (select auth.uid()));
grant select on public.remote_prompts to authenticated;

-- A prompt not picked up within this long is dropped: a computer that was asleep shouldn't start yesterday's work.
create function public.remote_prompt_ttl() returns interval language sql immutable as $$ select interval '10 minutes' $$;

-- The app sends a prompt. The computer must be the caller's, signed in, and have remote prompts on for that folder.
create function public.send_remote_prompt(p_machine_id uuid, p_folder text, p_prompt text)
returns uuid
language plpgsql security definer set search_path = ''
as $$
declare
  v_uid uuid := auth.uid();
  v_machine public.machines;
  v_id uuid;
begin
  if v_uid is null then
    raise exception 'not signed in' using errcode = '42501';
  end if;
  select * into v_machine from public.machines
    where id = p_machine_id and user_id = v_uid and revoked_at is null;
  if not found then
    raise exception 'no such computer' using errcode = 'P0002';
  end if;
  if v_machine.remote_folders is null then
    raise exception 'remote prompts are off on this computer' using errcode = '42501';
  end if;
  if not (p_folder = any (v_machine.remote_folders)) then
    raise exception 'that folder is not allowed on this computer' using errcode = '42501';
  end if;
  if coalesce(char_length(btrim(p_prompt)), 0) = 0 then
    raise exception 'empty prompt' using errcode = '22023';
  end if;
  if (select count(*) from public.remote_prompts
       where user_id = v_uid and created_at > now() - interval '1 hour') >= 60 then
    raise exception 'too many prompts, try again later' using errcode = '54000';
  end if;
  insert into public.remote_prompts (user_id, machine_id, folder, prompt)
    values (v_uid, p_machine_id, p_folder, p_prompt)
    returning id into v_id;
  return v_id;
end;
$$;
revoke execute on function public.send_remote_prompt(uuid, text, text) from public, anon;
grant execute on function public.send_remote_prompt(uuid, text, text) to authenticated;

-- The watcher's poll: records which folders it allows (null turns remote prompts off and drops what's waiting), and
-- hands over the prompts waiting for it, wiping their text here.
create function public.claim_remote_prompts(p_token_hash bytea, p_folders text[])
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
revoke execute on function public.claim_remote_prompts(bytea, text[]) from public, anon, authenticated;
grant execute on function public.claim_remote_prompts(bytea, text[]) to service_role;

-- The watcher says how starting it went: the session's link, or why it couldn't.
create function public.report_remote_prompt(p_token_hash bytea, p_id uuid, p_link text, p_error text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine public.machines;
begin
  select * into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  update public.remote_prompts
     set started_at = case when p_error is null then now() end,
         link = case when p_link ~ '^https://claude\.ai/' then left(p_link, 512) end,
         error = left(p_error, 500)
   where id = p_id and machine_id = v_machine.id and claimed_at is not null;
  return jsonb_build_object('status', case when found then 'ok' else 'not_found' end);
end;
$$;
revoke execute on function public.report_remote_prompt(bytea, uuid, text, text) from public, anon, authenticated;
grant execute on function public.report_remote_prompt(bytea, uuid, text, text) to service_role;
