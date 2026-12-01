-- Tables the apps never read or write directly lose Supabase's default grants (docs/PLAN.md §9). RLS with no policies
-- already denied them through the API; this takes the grants away too, so a future policy can't open them by accident.
-- The apps reach these only through security-definer RPCs. TRUNCATE in particular ignores RLS.
revoke all on public.checklist_item_order, public.checklist_project_order, public.session_running
  from anon, authenticated;

-- New tables start with no grants for the API roles: a table the app should read gets its grant, and its policies, in
-- the migration that makes it.
alter default privileges in schema public revoke all on tables from anon, authenticated;
