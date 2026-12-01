-- Session names (docs/PLAN.md §3c). The computer's own AI names a session for what it's working on, after its first
-- alerts have gone out with the tool's name for it (often the first prompt). rename_session_from_machine puts the new
-- name on the session's alerts, so the app's list, the checklist's session names and later emails agree. Only the
-- machine that ran the session can rename it, and only its own events.

create or replace function public.rename_session_from_machine(
  p_token_hash bytea, p_tool text, p_session_id text, p_name text
) returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_name    text;
  v_count   int;
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  -- One line, at most 60 characters, like any session label.
  v_name := left(btrim(regexp_replace(coalesce(p_name, ''), '\s+', ' ', 'g')), 60);
  if v_name = '' or coalesce(p_session_id, '') = '' or coalesce(p_tool, '') = '' then
    return jsonb_build_object('status', 'invalid');
  end if;
  update public.events set session_label = v_name
    where machine_id = v_machine and tool = p_tool and session_id = p_session_id
      and session_label is distinct from v_name;
  get diagnostics v_count = row_count;
  update public.checklist_sessions set label = v_name
    where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  return jsonb_build_object('status', 'ok', 'renamed', v_count);
end
$$;

revoke execute on function public.rename_session_from_machine(bytea, text, text, text) from public, anon, authenticated;
grant execute on function public.rename_session_from_machine(bytea, text, text, text) to service_role;
