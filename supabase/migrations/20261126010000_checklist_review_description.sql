-- A review can rewrite the item's description (docs/PLAN.md §3b, user's ask, 2026-11-26): a session that stopped to ask
-- the person to decide something goes on the checklist with what's still open, and once they've chosen and the work goes
-- on, the computer's AI says what was chosen. Only for the item the session is on, and only while it's open.
create function public.checklist_describe_from_machine(p_token_hash bytea, p_tool text, p_session_id text,
                                                       p_description text)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_machine uuid;
  v_item    uuid;
  v_desc    text := public.checklist_clean_description(p_description);
begin
  select id into v_machine from public.machines where token_hash = p_token_hash and revoked_at is null;
  if not found then
    return jsonb_build_object('status', 'unauthorized');
  end if;
  select item_id into v_item from public.checklist_sessions
    where machine_id = v_machine and tool = p_tool and session_id = p_session_id;
  if v_item is null or v_desc is null then
    return jsonb_build_object('status', 'unchanged');
  end if;
  update public.checklist_items set description = v_desc where id = v_item and checked_at is null;
  return jsonb_build_object('status', case when found then 'ok' else 'unchanged' end, 'item_id', v_item);
end
$$;
revoke execute on function public.checklist_describe_from_machine(bytea, text, text, text)
  from public, anon, authenticated;
grant execute on function public.checklist_describe_from_machine(bytea, text, text, text) to service_role;
