// Renders ad.html to out/agent-ping-ad.mp4 (1080x1920, 30 fps; --landscape: agent-ping-ad-landscape.mp4, 1920x1080) with sound effects synthesized from window.CUES,
// mixed over music.wav (from window.MUSIC_START) when that file is there.
// Usage: node render.mjs            full video
//        node render.mjs 2 9.5 18   stills at those seconds, as out/still-<t>.png
//        node render.mjs --landscape [stills...]
//        node render.mjs --hook=walk   another hook (stuck, babysit, walk, agents, design, study, youtube, gym, yolo,
//                                  checklist-track, checklist-monday, names-sidebar, names-alerts); stuck is the default
import { chromium } from 'playwright-core';
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const here = fileURLToPath(new URL('.', import.meta.url));
const out = `${here}out`;
mkdirSync(out, { recursive: true });
const landscape = process.argv.includes('--landscape');
const hook = (process.argv.find(a => a.startsWith('--hook=')) || '--hook=stuck').slice(7);
const FPS = 30, W = landscape ? 1920 : 1080, H = landscape ? 1080 : 1920, RATE = 48000;
const name = `agent-ping-ad${hook === 'stuck' ? '' : `-${hook}`}${landscape ? '-landscape' : ''}`;
const CHROME = process.env.CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';

const browser = await chromium.launch({ executablePath: CHROME });
const page = await browser.newPage({ viewport: { width: W, height: H }, deviceScaleFactor: 1 });
await page.goto(`file://${here}ad.html?hook=${hook}${landscape ? '&f=landscape' : ''}`);
await page.evaluate(() => Promise.all([...document.images].map(i => i.decode())));
const { duration, cues, musicStart } = await page.evaluate(() => ({ duration: window.DURATION, cues: window.CUES, musicStart: window.MUSIC_START }));

const stills = process.argv.slice(2).filter(a => !a.startsWith('--')).map(Number);
if (stills.length) {
  for (const t of stills) {
    await page.evaluate(t => render(t), t);
    await page.screenshot({ path: `${out}/still-${name}-${t}.png` });
  }
  await browser.close();
  process.exit(0);
}

writeFileSync(`${out}/audio.wav`, wav(synth(duration, cues)));
// Music under the effects: ducked by them (so the chimes cut through), faded out at the end, limited.
const music = existsSync(`${here}music.wav`);
const audio = music
  ? ['-ss', String(musicStart), '-t', String(duration), '-i', `${here}music.wav`, '-filter_complex',
     `[1:a]aformat=channel_layouts=stereo,asplit[fx][key];` +
     `[2:a]volume=0.55,afade=t=in:d=1.2:curve=qsin,afade=t=out:st=${duration - 0.6}:d=0.6[m];` +
     `[m][key]sidechaincompress=threshold=0.04:ratio=3:attack=5:release=300[md];` +
     `[md][fx]amix=inputs=2:normalize=0,volume=1.8,alimiter=limit=0.9:level=false[a]`, '-map', '0:v', '-map', '[a]']
  : [];
const ff = spawn('ffmpeg', ['-y', '-loglevel', 'error', '-f', 'image2pipe', '-framerate', String(FPS), '-i', '-',
  '-i', `${out}/audio.wav`, ...audio, '-c:v', 'libx264', '-preset', 'slow', '-crf', '17', '-pix_fmt', 'yuv420p',
  '-c:a', 'aac', '-b:a', '192k', '-shortest', '-movflags', '+faststart', `${out}/${name}.mp4`], { stdio: ['pipe', 'inherit', 'inherit'] });
const frames = Math.round(duration * FPS);
for (let f = 0; f < frames; f++) {
  await page.evaluate(t => render(t), f / FPS);
  const png = await page.screenshot({ type: 'png' });
  if (!ff.stdin.write(png)) await new Promise(r => ff.stdin.once('drain', r));
  if (f % 60 === 0) process.stdout.write(`frame ${f}/${frames}\n`);
}
ff.stdin.end();
await new Promise((r, j) => ff.on('close', c => (c ? j(new Error(`ffmpeg exited ${c}`)) : r())));
await browser.close();
console.log(`${out}/${name}.mp4`);

// Sound effects: a clock that ticks faster as the wait drags on, key clicks, notification chimes, low hits on cuts.
function synth(duration, cues) {
  const buf = new Float32Array(Math.ceil(duration * RATE));
  const add = (at, len, fn) => {
    const s0 = Math.round(at * RATE);
    for (let i = 0; i < len * RATE && s0 + i < buf.length; i++) buf[s0 + i] += fn(i / RATE);
  };
  let seed = 7;
  const rnd = () => ((seed = (seed * 16807) % 2147483647) / 2147483647) * 2 - 1;

  // Ticks: steady while the agent works, accelerating once it is stuck waiting.
  const [t0, t1, accel = 1.7, base = 0.25] = cues.tick || [0, 0];
  for (let t = t0, n = 0; t < t1; n++) {
    const f = n % 2 ? 1800 : 2400;
    const g = Math.min(1, 0.25 + t / 0.8);  // ease in, so the first frame is not a jolt
    add(t, 0.03, x => g * 0.22 * Math.sin(2 * Math.PI * f * x) * Math.exp(-x * 160));
    t += t < accel ? base : Math.max(0.05, 0.22 * (1 - (t - accel) / (t1 - accel)));
  }
  for (const [a, b] of cues.type)
    for (let t = a; t < b; t += 0.035 + 0.03 * Math.abs(rnd()))
      add(t, 0.012, x => Math.min(1, 0.3 + t / 0.8) * 0.18 * rnd() * Math.exp(-x * 400));
  // Clicks: a tile popping in, switching back to a window.
  for (const at of cues.click || [])
    add(at, 0.04, x => 0.3 * rnd() * Math.exp(-x * 700) + 0.12 * Math.sin(2 * Math.PI * 2600 * x) * Math.exp(-x * 220));
  for (const at of cues.ding)
    for (const [dt, f, v] of [[0, 1318.5, 0.32], [0.09, 1975.5, 0.26]])
      add(at + dt, 1.2, x => v * (Math.sin(2 * Math.PI * f * x) + 0.25 * Math.sin(4 * Math.PI * f * x)) * Math.exp(-x * 5) * Math.min(1, x * 400));
  // Booms for the big beats: a kick that sweeps from 120 Hz down to 45 Hz.
  for (const at of cues.boom)
    add(at, 0.6, x => 0.7 * Math.sin(2 * Math.PI * (45 * x + 75 * (1 - Math.exp(-x * 12)) / 12)) * Math.exp(-x * 7) * Math.min(1, x * 300)
      + 0.08 * rnd() * Math.exp(-x * 40));
  // Swooshes where something moves in: noise through a band-pass that sweeps up into the cut, loudest at `at`, then trails off.
  // `size` scales length, pitch and level, so 1 is a scene change and ~0.4 a small swish.
  for (const [at, size] of cues.whoosh) {
    const rise = 0.32 * size, len = rise + 0.3 * size;
    let low = 0, band = 0;
    add(Math.max(0, at - rise), len, x => {
      const k = x / rise, fc = k < 1 ? 350 + 3200 * size * k * k : (350 + 3200 * size) * Math.exp(-(x - rise) * 4);
      const f = 2 * Math.sin(Math.PI * Math.min(fc, 8000) / RATE);
      low += f * band; band += f * (rnd() - low - 0.7 * band);
      const env = k < 1 ? k ** 2.2 : Math.exp(-(x - rise) / (0.07 * size + 0.02));
      return 0.55 * Math.min(1, size + 0.3) * band * env;
    });
  }
  const peak = buf.reduce((m, v) => Math.max(m, Math.abs(v)), 0);
  if (peak > 0.95) for (let i = 0; i < buf.length; i++) buf[i] *= 0.95 / peak;
  return buf;
}

function wav(samples) {
  const b = Buffer.alloc(44 + samples.length * 2);
  b.write('RIFF', 0); b.writeUInt32LE(36 + samples.length * 2, 4); b.write('WAVEfmt ', 8);
  b.writeUInt32LE(16, 16); b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22); b.writeUInt32LE(RATE, 24);
  b.writeUInt32LE(RATE * 2, 28); b.writeUInt16LE(2, 32); b.writeUInt16LE(16, 34); b.write('data', 36);
  b.writeUInt32LE(samples.length * 2, 40);
  samples.forEach((v, i) => b.writeInt16LE(Math.round(Math.max(-1, Math.min(1, v)) * 32767), 44 + i * 2));
  return b;
}
