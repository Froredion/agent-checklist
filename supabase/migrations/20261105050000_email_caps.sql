-- Caps on alert emails per user (docs/PLAN.md §4.1, §10). Email is the one channel that costs us per message
-- ($0.35 per 1,000 past the free 3,000 a month), and a seat only buys it: without a cap, someone paying $6 could point
-- a script at their machine token and run up far more than that (the alert rate limit alone allows 600 an hour).
-- With 200 a day and 2,000 a month, a seat's email costs us at most ~$0.70 a month. Push and the app's list are not
-- capped; only email stops, and the last email before a cap says so.
--
-- Counted in channel_usage: kind 'email' per calendar month (UTC), kind 'email_day' per day (only today's row is kept).

create function public.email_day_limit() returns int language sql immutable set search_path = '' as $$ select 200 $$;
create function public.email_month_limit() returns int language sql immutable set search_path = '' as $$ select 2000 $$;

-- Worker (service role), just before it emails an alert to p_count addresses: how many of them it may send, and
-- whether that used up the day's or the month's emails (`capped`: 'day' or 'month', else null). Each address counts.
-- Atomic per user, so parallel alerts can't overshoot.
create function public.claim_emails(p_event_id uuid, p_count int)
returns jsonb
language plpgsql security definer set search_path = ''
as $$
declare
  v_user  uuid;
  v_today date := (now() at time zone 'utc')::date;
  v_month date := date_trunc('month', now() at time zone 'utc')::date;
  v_day_n int;
  v_mon_n int;
  v_n     int;
begin
  select user_id into v_user from public.events where id = p_event_id;
  if v_user is null or coalesce(p_count, 0) <= 0 then
    return jsonb_build_object('allowed', 0, 'capped', null);
  end if;

  delete from public.channel_usage where user_id = v_user and kind = 'email_day' and period < v_today;
  insert into public.channel_usage (user_id, kind, period, count)
    values (v_user, 'email_day', v_today, 0), (v_user, 'email', v_month, 0)
    on conflict (user_id, kind, period) do nothing;
  select count into v_day_n from public.channel_usage
    where user_id = v_user and kind = 'email_day' and period = v_today for update;
  select count into v_mon_n from public.channel_usage
    where user_id = v_user and kind = 'email' and period = v_month for update;

  v_n := greatest(0, least(p_count, public.email_day_limit() - v_day_n, public.email_month_limit() - v_mon_n));
  if v_n > 0 then
    update public.channel_usage set count = count + v_n
      where user_id = v_user and ((kind = 'email_day' and period = v_today) or (kind = 'email' and period = v_month));
  end if;

  return jsonb_build_object('allowed', v_n, 'capped',
    case when v_n = 0 then null
         when v_mon_n + v_n >= public.email_month_limit() then 'month'
         when v_day_n + v_n >= public.email_day_limit() then 'day' end);
end
$$;

revoke execute on function public.email_day_limit(), public.email_month_limit(), public.claim_emails(uuid, int)
  from public, anon, authenticated;
grant execute on function public.claim_emails(uuid, int) to service_role;
