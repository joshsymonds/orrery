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
// It also reads the look and the links, since check.mjs has no styles. At the desk, for every page with something
// opened: the middle card and the conversation's card are rounded and on different grounds; the frame that holds them
// is on a third; the tab in the inbox, or on its rail under 1250, is on the frame's ground and touches it; and in the
// tab the conversation's row is on the conversation card's ground and the open thing's row on the middle card's. On
// touch: a sheet is on a different ground from the chat, and one opened from the title's work link is held by a bracket
// in the colour of the band under the head, with the lit name on that ground.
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
    // The tab runs out of its project's card to the inbox's edge on purpose: that is how it reaches the frame.
    if ((el.matches('.dir') || el.matches('.dir-kids')) && el.querySelector('[data-tab]')) continue;
    // A neck runs out of the tab on purpose: the conversation's row into the conversation's ground, the open thing's
    // row or mark into its card.
    if (el.closest('.app[data-side="explore"]') && (el.matches('[data-tab], [data-tab] .dgroup, [data-tab] .vdes') || (el.matches('.vproj') && el.querySelector('[data-tab]')))) continue;
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height) continue;
    if (r.right > vw + 1 && !clipped(el)) out.push(`${name(el)} ends at ${Math.round(r.right)} in a window of ${vw}`);
    else if (el.clientWidth > 0 && el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).overflowX === 'visible') out.push(`${name(el)} holds ${el.scrollWidth} in a box of ${el.clientWidth}`);
    if (out.length >= 4) break;
  }
  // The look and the links are read from computed styles and boxes, not from a picture.
  const ground = (el) => { const c = getComputedStyle(el); return `${c.backgroundColor} ${c.backgroundImage}`; };
  const colour = (el) => getComputedStyle(el).backgroundColor;
  const shown = (sel) => [...document.querySelectorAll(sel)].find((el) => el.getClientRects().length);
  // On touch: a sheet is another surface than the chat, and one opened from the title's work link is held by a bracket
  // in the colour of the band under the head, with the lit name on that ground.
  const chat = document.querySelector('.app.touch > .page');
  const sheet = document.querySelector('.sheet.tall');
  if (chat && sheet && colour(chat) === colour(sheet)) out.push(`the sheet is on the chat's ground (${colour(sheet)})`);
  const band = document.querySelector('.subject.open > .wband');
  const name8 = document.querySelector('.wlink.on');
  const bracket = document.querySelector('.sheet-scrim.rec:not(.act)');
  if (bracket && (!band || colour(band) !== colour(bracket))) out.push(`a sheet opened from the title's work link is not held by a bracket in the band's colour`);
  if (bracket && name8 && colour(name8) !== colour(bracket)) out.push(`the lit work link is not on the bracket's ground`);
  // At the desk (D11): what was opened and its conversation are two rounded cards on different grounds, held in one
  // frame on the bracket's ground; the inbox's tab (or the rail's) is on that ground too and touches the frame; and in
  // the tab the conversation's row wears the conversation card's ground, the open thing's row the middle card's.
  const frame = shown('.xframe');
  // Held is how it is drawn (D12); the compare group keeps three other joins, each named on the frame.
  const joined = frame && (frame.closest('.app').dataset.join || 'held');
  if (joined && joined !== 'side') {
    const box = (el) => el.getBoundingClientRect();
    const mid = frame.querySelector('.xmid');
    const page = frame.querySelector('.xtalk, .xconv .page[aria-label="conversation"]') || frame.querySelector('.xconv');
    const tab = shown('[data-tab]');
    const its = tab && tab.querySelector(':scope > .row.open, .vmark.vconv');
    const cur = tab && tab.querySelector('.row.cur:not(.open), .vmark.cur');
    const talk = joined === 'held' ? frame : frame.querySelector('.xtalk, .xconv');
    // A list of all a conversation's designs has no row of its own in the tree: then only the conversation's row is a neck.
    if (!tab || !its) out.push('the inbox has no tab with a row for the conversation');
    else if (!cur) { if (colour(its) !== colour(talk)) out.push('the conversation’s row is not on the conversation’s ground'); }
    else {
      if (colour(mid) === colour(talk)) out.push('what was opened is on its conversation’s ground');
      if (colour(cur) !== colour(mid)) out.push('the row of what is open is not on its card’s ground');
      if (colour(its) !== colour(talk)) out.push('the conversation’s row is not on the conversation’s ground');
      if (parseFloat(getComputedStyle(mid).borderTopLeftRadius) < 8) out.push('what was opened is not a rounded card');
      if (joined === 'stacked' && (Math.abs(box(mid).left - box(talk).left) > 1 || box(mid).bottom > box(talk).top + 1)) out.push('stacked: the two cards are not one above the other against the same edge');
      if (joined !== 'stacked' && (Math.abs(box(cur).right - box(mid).left) > 1 || box(cur).top < box(mid).top || box(cur).bottom > box(mid).bottom)) out.push(`the neck does not reach its card: the row ends at ${Math.round(box(cur).right)} and the card begins at ${Math.round(box(mid).left)}`);
      if (joined === 'fused' && Math.abs(box(mid).right - box(talk).left) > 1) out.push('fused: the two halves do not touch');
      if (joined === 'held' && Math.abs(box(its).right - box(frame).left) > 1) out.push('held: the conversation’s row does not reach the conversation’s ground');
      if (joined === 'held' && !(box(mid).left >= box(frame).left && box(mid).top > box(frame).top + 8 && box(mid).right < box(frame).right - 300)) out.push('held: the opened thing is not set into the conversation, under its head and beside its chat');
      if (box(page).width < 380) out.push(`the conversation is ${Math.round(box(page).width)} wide: narrower than a conversation reads at`);
    }
  }
  if (joined === 'side') {
    const mid = frame.querySelector('.xmid');
    const conv = frame.querySelector('.xconv');
    const side = shown('.app > .inbox') || shown('.app > .rail.start');
    const tab = shown('[data-tab]');
    const box = (el) => el.getBoundingClientRect();
    if (colour(mid) === colour(conv)) out.push(`what was opened is on its conversation's ground (${colour(mid)})`);
    if (ground(frame) === ground(mid) || ground(frame) === ground(conv)) out.push('the frame is on the ground of one of its cards');
    if (side && ground(side) === ground(frame)) out.push('the frame is on the inbox’s ground');
    for (const [what, el] of [['what was opened', mid], ['the conversation', conv]]) if (parseFloat(getComputedStyle(el).borderTopLeftRadius) < 8 || parseFloat(getComputedStyle(el).borderBottomRightRadius) < 8) out.push(`${what} is not a rounded card`);
    if (box(conv).width < 380) out.push(`the conversation's card is ${Math.round(box(conv).width)} wide: narrower than a conversation reads at`);
    if (box(mid).width < box(conv).width) out.push('what was opened has less room than its conversation');
    if (!tab) out.push('nothing in the inbox or on its rail is the tab of what was opened');
    else {
      if (ground(tab) !== ground(frame)) out.push('the tab is not on the frame’s ground');
      if (Math.abs(box(tab).right - box(frame).left) > 1) out.push(`the tab ends at ${Math.round(box(tab).right)} and the frame begins at ${Math.round(box(frame).left)}: they do not touch`);
      if (parseFloat(getComputedStyle(tab).borderTopLeftRadius) < 8) out.push('the tab’s outer corners are square');
      const its = tab.querySelector(':scope > .row.open, .vmark.vconv');
      const cur = tab.querySelector('.row.cur:not(.open), .vmark.cur');
      if (!its || colour(its) !== colour(conv)) out.push('in the tab, the conversation’s row is not on its card’s ground');
      if (cur && colour(cur) !== colour(mid)) out.push('in the tab, the row of what is open is not on the middle card’s ground');
    }
  }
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
