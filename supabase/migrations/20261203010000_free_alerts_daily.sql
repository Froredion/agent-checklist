-- Free alerts by the day (2026-12-03, PLAN.md §10): without a seat an account gets 250 push alerts a day (UTC day)
-- instead of 1,000 a month, the same daily allowance ntfy.sh's free tier gives. Still counted in channel_usage, kind
-- 'free_alerts', now with period = the UTC date. This month's monthly row (period = the 1st) stops being read, so
-- everyone starts the day at 0. Otherwise as in 20261112000000_free_tier.sql.

create or replace function public.free_alert_limit()
returns int
language sql immutable set search_path = ''
as $$ select 250 $$;

create or replace function public.free_alerts_used(p_user_id uuid)
returns int
language sql stable security definer set search_path = ''
as $$
  select coalesce((select count from public.channel_usage
                   where user_id = p_user_id and kind = 'free_alerts'
                     and period = (now() at time zone 'utc')::date), 0)
$$;

create or replace function public.claim_alerts(p_ids uuid[])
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
      insert into public.channel_usage as u (user_id, kind, period, count)
        values (v_event.user_id, 'free_alerts', (now() at time zone 'utc')::date, 1)
        on conflict (user_id, kind, period) do update set count = u.count + 1
        returning count into v_used;
      v_out := v_out || jsonb_build_object('id', v_event.id, 'free_left', public.free_alert_limit() - v_used);
    end if;
  end loop;
  return v_out;
end
$$;

-- free_resets_at is the next UTC midnight now. Apps from before this say "this month" but show the right numbers and
-- the right reset date.
create or replace function public.my_billing()
returns jsonb
language sql stable security definer set search_path = ''
as $$
  select jsonb_build_object(
    'has_seat', public.has_seat(auth.uid()),
    'email_on', exists (select 1 from public.channels c join auth.users u on u.id = c.user_id
                        where c.user_id = auth.uid() and c.kind = 'email' and lower(c.address) = lower(u.email)
                          and c.disabled_at is null and c.opted_out_at is null),
    'free_used', public.free_alerts_used(auth.uid()),
    'free_limit', public.free_alert_limit(),
    'free_period', 'day',
    'free_resets_at', (date_trunc('day', now() at time zone 'utc') + interval '1 day') at time zone 'utc',
    'machine_limit', public.plan_limit(public.effective_plan(auth.uid()), 'machines'),
    'phone_limit', public.plan_limit(public.effective_plan(auth.uid()), 'app'),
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

revoke execute on function public.free_alerts_used(uuid) from public, anon, authenticated;
