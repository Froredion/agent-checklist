// Project drag on the checklist, the way people use it (docs/PLAN.md §3b). Runs the web build (the desktop app's code)
// in WebKit (the Mac app's engine) and Chrome against local Supabase, with real mouse events, and checks what's on
// screen and what's saved. Every case here is a bug a person hit; keep them passing before changing project-drag.tsx
// or how the checklist loads.
//
//   1. Start local Supabase, then the web build against it:
//        eval "$(npx supabase status -o env | grep -E '^(API_URL|PUBLISHABLE_KEY)=')"
//        EXPO_PUBLIC_SUPABASE_URL=$API_URL EXPO_PUBLIC_SUPABASE_KEY=$PUBLISHABLE_KEY npx expo start --web --port 8097
//   2. node test/checklist-drag.mjs            (APP=http://localhost:8097, ENGINES=webkit,chrome, ONLY=<case name>)
//
// WebKit comes from `npx playwright-core install webkit`; Chrome is the installed Google Chrome.
import { execSync } from 'node:child_process';
import { chromium, webkit } from 'playwright-core';

const APP = process.env.APP ?? 'http://localhost:8097';
const ENGINES = (process.env.ENGINES ?? 'webkit,chrome').split(',');
const ONLY = process.env.ONLY;
const env = Object.fromEntries(
  execSync('npx supabase status -o env', { cwd: new URL('../../..', import.meta.url).pathname, encoding: 'utf8' })
    .split('\n')
    .map((l) => l.match(/^([A-Z_]+)="?(.*?)"?$/))
    .filter(Boolean)
    .map((m) => [m[1], m[2]]),
);
const SB = env.API_URL;
const admin = { apikey: env.SERVICE_ROLE_KEY, authorization: `Bearer ${env.SERVICE_ROLE_KEY}` };
const MAILPIT = env.INBUCKET_URL ?? env.MAILPIT_URL ?? 'http://127.0.0.1:54324';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const post = (url, body, headers = admin) =>
  fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', Prefer: 'return=representation', ...headers },
    body: JSON.stringify(body),
  }).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));

// Like the person's own checklist: A–Z with nothing placed yet, groups of different heights, and the one they want on
// top far down the list.
const PROJECTS = {
  'agent-ping': 2,
  'castle2-claude': 1,
  kita: 3,
  'personal-vms-panel': 2,
  'roblox-asset-reuploader': 4,
  'superbullet-vms-panel': 8,
  'vm-workspace': 3,
  workspace: 1,
};
const AZ = Object.keys(PROJECTS);

/** A fresh account with that checklist, signed in on `page`. Returns its id. */
async function signedIn(page) {
  const email = `drag-${crypto.randomUUID().slice(0, 8)}@example.com`;
  const userId = (await post(`${SB}/auth/v1/admin/users`, { email, email_confirm: true })).json.id;
  const hash = '\\x' + [...crypto.getRandomValues(new Uint8Array(8))].map((b) => b.toString(16).padStart(2, '0')).join('');
  await post(`${SB}/rest/v1/machines`, { user_id: userId, name: 'Drag Mac', platform: 'darwin', token_hash: hash, token_prefix: 'pb_m_dr' });
  for (const [project, n] of Object.entries(PROJECTS))
    for (let i = 1; i <= n; i++) await post(`${SB}/rest/v1/checklist_items`, { user_id: userId, project, title: `${project} task ${i}` });
  await page.goto(APP, { timeout: 240_000 });
  await page.fill('input[placeholder="you@example.com"]', email, { timeout: 120_000 });
  await page.getByText('Email me a code').click();
  let code;
  for (let i = 0; i < 60 && !code; i++) {
    await sleep(500);
    const list = await fetch(`${MAILPIT}/api/v1/search?query=to:${encodeURIComponent(email)}`).then((r) => r.json());
    if (list.messages?.length) {
      const msg = await fetch(`${MAILPIT}/api/v1/message/${list.messages[0].ID}`).then((r) => r.json());
      code = (msg.Text.match(/\b(\d{6,10})\b/) ?? [])[1];
    }
  }
  if (!code) throw new Error('no sign-in code email');
  await page.fill('input[placeholder="123456"]', code);
  await page.getByText('Sign in', { exact: true }).click();
  await header(page, AZ[0]).waitFor({ timeout: 30_000 });
  await sleep(1000);
  return userId;
}

const header = (page, project) => page.getByText(project.toUpperCase(), { exact: true });

/** The projects in the order they're on screen. */
async function onScreen(page) {
  const ys = [];
  for (const p of AZ) ys.push([p, (await header(page, p).boundingBox())?.y ?? Infinity]);
  return ys.sort((a, b) => a[1] - b[1]).map(([p]) => p);
}

async function saved(userId) {
  const rows = await fetch(`${SB}/rest/v1/checklist_project_order?user_id=eq.${userId}&select=projects`, { headers: admin }).then((r) => r.json());
  return rows[0]?.projects ?? [];
}

/** The checklist's scrolling element: where it is on screen and how far it's scrolled. */
function listBox(page) {
  return header(page, AZ[0]).evaluate((el) => {
    let n = el;
    while (n && !(n.scrollHeight > n.clientHeight + 1 && /(auto|scroll)/.test(getComputedStyle(n).overflowY))) n = n.parentElement;
    if (!n) return { top: 0, bottom: window.innerHeight, scrollTop: document.scrollingElement.scrollTop };
    const r = n.getBoundingClientRect();
    return { top: r.top, bottom: r.bottom, scrollTop: n.scrollTop };
  });
}

/** Scroll the list so `project`'s header is on screen. */
async function scrollTo(page, project) {
  await header(page, project).scrollIntoViewIfNeeded();
  await sleep(500);
}

/** Press `project`'s header and move the pointer to `y` in small steps, the way a hand does. */
async function pressAndMove(page, project, y) {
  const b = await header(page, project).boundingBox();
  const x = b.x + 10;
  let at = b.y + b.height / 2;
  await page.mouse.move(x, at);
  await page.mouse.down();
  const steps = Math.max(10, Math.ceil(Math.abs(y - at) / 12));
  for (let i = 1; i <= steps; i++) {
    await page.mouse.move(x, at + ((y - at) * i) / steps);
    await sleep(16);
  }
  return { x, y };
}

const CASES = {
  // The report: from A–Z, superbullet-vms-panel couldn't be made first (it went up one place at most). The window is the
  // desktop app's size, so the first projects are scrolled off and the drag has to scroll the list to reach them.
  async farToTheTop(page, userId) {
    await scrollTo(page, 'superbullet-vms-panel');
    const list = await listBox(page);
    if ((await listBox(page)).scrollTop === 0) return 'setup: the list should start scrolled down';
    // Hold near the list's top edge until it has scrolled all the way up...
    const { x } = await pressAndMove(page, 'superbullet-vms-panel', list.top + 20);
    for (let i = 0; i < 600 && (await listBox(page)).scrollTop > 0; i++) {
      await page.mouse.move(x, list.top + 20 + (i % 2)); // a hand is never quite still
      await sleep(16);
    }
    if ((await listBox(page)).scrollTop > 0) return `holding at the top edge didn't scroll the list up (still ${(await listBox(page)).scrollTop})`;
    // ...then move just above the first project and let go.
    const first = await header(page, AZ[0]).boundingBox();
    for (let i = 0; i < 10; i++) {
      await page.mouse.move(x, first.y - 10 + (i % 2));
      await sleep(16);
    }
    await page.mouse.up();
    await sleep(1500);
    return expectFirst(page, userId, 'superbullet-vms-panel');
  },

  // Everything on screen: the last project straight to the top.
  async lastToFirstOnScreen(page, userId) {
    await page.setViewportSize({ width: 1100, height: 3000 });
    await sleep(800);
    const first = await header(page, AZ[0]).boundingBox();
    await pressAndMove(page, AZ.at(-1), first.y - 20);
    await sleep(200);
    await page.mouse.up();
    await sleep(1500);
    return expectFirst(page, userId, AZ.at(-1));
  },

  // One place down, then back up: small moves land where they're let go.
  async oneDownOneUp(page, userId) {
    // Three quarters of the way across the next project: the one being passed slides up into its place.
    const first = await header(page, AZ[0]).boundingBox();
    const second = await header(page, AZ[1]).boundingBox();
    const third = await header(page, AZ[2]).boundingBox();
    await pressAndMove(page, AZ[0], first.y + first.height / 2 + (third.y - second.y) * 0.75);
    await page.mouse.up();
    await sleep(1500);
    let order = await onScreen(page);
    if (order[1] !== AZ[0]) return `one down: ${AZ[0]} is at ${order.indexOf(AZ[0]) + 1}, not 2 (${order.join(', ')})`;
    const top = await header(page, AZ[1]).boundingBox();
    await pressAndMove(page, AZ[0], top.y - 20);
    await page.mouse.up();
    await sleep(1500);
    order = await onScreen(page);
    if (order[0] !== AZ[0]) return `one up: ${AZ[0]} is at ${order.indexOf(AZ[0]) + 1}, not 1 (${order.join(', ')})`;
    return null;
  },

  // A tall project (many items) up one place, and a short one up past a tall one: the header only has to pass the
  // middle of the one above, whatever the heights.
  async tallOneUp(page, userId) {
    await page.setViewportSize({ width: 1100, height: 3000 });
    await sleep(800);
    const tall = 'superbullet-vms-panel';
    const above = AZ[AZ.indexOf(tall) - 1];
    let b = await header(page, above).boundingBox();
    await pressAndMove(page, tall, b.y - 10);
    await page.mouse.up();
    await sleep(1500);
    let order = await onScreen(page);
    if (order.indexOf(tall) !== AZ.indexOf(tall) - 1) return `tall one up: ${tall} is at ${order.indexOf(tall) + 1} (${order.join(', ')})`;
    const short = AZ[AZ.indexOf(tall) + 1];
    b = await header(page, tall).boundingBox();
    await pressAndMove(page, short, b.y - 10);
    await page.mouse.up();
    await sleep(1500);
    order = await onScreen(page);
    if (order.indexOf(short) !== order.indexOf(tall) - 1) return `short past tall: ${short} isn't right above ${tall} (${order.join(', ')})`;
    return null;
  },

  // A drag held while the checklist reloads (live updates reload it often) still lands and saves. The local app polls
  // the alerts every 15 s when the live socket is down, and the checklist reloads with them.
  async heldThroughAReload(page, userId) {
    await page.setViewportSize({ width: 1100, height: 3000 });
    await sleep(800);
    const first = await header(page, AZ[0]).boundingBox();
    const { x, y } = await pressAndMove(page, AZ[3], first.y - 20);
    for (let i = 0; i < 17 * 30; i++) {
      await page.mouse.move(x, y + (i % 2));
      await sleep(33);
    }
    await page.mouse.up();
    await sleep(1500);
    return expectFirst(page, userId, AZ[3]);
  },

  // Not a drag, but how the checklist loads: an item marked done on its page still showed open back on the list until
  // the list's reload (my_checklist, seconds on a real account) came back. Slowed here so that gap can't hide.
  async markDoneShowsOnReturn(page) {
    const title = `${AZ[0]} task 1`;
    await page.getByText(title, { exact: true }).click();
    await page.getByText('Mark done', { exact: true }).waitFor({ timeout: 30_000 });
    await sleep(1500);
    await page.route('**/rpc/my_checklist*', async (route) => {
      await sleep(5000);
      await route.continue().catch(() => {});
    });
    await page.getByText('Mark done', { exact: true }).click();
    await page.getByText('Reopen', { exact: true }).waitFor({ timeout: 10_000 });
    await sleep(500);
    await page.goBack();
    await header(page, AZ[0]).waitFor({ timeout: 10_000 });
    await sleep(800);
    const done = await page.getByText(/^Removed (in|within)/).count();
    if (done !== 1) return `back on the list, ${done} items show as done before the reload, not 1`;
    return null;
  },
};

async function expectFirst(page, userId, project) {
  const order = await onScreen(page);
  const kept = await saved(userId);
  if (order[0] !== project) return `on screen ${project} is at ${order.indexOf(project) + 1}, not 1 (${order.join(', ')})`;
  if (kept[0] !== project) return `saved order starts with ${kept[0] ?? 'nothing'}, not ${project}`;
  await page.reload();
  await header(page, project).waitFor({ timeout: 30_000 });
  await sleep(1500);
  const after = await onScreen(page);
  if (after[0] !== project) return `after a reload ${project} is at ${after.indexOf(project) + 1}, not 1`;
  return null;
}

let failed = 0;
for (const engine of ENGINES) {
  const browser =
    engine === 'chrome'
      ? await chromium.launch({ executablePath: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' })
      : await webkit.launch();
  for (const [name, run] of Object.entries(CASES)) {
    if (ONLY && name !== ONLY) continue;
    // The desktop app's default window (apps/desktop/src-tauri/tauri.conf.json), less its title bar.
    const page = await browser.newPage({ viewport: { width: 1100, height: 690 } });
    if (process.env.DEBUG) page.on('console', (m) => m.text().startsWith('DRAGDBG') && console.log('  ', m.text()));
    page.on('pageerror', (e) => console.log(`  [${engine}] page error: ${e.message}`));
    let userId;
    let problem;
    try {
      userId = await signedIn(page);
      problem = await run(page, userId);
    } catch (e) {
      problem = String(e).split('\n')[0];
    }
    if (problem) {
      failed++;
      await page.screenshot({ path: `/tmp/checklist-drag-${engine}-${name}.png` }).catch(() => {});
    }
    console.log(`${problem ? 'FAIL' : 'ok  '} ${engine} ${name}${problem ? `: ${problem}` : ''}`);
    await page.close();
    if (userId) await fetch(`${SB}/auth/v1/admin/users/${userId}`, { method: 'DELETE', headers: admin });
  }
  await browser.close();
}
process.exit(failed ? 1 : 0);
