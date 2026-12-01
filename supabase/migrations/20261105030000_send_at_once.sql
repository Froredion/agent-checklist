-- Alerts go out at once (docs/PLAN.md §3). Holding each one 30s so an alert answered at the keyboard was never sent
-- also kept every alert waiting; the phone now removes a handled alert's notification itself (a silent push, handled
-- natively on iOS), so a hold is no longer worth the wait. hold_s stays for anyone who wants one. No screen sets it
-- yet, so every 30 is the old default.

alter table public.rules alter column hold_s set default 0;

update public.rules set hold_s = 0 where hold_s = 30;
