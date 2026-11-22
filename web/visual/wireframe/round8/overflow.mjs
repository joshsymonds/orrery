// Checks that no round 8 page is wider than its window. It takes no picture: it opens each page in a headless browser
// and reads lengths from the DOM (scrollWidth, clientWidth, bounding boxes). Nothing is written anywhere.
//   PLAYWRIGHT_CORE=<a node_modules directory that holds playwright-core> node overflow.mjs [scenario-id ...]
// CHROMIUM names the browser binary when it is not the system's.
//
// What is measured, for every scenario:
//   the drawing alone (the address ends in &bare): the desk's at 1440, 1100 and 1000 (the last is what the narrow
//   frame shows), the phone's at 412;
//   the frame around it, with the wireframe's own bar: desk.html and narrow.html at 1440 and 1100, phone.html at 1440
//   and 1100;
// and for the board and the catalogue at 1440 and 1100.
// A page fails when:
//   the document is wider than the window, so the whole page would scroll sideways;
//   an element ends to the right of the window and nothing between it and the page clips or scrolls it;
//   an element's content is wider than its own box and the box lets it spill (overflow is visible).
// It also reads two grounds, since check.mjs has no styles: a pane must be on a different ground from the chat, and a
// pane opened from the title's work link must be held by a bracket in the colour of the band under the head, and the
// lit name must be on that ground.
// check.mjs cannot see any of this: it has no layout. Run both before a commit.
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const here = path.dirname(fileURLToPath(import.meta.url));
if (!process.env.PLAYWRIGHT_CORE) { console.error('overflow: set PLAYWRIGHT_CORE to a node_modules directory that holds playwright-core'); process.exit(1); }
const require = createRequire(path.join(path.resolve(process.env.PLAYWRIGHT_CORE), '/'));
const { chromium } = require('playwright-core');

const want = process.argv.slice(2);
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || '/run/current-system/sw/bin/chromium', headless: true });
const problems = [];

// measure runs in the page: it returns what is too wide, as sentences.
const measure = () => {
  const vw = document.documentElement.clientWidth;
  const out = [];
  // An element is named by its tag and classes, and in the catalogue by the cell it is in.
  const name = (el) => `${el.tagName.toLowerCase()}${el.className && typeof el.className === 'string' ? `.${el.className.trim().split(/\s+/).join('.')}` : ''}${el.closest('.cell') ? ` in ${el.closest('.cell').querySelector('.name').textContent}` : ''}`;
  if (document.documentElement.scrollWidth > vw + 1) out.push(`the page is ${document.documentElement.scrollWidth} wide in a window of ${vw}`);
  const clipped = (el) => { for (let p = el.parentElement; p && p !== document.documentElement; p = p.parentElement) if (getComputedStyle(p).overflowX !== 'visible') return true; return false; };
  for (const el of document.querySelectorAll('body *')) {
    if (el.closest('svg') || el.closest('.show-tip') || el.querySelector('.show-tip')) continue;
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height) continue;
    if (r.right > vw + 1 && !clipped(el)) out.push(`${name(el)} ends at ${Math.round(r.right)} in a window of ${vw}`);
    else if (el.clientWidth > 0 && el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).overflowX === 'visible') out.push(`${name(el)} holds ${el.scrollWidth} in a box of ${el.clientWidth}`);
    if (out.length >= 4) break;
  }
  // A pane is another surface than the chat, and a pane opened from the subject is held by a bracket in the subject's
  // own colour. Both are read from the computed grounds, not from a picture.
  const ground = (el) => getComputedStyle(el).backgroundColor;
  const chat = document.querySelector('.ccols > .page, .app.touch > .page');
  const pane = document.querySelector('.cpane > .page, .sheet.tall');
  if (chat && pane && ground(chat) === ground(pane)) out.push(`the pane is on the chat's ground (${ground(pane)})`);
  const band = document.querySelector('.subject.open > .wband');
  const name8 = document.querySelector('.wlink.on');
  const bracket = document.querySelector('.cpane.from-sub, .sheet-scrim.rec:not(.act)');
  if (bracket && (!band || ground(band) !== ground(bracket))) out.push(`a pane opened from the title's work link is not held by a bracket in the band's colour`);
  if (bracket && name8 && ground(name8) !== ground(bracket)) out.push(`the lit work link is not on the bracket's ground`);
  return out;
};

// open gives a page of one file at one width, with its fonts loaded.
const open = async (file, width, height) => {
  const ctx = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, reducedMotion: 'reduce' });
  const page = await ctx.newPage();
  page.on('pageerror', (e) => problems.push(`${file} at ${width}: ${e.message}`));
  await page.goto(`file://${here}/${file}`);
  await page.evaluate(() => document.fonts.ready);
  return { ctx, page };
};

const lister = await open('desk.html', 1440, 900);
const scenarios = await lister.page.evaluate(() => O.scenarios.map((s) => ({ id: s.id, desk: !!s.desk, phone: !!s.phone })));
await lister.ctx.close();

let count = 0;
// Each run opens one file at one width and shows every scenario in it in turn, by its address.
const RUNS = [
  ['desk.html', 1440, 900, true, 'desk'], ['desk.html', 1100, 900, true, 'desk'], ['desk.html', 1000, 900, true, 'desk'], ['phone.html', 412, 892, true, 'phone'],
  ['desk.html', 1440, 900, false, 'desk'], ['desk.html', 1100, 900, false, 'desk'], ['narrow.html', 1440, 900, false, 'desk'], ['narrow.html', 1100, 900, false, 'desk'],
  ['phone.html', 1440, 1000, false, 'phone'], ['phone.html', 1100, 1000, false, 'phone'],
];
for (const [file, width, height, bare, kind] of RUNS) {
  const { ctx, page } = await open(file, width, height);
  for (const s of scenarios) {
    if (!s[kind] || (want.length && !want.includes(s.id))) continue;
    await page.evaluate((hash) => { location.hash = hash; O.show(); return document.fonts.ready; }, `${s.id}${bare ? '&bare' : ''}`);
    // The narrow frame shows the desk's drawing in a frame of its own; wait for that document, not for time.
    const holder = await page.$('[data-stage] iframe');
    if (holder) await (await holder.contentFrame()).waitForLoadState('load');
    const found = await page.evaluate(measure);
    count += 1;
    for (const f of found) problems.push(`${file}#${s.id}${bare ? ' (the drawing alone)' : ''} at ${width}: ${f}`);
  }
  await ctx.close();
}
if (!want.length) {
  for (const file of ['index.html', 'catalog.html']) for (const width of [1440, 1100]) {
    const { ctx, page } = await open(file, width, 900);
    count += 1;
    for (const f of await page.evaluate(measure)) problems.push(`${file} at ${width}: ${f}`);
    await ctx.close();
  }
}
await browser.close();
if (problems.length) { console.error(problems.join('\n')); console.error(`\n${problems.length} problem${problems.length === 1 ? '' : 's'} in ${count} pages.`); process.exit(1); }
console.log(`${count} pages measured: none is wider than its window, and nothing spills out of its box.`);
