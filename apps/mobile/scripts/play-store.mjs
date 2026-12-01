#!/usr/bin/env node
// Pushes a Google Play store listing kept in files, through the Play Developer API (copied from the kita repo; keep
// the two in step). Works for any app the service
// account can reach; nothing here is specific to kita.
//
//   node scripts/play-store.mjs push store/android            # details, listings and graphics, in one edit
//   node scripts/play-store.mjs push store/android --dry-run  # validate against Play, then throw the edit away
//   node scripts/play-store.mjs tracks store/android          # what's on each track
//   node scripts/play-store.mjs rollout store/android alpha   # release that track's draft to all its testers
//   node scripts/play-store.mjs promote store/android internal alpha   # put internal's newest release on alpha, released
//
// The store folder holds:
//   store.json                        { "packageName": "...", "details": { defaultLanguage, contactEmail, ... } }
//   listings/<lang>/title.txt         also shortDescription.txt, fullDescription.txt (and optional video.txt)
//   images/icon.png                   also featureGraphic.png, phoneScreenshots/*.png, sevenInchScreenshots/ ...
//   images/<lang>/...                 optional per-language graphics; otherwise images/ applies to every language
//
// Credentials: a service-account JSON key, from $GOOGLE_PLAY_KEY or ~/.config/google-play/service-account.json.
// The account needs "Manage store presence" in Play Console → Users and permissions.
import { createHash, createSign } from 'node:crypto';
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';

const API = 'https://androidpublisher.googleapis.com/androidpublisher/v3/applications';
const UPLOAD = 'https://androidpublisher.googleapis.com/upload/androidpublisher/v3/applications';
const TEXT_FIELDS = { title: 30, shortDescription: 80, fullDescription: 4000, video: 2048 };
// Image types Play accepts: single images, then folders of screenshots (up to 8 each).
const SINGLE = ['icon', 'featureGraphic', 'promoGraphic', 'tvBanner'];
const MULTI = ['phoneScreenshots', 'sevenInchScreenshots', 'tenInchScreenshots', 'tvScreenshots', 'wearScreenshots'];

const [command, dirArg, ...flags] = process.argv.slice(2);
const dryRun = flags.includes('--dry-run');
if (!['push', 'tracks', 'rollout', 'promote'].includes(command) || !dirArg || (command === 'rollout' && !flags[0]) ||
    (command === 'promote' && !flags[1])) {
  console.error('usage: play-store.mjs push|tracks <store dir> [--dry-run] | rollout <store dir> <track> | promote <store dir> <from> <to>');
  process.exit(2);
}
const dir = resolve(dirArg);
const config = JSON.parse(readFileSync(join(dir, 'store.json'), 'utf8'));
const pkg = config.packageName;

async function accessToken() {
  const keyPath = process.env.GOOGLE_PLAY_KEY ?? join(homedir(), '.config/google-play/service-account.json');
  const key = JSON.parse(readFileSync(keyPath, 'utf8'));
  const b64 = (o) => Buffer.from(JSON.stringify(o)).toString('base64url');
  const now = Math.floor(Date.now() / 1000);
  const claims = { iss: key.client_email, scope: 'https://www.googleapis.com/auth/androidpublisher', aud: key.token_uri, iat: now, exp: now + 3600 };
  const unsigned = `${b64({ alg: 'RS256', typ: 'JWT' })}.${b64(claims)}`;
  const signature = createSign('RSA-SHA256').update(unsigned).sign(key.private_key, 'base64url');
  const res = await fetch(key.token_uri, {
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams({ grant_type: 'urn:ietf:params:oauth:grant-type:jwt-bearer', assertion: `${unsigned}.${signature}` }),
  });
  const body = await res.json();
  if (!body.access_token) throw new Error(`Google sign-in failed: ${JSON.stringify(body)}`);
  return body.access_token;
}

const token = await accessToken();

async function call(method, url, body, contentType = 'application/json') {
  const res = await fetch(url, {
    method,
    headers: { authorization: `Bearer ${token}`, ...(body !== undefined ? { 'content-type': contentType } : {}) },
    body: body === undefined ? undefined : contentType === 'application/json' ? JSON.stringify(body) : body,
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${url.replace(API, '')} → ${res.status}\n${text}`);
  return text ? JSON.parse(text) : {};
}

const read = (path) => (existsSync(path) ? readFileSync(path, 'utf8').trim() : undefined);
const pngs = (path) =>
  existsSync(path) && statSync(path).isDirectory()
    ? readdirSync(path).filter((f) => /\.(png|jpe?g)$/i.test(f)).sort().map((f) => join(path, f))
    : [];
const sha256 = (path) => createHash('sha256').update(readFileSync(path)).digest('hex');
const mime = (path) => (/\.png$/i.test(path) ? 'image/png' : 'image/jpeg');

const edit = await call('POST', `${API}/${pkg}/edits`);
const base = `${API}/${pkg}/edits/${edit.id}`;

try {
  if (command === 'tracks') {
    for (const t of (await call('GET', `${base}/tracks`)).tracks ?? []) {
      const releases = (t.releases ?? []).map((r) => `${r.status} ${r.name ?? ''} [${(r.versionCodes ?? []).join(', ')}]`);
      console.log(`${t.track}: ${releases.join('; ') || 'empty'}`);
    }
    await call('DELETE', base);
    process.exit(0);
  }

  // `eas submit` uploads a draft; this releases it. A draft replaces whatever the track had, so only it is sent back.
  if (command === 'rollout') {
    const name = flags[0];
    const track = await call('GET', `${base}/tracks/${name}`);
    const draft = (track.releases ?? []).find((r) => r.status === 'draft');
    if (!draft) throw new Error(`No draft on ${name}`);
    await call('PUT', `${base}/tracks/${name}`, { track: name, releases: [{ ...draft, status: 'completed' }] });
    await call('POST', `${base}:commit`);
    console.log(`${name}: completed ${draft.name ?? ''} [${(draft.versionCodes ?? []).join(', ')}]`);
    process.exit(0);
  }

  // A build `eas submit` sent to the wrong track (the default profile goes to internal) can't be uploaded again: Play
  // refuses a version code twice. This puts the newest release of one track on another, released to its testers.
  if (command === 'promote') {
    const [from, to] = flags;
    const source = await call('GET', `${base}/tracks/${from}`);
    const newest = (source.releases ?? []).sort((a, b) =>
      Math.max(...(b.versionCodes ?? [0]).map(Number)) - Math.max(...(a.versionCodes ?? [0]).map(Number)))[0];
    if (!newest) throw new Error(`Nothing on ${from}`);
    await call('PUT', `${base}/tracks/${to}`, { track: to, releases: [{ ...newest, status: 'completed' }] });
    await call('POST', `${base}:commit`);
    console.log(`${to}: completed ${newest.name ?? ''} [${(newest.versionCodes ?? []).join(', ')}]`);
    process.exit(0);
  }

  if (config.details) {
    await call('PATCH', `${base}/details`, config.details);
    console.log('details:', Object.keys(config.details).join(', '));
  }

  const langs = existsSync(join(dir, 'listings')) ? readdirSync(join(dir, 'listings')).filter((l) => !l.startsWith('.')) : [];
  for (const lang of langs) {
    const listing = { language: lang };
    for (const [field, max] of Object.entries(TEXT_FIELDS)) {
      const value = read(join(dir, 'listings', lang, `${field}.txt`));
      if (value === undefined) continue;
      if ([...value].length > max) throw new Error(`${lang}/${field}.txt is ${[...value].length} characters; Play allows ${max}`);
      listing[field] = value;
    }
    await call('PUT', `${base}/listings/${lang}`, listing);
    console.log(`listing ${lang}: ${Object.keys(listing).filter((k) => k !== 'language').join(', ')}`);

    // Graphics: replace a type only when the files differ from what Play has (compared by SHA-256).
    const imageDir = existsSync(join(dir, 'images', lang)) ? join(dir, 'images', lang) : join(dir, 'images');
    for (const type of [...SINGLE, ...MULTI]) {
      const files = SINGLE.includes(type)
        ? [`${type}.png`, `${type}.jpg`].map((f) => join(imageDir, f)).filter(existsSync)
        : pngs(join(imageDir, type));
      if (!files.length) continue;
      const current = (await call('GET', `${base}/listings/${lang}/${type}`)).images ?? [];
      const same = current.length === files.length && files.every((f, i) => current[i]?.sha256 === sha256(f));
      if (same) {
        console.log(`  ${type}: unchanged`);
        continue;
      }
      await call('DELETE', `${base}/listings/${lang}/${type}`);
      for (const f of files) {
        await call('POST', `${UPLOAD}/${pkg}/edits/${edit.id}/listings/${lang}/${type}?uploadType=media`, readFileSync(f), mime(f));
      }
      console.log(`  ${type}: uploaded ${files.length}`);
    }
  }

  if (dryRun) {
    await call('POST', `${base}:validate`);
    await call('DELETE', base);
    console.log('Valid. Dry run: nothing was saved.');
  } else {
    await call('POST', `${base}:commit`);
    console.log(`Saved to Google Play (${pkg}).`);
  }
} catch (e) {
  await call('DELETE', base).catch(() => {});
  console.error(e.message);
  process.exit(1);
}
