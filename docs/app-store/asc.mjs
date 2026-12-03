#!/usr/bin/env node
// Fills Agent Checklist's App Store listing through the App Store Connect API.
//
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs status          # what's there now (read only)
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs metadata        # app info, version text, category, age rating, review notes
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs screenshots DIR # replace the 6.9" iPhone screenshots with DIR/*.png (sorted)
//
// Key: ~/.appstoreconnect/private_keys/AuthKey_$ASC_KEY_ID.p8 (default key 3G3ACL8475). The listing text lives in
// LISTING below; edit it there and run `metadata` again.
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs new-version     # draft of LISTING.versionString, from the live version
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs pricing         # free, every territory
//   ASC_REVIEW_PHONE=… ASC_REVIEW_PASSWORD=… ASC_ISSUER_ID=… node docs/app-store/asc.mjs testflight BUILD # Beta App Review
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs submit BUILD    # App Review. Only these last two submit anything.
//   ASC_ISSUER_ID=… node docs/app-store/asc.mjs cancel          # take back a submission still waiting for review
import { createHash, createPrivateKey, sign } from 'node:crypto';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, basename } from 'node:path';

const BUNDLE_ID = 'com.agentping.app';
const KEY_ID = process.env.ASC_KEY_ID || '3G3ACL8475';
const ISSUER = process.env.ASC_ISSUER_ID;
const LOCALE = 'en-US';

const LISTING = {
  name: 'Agent Checklist', // was 'Agent Checklist: Session Alerts' ("Agent Checklist" alone was taken); availability of this name not yet checked
  versionString: '1.0.14', // must match the build's CFBundleShortVersionString (app.json expo.version)
  whatsNew: `• More free alerts: 250 a day, and 7 days of history (60 with a seat)
• Tapping a session on a checklist item opens the session itself
• Alerts open at once instead of after a spinner
• Fixes and improvements`,
  subtitle: 'Alerts for your coding agents',
  privacyPolicyUrl: 'https://agent-checklist.com/privacy',
  primaryCategory: 'DEVELOPER_TOOLS',
  secondaryCategory: 'PRODUCTIVITY',
  promotionalText: 'Start a Claude Code or Codex session, walk away, and get a push the moment it finishes or needs you.',
  description: `Agent Checklist tells you when your AI coding agent is done, so you don't have to sit and watch the terminal.

Start a long Claude Code or Codex session, go make coffee, and your phone buzzes when:
• the session finishes
• it needs your input: an approval, a question, or a plan to review
• it fails

Each alert says which computer, project and session it came from, with the agent's last summary. Tap it for the details, or open the session's link.

HOW IT WORKS
Install the free agentping command-line tool on your Mac, Windows or Linux computer (agent-checklist.com), sign in, and approve the computer from this app. It hooks into Claude Code and Codex and sends an alert whenever a session stops.

ALSO IN THE APP
• Alert history with swipe to archive
• Alerts you already handled at the computer leave your list and wait in the archive
• Notes on a session, shown on every alert from it
• Manage your connected computers
• Optional email alerts

Free for one computer and one phone, with 250 alerts a day. Agent Checklist needs the agentping tool on your computer; the app on its own doesn't run or control your agents.`,
  keywords: 'claude code,codex,ai agent,coding agent,notification,alert,push,cli,terminal,developer,llm',
  supportUrl: 'https://agent-checklist.com/support',
  marketingUrl: 'https://agent-checklist.com',
  copyright: '2026 Erickson Talaue',
  review: {
    contactFirstName: 'Erickson',
    contactLastName: 'Talaue',
    contactEmail: 'support@agent-ping.com',
    demoAccountName: 'review@agent-ping.com',
    demoAccountRequired: true,
    notes: `Agent Checklist is the phone companion to a command-line tool (agentping) that runs on the user's computer and reports when an AI coding session (Claude Code, Codex) finishes, needs input, or fails.

To sign in, enter review@agent-ping.com, tap "Email me a code", then enter the password we provided in the field shown. Regular users sign in with a 6-digit code sent to their email; this account uses a password so you don't need access to its inbox.

The account has a demo computer ("Demo MacBook") with sample alerts. Tap an alert for details; swipe left to archive. Settings lists the connected computer and has Delete account. Push notifications arrive when the computer sends an alert, which needs the desktop tool, so they can't be triggered from the phone alone.

New in this version: the camera is used only to read the QR code the desktop tool shows when connecting a computer (Settings > Computers > Add another computer > Scan its QR code). Nothing is photographed or stored. Reading a code needs the desktop tool, so the scanner can't complete a connection from the phone alone.`,
  },
};

// All "none": no objectionable content, no web browsing, no gambling, no user-to-user content.
const AGE_RATING = {
  alcoholTobaccoOrDrugUseOrReferences: 'NONE',
  contests: 'NONE',
  gamblingSimulated: 'NONE',
  horrorOrFearThemes: 'NONE',
  matureOrSuggestiveThemes: 'NONE',
  medicalOrTreatmentInformation: 'NONE',
  profanityOrCrudeHumor: 'NONE',
  sexualContentGraphicAndNudity: 'NONE',
  sexualContentOrNudity: 'NONE',
  violenceCartoonOrFantasy: 'NONE',
  violenceRealistic: 'NONE',
  violenceRealisticProlongedGraphicOrSadistic: 'NONE',
  gambling: false,
  unrestrictedWebAccess: false,
  lootBox: false,
  messagingAndChat: false,
  socialMedia: false,
  userGeneratedContent: false,
  parentalControls: false,
  ageAssurance: false,
  advertising: false,
  healthOrWellnessTopics: false,
  gunsOrOtherWeapons: 'NONE',
};

function token() {
  if (!ISSUER) throw new Error('Set ASC_ISSUER_ID (App Store Connect → Users and Access → Integrations → Team Keys).');
  const key = createPrivateKey(readFileSync(join(homedir(), '.appstoreconnect/private_keys', `AuthKey_${KEY_ID}.p8`)));
  const b64 = (o) => Buffer.from(JSON.stringify(o)).toString('base64url');
  const now = Math.floor(Date.now() / 1000);
  const data = `${b64({ alg: 'ES256', kid: KEY_ID, typ: 'JWT' })}.${b64({ iss: ISSUER, iat: now, exp: now + 900, aud: 'appstoreconnect-v1' })}`;
  return `${data}.${sign('sha256', Buffer.from(data), { key, dsaEncoding: 'ieee-p1363' }).toString('base64url')}`;
}

let jwt;
async function api(method, path, body) {
  jwt ||= token();
  const res = await fetch(`https://api.appstoreconnect.apple.com${path}`, {
    method,
    headers: { Authorization: `Bearer ${jwt}`, 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
  });
  const text = await res.text();
  const json = text ? JSON.parse(text) : null;
  if (!res.ok) {
    const errs = (json?.errors || []).map((e) => `${e.status} ${e.code}: ${e.detail || e.title}${e.source ? ` (${JSON.stringify(e.source)})` : ''}${e.meta ? `\n  ${JSON.stringify(e.meta, null, 1)}` : ''}`);
    throw new Error(`${method} ${path} → ${res.status}\n  ${errs.join('\n  ') || text}`);
  }
  return json;
}
const patch = (type, id, attributes, relationships) =>
  api('PATCH', `/v1/${type}/${id}`, { data: { type, id, attributes, ...(relationships && { relationships }) } });
const create = (type, attributes, relationships) => api('POST', `/v1/${type}`, { data: { type, attributes, relationships } });
const rel = (type, id) => ({ data: { type, id } });

async function context() {
  const app = (await api('GET', `/v1/apps?filter[bundleId]=${BUNDLE_ID}`)).data[0];
  if (!app) throw new Error(`No App Store Connect app for ${BUNDLE_ID}`);
  const infos = (await api('GET', `/v1/apps/${app.id}/appInfos`)).data;
  // The editable app info is the one not yet live.
  const info = infos.find((i) => !['READY_FOR_DISTRIBUTION', 'READY_FOR_SALE'].includes(i.attributes.appStoreState ?? i.attributes.state)) || infos[0];
  const versions = (await api('GET', `/v1/apps/${app.id}/appStoreVersions?filter[platform]=IOS&limit=10`)).data;
  const version = versions.find((v) => ['PREPARE_FOR_SUBMISSION', 'DEVELOPER_REJECTED', 'REJECTED', 'METADATA_REJECTED'].includes(v.attributes.appStoreState ?? v.attributes.appVersionState)) || versions[0];
  return { app, info, version };
}

async function status() {
  const { app, info, version } = await context();
  console.log('app', app.id, app.attributes.name, app.attributes.bundleId, app.attributes.primaryLocale);
  console.log('appInfo', info.id, info.attributes);
  for (const l of (await api('GET', `/v1/appInfos/${info.id}/appInfoLocalizations`)).data) console.log('  info loc', l.attributes);
  if (!version) return console.log('no App Store version yet');
  console.log('version', version.id, version.attributes);
  for (const l of (await api('GET', `/v1/appStoreVersions/${version.id}/appStoreVersionLocalizations`)).data) {
    console.log('  version loc', l.attributes.locale, Object.fromEntries(Object.entries(l.attributes).map(([k, v]) => [k, typeof v === 'string' && v.length > 60 ? v.slice(0, 60) + '…' : v])));
    for (const set of (await api('GET', `/v1/appStoreVersionLocalizations/${l.id}/appScreenshotSets`)).data) {
      const shots = (await api('GET', `/v1/appScreenshotSets/${set.id}/appScreenshots`)).data;
      console.log('   ', set.attributes.screenshotDisplayType, shots.map((s) => `${s.attributes.fileName} ${s.attributes.assetDeliveryState?.state}`));
    }
  }
  const build = await api('GET', `/v1/appStoreVersions/${version.id}/build`).catch(() => null);
  console.log('  build', build?.data ? build.data.attributes.version : 'none');
  const builds = (await api('GET', `/v1/builds?filter[app]=${app.id}&sort=-uploadedDate&limit=5`)).data;
  console.log('builds', builds.map((b) => `${b.attributes.version} ${b.attributes.processingState}`));
  for (const s of (await api('GET', `/v1/betaAppReviewSubmissions?filter[build]=${builds.map((b) => b.id).join(',')}&include=build&limit=5`)).data) console.log('beta review', s.relationships?.build?.data ? builds.find((b) => b.id === s.relationships.build.data.id)?.attributes.version : '?', s.attributes.betaReviewState);
}

// A draft of the next version, which starts with the live version's listing and screenshots. Submits nothing.
async function newVersion() {
  const { app } = await context();
  const versions = (await api('GET', `/v1/apps/${app.id}/appStoreVersions?filter[platform]=IOS&limit=10`)).data;
  const existing = versions.find((v) => v.attributes.versionString === LISTING.versionString);
  if (existing) return console.log('✓ version', LISTING.versionString, 'already exists:', existing.attributes.appVersionState);
  await create('appStoreVersions', { platform: 'IOS', versionString: LISTING.versionString, copyright: LISTING.copyright, releaseType: 'AFTER_APPROVAL' }, { app: rel('apps', app.id) });
  console.log('✓ version', LISTING.versionString, 'created (releases on approval)');
}

async function metadata() {
  const { app, info, version } = await context();
  const L = LISTING;

  const infoLocs = (await api('GET', `/v1/appInfos/${info.id}/appInfoLocalizations`)).data;
  const infoLoc = infoLocs.find((l) => l.attributes.locale === LOCALE);
  const infoAttrs = { name: L.name, subtitle: L.subtitle, privacyPolicyUrl: L.privacyPolicyUrl };
  if (infoLoc) await patch('appInfoLocalizations', infoLoc.id, infoAttrs);
  else await create('appInfoLocalizations', { locale: LOCALE, ...infoAttrs }, { appInfo: rel('appInfos', info.id) });
  console.log('✓ name, subtitle, privacy policy URL');

  await patch('appInfos', info.id, undefined, {
    primaryCategory: rel('appCategories', L.primaryCategory),
    secondaryCategory: rel('appCategories', L.secondaryCategory),
  });
  console.log('✓ categories');

  const age = await api('GET', `/v1/appInfos/${info.id}/ageRatingDeclaration`);
  // Send only the fields this API version knows, so a renamed or new field doesn't fail the whole call.
  const known = Object.fromEntries(Object.entries(AGE_RATING).filter(([k]) => k in age.data.attributes));
  await patch('ageRatingDeclarations', age.data.id, known);
  const unknown = Object.keys(age.data.attributes).filter((k) => !(k in AGE_RATING));
  console.log('✓ age rating', unknown.length ? `(not set: ${unknown.join(', ')})` : '');

  if (!version) throw new Error('No App Store version to fill. Create version 1.0.0 in App Store Connect first.');
  await patch('appStoreVersions', version.id, { copyright: L.copyright, versionString: L.versionString });
  const verLocs = (await api('GET', `/v1/appStoreVersions/${version.id}/appStoreVersionLocalizations`)).data;
  const verLoc = verLocs.find((l) => l.attributes.locale === LOCALE);
  const verAttrs = {
    description: L.description,
    keywords: L.keywords,
    promotionalText: L.promotionalText,
    supportUrl: L.supportUrl,
    marketingUrl: L.marketingUrl,
    whatsNew: L.whatsNew,
  };
  if (verLoc) await patch('appStoreVersionLocalizations', verLoc.id, verAttrs);
  else await create('appStoreVersionLocalizations', { locale: LOCALE, ...verAttrs }, { appStoreVersion: rel('appStoreVersions', version.id) });
  console.log('✓ description, keywords, promotional text, support + marketing URLs, copyright');

  const review = await api('GET', `/v1/appStoreVersions/${version.id}/appStoreReviewDetail`).catch(() => null);
  const reviewAttrs = { ...L.review };
  if (process.env.ASC_REVIEW_PASSWORD) reviewAttrs.demoAccountPassword = process.env.ASC_REVIEW_PASSWORD;
  if (process.env.ASC_REVIEW_PHONE) reviewAttrs.contactPhone = process.env.ASC_REVIEW_PHONE;
  if (review?.data) await patch('appStoreReviewDetails', review.data.id, reviewAttrs);
  else if (!reviewAttrs.contactPhone) console.log('✗ review details skipped: Apple needs a phone to create them (ASC_REVIEW_PHONE="+1 …")');
  else await create('appStoreReviewDetails', reviewAttrs, { appStoreVersion: rel('appStoreVersions', version.id) });
  if (review?.data || reviewAttrs.contactPhone) console.log('✓ review contact, demo account, notes',
    process.env.ASC_REVIEW_PASSWORD ? '' : '(no password: set ASC_REVIEW_PASSWORD)',
    process.env.ASC_REVIEW_PHONE ? '' : '(no phone: set ASC_REVIEW_PHONE)');

  const builds = (await api('GET', `/v1/builds?filter[app]=${app.id}&filter[processingState]=VALID&sort=-uploadedDate&limit=1`)).data;
  if (builds[0]) {
    await api('PATCH', `/v1/appStoreVersions/${version.id}/relationships/build`, rel('builds', builds[0].id));
    console.log('✓ build', builds[0].attributes.version, 'attached to version', version.attributes.versionString);
  }
}

async function screenshots(dir, displayType = 'APP_IPHONE_67') {
  const { version } = await context();
  const files = readdirSync(dir).filter((f) => f.endsWith('.png')).sort().map((f) => join(dir, f));
  if (!files.length) throw new Error(`No .png files in ${dir}`);
  const loc = (await api('GET', `/v1/appStoreVersions/${version.id}/appStoreVersionLocalizations`)).data.find((l) => l.attributes.locale === LOCALE);
  if (!loc) throw new Error('Run `metadata` first (no en-US version localization).');
  const sets = (await api('GET', `/v1/appStoreVersionLocalizations/${loc.id}/appScreenshotSets`)).data;
  let set = sets.find((s) => s.attributes.screenshotDisplayType === displayType);
  if (set) {
    for (const s of (await api('GET', `/v1/appScreenshotSets/${set.id}/appScreenshots`)).data) await api('DELETE', `/v1/appScreenshots/${s.id}`);
  } else {
    set = (await create('appScreenshotSets', { screenshotDisplayType: displayType }, { appStoreVersionLocalization: rel('appStoreVersionLocalizations', loc.id) })).data;
  }
  for (const file of files) {
    const bytes = readFileSync(file);
    const shot = (await create('appScreenshots', { fileName: basename(file), fileSize: statSync(file).size }, { appScreenshotSet: rel('appScreenshotSets', set.id) })).data;
    for (const op of shot.attributes.uploadOperations) {
      const res = await fetch(op.url, {
        method: op.method,
        headers: Object.fromEntries(op.requestHeaders.map((h) => [h.name, h.value])),
        body: bytes.subarray(op.offset, op.offset + op.length),
      });
      if (!res.ok) throw new Error(`upload ${basename(file)} → ${res.status} ${await res.text()}`);
    }
    await patch('appScreenshots', shot.id, { uploaded: true, sourceFileChecksum: createHash('md5').update(bytes).digest('hex') });
    console.log('✓ screenshot', basename(file));
  }
}

// Free everywhere: no price tier to choose and no purchases in the app.
async function pricing() {
  const { app } = await context();
  const schedule = await api('GET', `/v1/apps/${app.id}/appPriceSchedule`).catch(() => null);
  const prices = schedule?.data && await api('GET', `/v1/appPriceSchedules/${schedule.data.id}/manualPrices?limit=1`).catch(() => null);
  if (prices?.data?.length) console.log('✓ price already set');
  else {
    const points = (await api('GET', `/v1/apps/${app.id}/appPricePoints?filter[territory]=USA&limit=200`)).data;
    const free = points.find((p) => Number(p.attributes.customerPrice) === 0);
    if (!free) throw new Error('No free price point for the USA');
    await api('POST', '/v1/appPriceSchedules', {
      data: {
        type: 'appPriceSchedules',
        relationships: {
          app: rel('apps', app.id),
          baseTerritory: rel('territories', 'USA'),
          manualPrices: { data: [{ type: 'appPrices', id: '${price}' }] },
        },
      },
      included: [{
        type: 'appPrices',
        id: '${price}',
        attributes: { startDate: null, endDate: null },
        relationships: { appPricePoint: rel('appPricePoints', free.id) },
      }],
    });
    console.log('✓ price: free');
  }
  const availability = await api('GET', `/v1/apps/${app.id}/appAvailabilityV2`).catch(() => null);
  if (availability?.data) return console.log('✓ availability already set');
  const territories = [];
  for (let next = '/v1/territories?limit=200'; next; ) {
    const page = await api('GET', next);
    territories.push(...page.data);
    next = page.links?.next?.replace('https://api.appstoreconnect.apple.com', '');
  }
  const local = (t) => `\${${t.id}}`;
  await api('POST', '/v2/appAvailabilities', {
    data: {
      type: 'appAvailabilities',
      attributes: { availableInNewTerritories: true },
      relationships: {
        app: rel('apps', app.id),
        territoryAvailabilities: { data: territories.map((t) => ({ type: 'territoryAvailabilities', id: local(t) })) },
      },
    },
    included: territories.map((t) => ({
      type: 'territoryAvailabilities',
      id: local(t),
      attributes: { available: true },
      relationships: { territory: rel('territories', t.id) },
    })),
  });
  console.log('✓ available in', territories.length, 'territories');
}

async function newestBuild(app, number) {
  const builds = (await api('GET', `/v1/builds?filter[app]=${app.id}&filter[version]=${number}&limit=1`)).data;
  if (!builds[0]) throw new Error(`Build ${number} isn't in App Store Connect yet`);
  if (builds[0].attributes.processingState !== 'VALID') throw new Error(`Build ${number} is ${builds[0].attributes.processingState}`);
  return builds[0];
}

// External TestFlight: test information, an external group holding the build, then Beta App Review.
async function testflight(number) {
  const L = LISTING;
  const { app } = await context();
  const build = await newestBuild(app, number);
  const beta = {
    description: 'Agent Checklist tells you when a Claude Code or Codex session on your computer finishes, needs your input, or fails, with a push notification and an alert list on your phone.',
    feedbackEmail: L.review.contactEmail,
    marketingUrl: L.marketingUrl,
    privacyPolicyUrl: L.privacyPolicyUrl,
  };
  const locs = (await api('GET', `/v1/apps/${app.id}/betaAppLocalizations`)).data;
  const loc = locs.find((l) => l.attributes.locale === 'en-US');
  if (loc) await patch('betaAppLocalizations', loc.id, beta);
  else await create('betaAppLocalizations', { locale: 'en-US', ...beta }, { app: rel('apps', app.id) });
  console.log('✓ test information');

  const detail = (await api('GET', `/v1/apps/${app.id}/betaAppReviewDetail`)).data;
  await patch('betaAppReviewDetails', detail.id, {
    contactFirstName: L.review.contactFirstName,
    contactLastName: L.review.contactLastName,
    contactEmail: L.review.contactEmail,
    contactPhone: process.env.ASC_REVIEW_PHONE,
    demoAccountName: L.review.demoAccountName,
    demoAccountPassword: process.env.ASC_REVIEW_PASSWORD,
    demoAccountRequired: true,
    notes: L.review.notes,
  });
  console.log('✓ beta review details');

  const groups = (await api('GET', `/v1/apps/${app.id}/betaGroups`)).data;
  const group = groups.find((g) => !g.attributes.isInternalGroup)
    ?? (await create('betaGroups', { name: 'Testers' }, { app: rel('apps', app.id) })).data;
  await api('POST', `/v1/betaGroups/${group.id}/relationships/builds`, { data: [{ type: 'builds', id: build.id }] });
  console.log('✓ build', number, 'in external group', group.attributes.name);

  await create('betaAppReviewSubmissions', {}, { build: rel('builds', build.id) });
  console.log('✓ build', number, 'submitted to Beta App Review');
}

// App Store: attach the build, then send the version to App Review. Refuses if Apple says something is missing.
async function submit(number) {
  const { app, version } = await context();
  const build = await newestBuild(app, number);
  await api('PATCH', `/v1/appStoreVersions/${version.id}/relationships/build`, rel('builds', build.id));
  console.log('✓ build', number, 'attached to version', version.attributes.versionString);
  if (!app.attributes.contentRightsDeclaration) {
    await patch('apps', app.id, { contentRightsDeclaration: 'DOES_NOT_USE_THIRD_PARTY_CONTENT' });
    console.log('✓ content rights: no third-party content');
  }
  const open = (await api('GET', `/v1/reviewSubmissions?filter[app]=${app.id}&filter[platform]=IOS&filter[state]=READY_FOR_REVIEW`)).data[0];
  const submission = open ?? (await create('reviewSubmissions', { platform: 'IOS' }, { app: rel('apps', app.id) })).data;
  const items = open ? (await api('GET', `/v1/reviewSubmissions/${open.id}/items`)).data : [];
  if (!items.length) await create('reviewSubmissionItems', {}, { reviewSubmission: rel('reviewSubmissions', submission.id), appStoreVersion: rel('appStoreVersions', version.id) });
  await patch('reviewSubmissions', submission.id, { submitted: true });
  console.log('✓ version', version.attributes.versionString, 'submitted to App Review');
}

// Takes back a submission still waiting for App Review, so another build can be attached and submitted again.
async function cancel() {
  const { app } = await context();
  const subs = (await api('GET', `/v1/reviewSubmissions?filter[app]=${app.id}&filter[platform]=IOS&filter[state]=WAITING_FOR_REVIEW,READY_FOR_REVIEW`)).data;
  if (!subs.length) return console.log('nothing waiting for review');
  for (const sub of subs) {
    await patch('reviewSubmissions', sub.id, { canceled: true });
    console.log('✓ submission', sub.id, 'canceled');
  }
}

const [cmd, arg, arg2] = process.argv.slice(2);
const run = { status, 'new-version': newVersion, metadata, pricing, screenshots: () => screenshots(arg, arg2), testflight: () => testflight(arg), submit: () => submit(arg), cancel }[cmd];
if (!run) {
  console.error('usage: asc.mjs status | new-version | metadata | pricing | screenshots DIR [DISPLAY_TYPE] | testflight BUILD | submit BUILD | cancel');
  process.exit(2);
}
run().catch((e) => {
  console.error(e.message);
  process.exit(1);
});
