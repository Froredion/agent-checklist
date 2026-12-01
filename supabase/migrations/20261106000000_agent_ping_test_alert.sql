-- The CLI is called agentping now (it was pingback), and its test alert's project is `agentping test`. Both names
-- are test alerts, so a computer still on the old CLI keeps getting free test alerts too.
-- `create or replace` keeps the function's privileges (revoked from public, anon and authenticated).
create or replace function public.is_test_alert(p_tool text, p_project text)
returns boolean
language sql immutable set search_path = ''
as $$ select p_tool = 'cmd' and p_project in ('agentping test', 'pingback test') $$;
