-- Gives App Review's account (review@agent-ping.com) something to look at: a demo computer, a few alerts of each
-- kind, and checklist items for them (the app's home screen). Paste into the Supabase SQL editor (cloud project Agent Ping) after creating the user under Authentication >
-- Users > Add user (with a password, "Auto confirm" on). Safe to run again: it replaces the demo data and dates the
-- alerts from now, so run it again right before each submission.
do $$
declare
  v_uid     uuid;
  v_machine uuid;
begin
  select id into v_uid from auth.users where email = 'review@agent-ping.com';
  if v_uid is null then
    raise exception 'Create review@agent-ping.com under Authentication > Users first';
  end if;

  -- A comped seat (Pro) keeps alerts 30 days instead of 24 hours, so the demo alerts outlast a slow review, and
  -- shows the reviewer the email switch working.
  update public.orgs set status = 'comped', seats = 1, updated_at = now()
   where personal and id in (select org_id from public.org_members where user_id = v_uid);
  update public.org_members set has_seat = true
   where user_id = v_uid and org_id in (select id from public.orgs where personal);

  delete from public.machines where user_id = v_uid;  -- cascades to the old demo alerts and checklist sessions
  delete from public.checklist_items where user_id = v_uid;
  insert into public.machines (user_id, name, hostname, platform, token_hash, token_prefix, last_seen_at)
  values (v_uid, 'Demo MacBook', 'demo-macbook', 'darwin', extensions.digest(gen_random_uuid()::text, 'sha256'),
          'pb_m_demo', now())
  returning id into v_machine;

  insert into public.events (user_id, machine_id, tool, type, project, session_id, session_label, turn_id,
                             duration_s, summary, app, tab, created_at, resolved_at)
  values
    (v_uid, v_machine, 'claude', 'needs_input', 'web-app', 'demo-1', 'Add dark mode to the settings page', 't1',
     null, 'Claude wants to run: npm install --save-dev @testing-library/react', 'iTerm', 'window 1, tab 2',
     now() - interval '3 minutes', null),
    (v_uid, v_machine, 'claude', 'finished', 'web-app', 'demo-2', 'Fix the login redirect loop', 't1',
     412, 'Fixed the redirect loop in middleware.ts and added a test for it. All 48 tests pass.', 'Terminal',
     'window 1, tab 1', now() - interval '25 minutes', null),
    (v_uid, v_machine, 'codex', 'failed', 'api', 'demo-3', 'Run the end-to-end tests', 't1',
     95, '2 of 31 tests failed: checkout.spec.ts timed out waiting for the payment page.', 'VS Code', null,
     now() - interval '2 hours', now() - interval '1 hour'),
    (v_uid, v_machine, 'codex', 'finished', 'api', 'demo-4', 'Write release notes for v2.3', 't1',
     180, 'Drafted CHANGELOG.md for v2.3 from the 14 merged pull requests.', 'Terminal', null,
     now() - interval '5 hours', now() - interval '4 hours');

  -- One checklist item per session, as Claude would name them; the release notes are checked off.
  insert into public.checklist_items (user_id, project, title, created_at, active_at, checked_at)
  values (v_uid, 'web-app', 'Dark mode on the settings page', now() - interval '40 minutes', now() - interval '3 minutes', null),
         (v_uid, 'web-app', 'Login redirect loop', now() - interval '30 minutes', now() - interval '25 minutes', null),
         (v_uid, 'api', 'Checkout end-to-end tests', now() - interval '3 hours', now() - interval '2 hours', null),
         (v_uid, 'api', 'Release notes for v2.3', now() - interval '6 hours', now() - interval '5 hours', now() - interval '1 hour');
  insert into public.checklist_sessions (machine_id, tool, session_id, user_id, item_id, label, created_at, active_at)
  select v_machine, e.tool, e.session_id, v_uid, i.id, e.session_label, e.created_at, e.created_at
  from (values ('demo-1', 'Dark mode on the settings page'), ('demo-2', 'Login redirect loop'),
               ('demo-3', 'Checkout end-to-end tests'), ('demo-4', 'Release notes for v2.3')) as d(sid, title)
  join public.events e on e.machine_id = v_machine and e.session_id = d.sid
  join public.checklist_items i on i.user_id = v_uid and i.title = d.title;
end $$;
