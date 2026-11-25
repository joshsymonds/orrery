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
// A scenario that draws a move (the MOTION group) is measured in both its states: as it stands before Play, and at the
// address ending in &end, which is the state after. Then Play itself is run, twice. With reduced motion it must be a
// plain swap: nothing moves, and what is left is exactly the state after. With motion it must move the parts the move
// names (read from the page's own list of running animations, each of which is then told to finish: no clock is
// waited on), and again leave exactly the state after, which is measured once more.
// A page fails when:
//   the document is wider than the window, so the whole page would scroll sideways;
//   an element ends to the right of the window and nothing between it and the page clips or scrolls it;
//   an element's content is wider than its own box and the box lets it spill (overflow is visible).
// It also reads the look and the links, since check.mjs has no styles. At the desk, for every page with something
// opened: the middle card and the conversation's card are rounded and on different grounds; the frame that holds them
// is on a third; the tab in the inbox, or on its rail under 1250, is on the frame's ground and touches it; and in the
// tab the conversation's row is on the conversation card's ground and the open thing's row on the middle card's. Held
// (D12, D14): the open thing's row is in the open colour, which is the colour of its card's spine and of no ground
// around it, and the card's head begins with Fold back, at the spine (D15). Everywhere a parent heads its children
// (D17), the children are in a well inside the parent's block, on another ground, and the parent's name is bolder; and
// a design's mark and name are a tab on the well's ground, joined to the well, with every child under the name (D18). On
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
    if (el.closest('.app[data-side="explore"]') && (el.matches('[data-tab], [data-tab] .dgroup, [data-tab] .vdes, [data-tab] .kidwell') || (el.matches('.vproj') && el.querySelector('[data-tab]')))) continue;
    // A design's tab opens into its page by a small curve that stands just outside the tab's own box (D18).
    if (el.matches('.dtab')) continue;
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
  // A parent heads its children (D17): what it owns is in a well inside its block, on another ground than the block's,
  // with the block's ground on both sides of the well and under it; and where names are set, the parent's is bolder
  // than its children's. Read wherever a well is drawn: the inbox's tree, its rail, the list of designs, a design's
  // card, and a contract with its epic on the design's page.
  for (const well of document.querySelectorAll('.kidwell')) {
    if (!well.getClientRects().length) continue;
    const block = well.closest('.dgroup, .vdes, .hgroup, .dcard, .tr-detail');
    const w = well.getBoundingClientRect();
    const b = block.getBoundingClientRect();
    const where = name(block);
    if (colour(well) === colour(block)) out.push(`${where}: the well of what it owns is on the block's own ground (${colour(well)})`);
    if (w.left - b.left < 2 || b.right - w.right < 2 || b.bottom - w.bottom < 2) out.push(`${where}: the block's ground does not run round the well of what it owns`);
    const head = block.matches('.tr-detail') ? block.previousElementSibling : block.querySelector(':scope > a, :scope > .dfile > .top');
    if (!head || head.getBoundingClientRect().bottom > w.top + 1) out.push(`${where}: the parent is not at the head of its block, above the well`);
    else if (!block.matches('.tr-detail') && !block.matches('.dcard') && (Math.abs(head.getBoundingClientRect().left - b.left) > 6 + (block.matches('.vdes') ? 16 : 0))) out.push(`${where}: the head does not begin at its block's edge`);
    const weight = (el) => (el ? parseFloat(getComputedStyle(el).fontWeight) : 0);
    const parentName = head && head.querySelector('.title, .nm, .slug, .strong');
    // The well is the design's own contents (D18). The design's mark and name are a tab on the well's ground, the
    // well is the page under it, and from the tab down it is one surface: each part on that ground touches the next.
    // The tab is narrower than its page and begins at the page's left edge. Every child begins under the first
    // letter of the design's name. On the rail the design's mark is the tab. A design that is itself the open row is
    // a band in the open colour over its page instead (D14).
    const tab = head && (block.matches('.vdes') ? head : head.querySelector('.dtab'));
    const open = head && head.matches('.cur');
    if (!block.matches('.tr-detail')) {
      if (!tab) out.push(`${where}: the design has no tab`);
      else {
        const t = tab.getBoundingClientRect();
        if (!open && colour(tab) !== colour(well)) out.push(`${where}: the design's tab (${colour(tab)}) is not on its page's ground (${colour(well)})`);
        const chain = [tab, ...(tab === head ? [] : [...head.children].filter((c) => c !== tab && c.getClientRects().length && c.getBoundingClientRect().width > w.width - 2)), well];
        for (let k = 1; k < chain.length; k += 1) {
          if (!open && colour(chain[k]) !== colour(well)) out.push(`${where}: between the tab and the page a line is on another ground`);
          if (Math.abs(chain[k - 1].getBoundingClientRect().bottom - chain[k].getBoundingClientRect().top) > 1) out.push(`${where}: the tab and its page are apart: ${name(chain[k - 1])} ends at ${Math.round(chain[k - 1].getBoundingClientRect().bottom)} and ${name(chain[k])} begins at ${Math.round(chain[k].getBoundingClientRect().top)}`);
        }
        if (!block.matches('.vdes')) {
          if (Math.abs(t.left - w.left) > 1) out.push(`${where}: the tab does not begin at its page's left edge`);
          if (t.right > w.right - 16) out.push(`${where}: the tab is as wide as its page, so it is a band and not a tab`);
          const at = parentName ? parentName.getBoundingClientRect().left : 0;
          for (const kid of well.querySelectorAll(':scope > .row.epic, :scope > .hrow, :scope > .dkid, :scope > .row.step.run')) {
            const lead = kid.firstElementChild.getBoundingClientRect();
            if (Math.abs(lead.left - at) > 1.5) { out.push(`${where}: a child begins at ${Math.round(lead.left)}, not under the design's name at ${Math.round(at)}`); break; }
          }
        } else if (!open && t.width > w.width) out.push(`${where}: the design's mark is wider than the pill of what it owns`);
      }
    }
    const childName = well.querySelector('.row.epic .title, .hrow .nm, .dkid .nm');
    if (parentName && childName && weight(parentName) <= weight(childName)) out.push(`${where}: the parent's name is no bolder than its children's`);
    // A child that is the open row runs out of the well on purpose (its neck); every other child is inside it.
    for (const kid of well.children) { const k = kid.getBoundingClientRect(); if (k.width && !kid.matches('.cur') && (k.left < w.left - 1 || k.right > w.right + 1)) { out.push(`${where}: a child is not inside the well`); break; } }
    if (out.length >= 6) break;
  }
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
      if (joined === 'held') {
        // D14: the open row, its neck and the card's spine are one colour, and it is no ground the row stands among.
        const spine = getComputedStyle(mid);
        if (parseFloat(spine.borderLeftWidth) < 4 || colour(cur) !== spine.borderLeftColor) out.push(`the row of what is open (${colour(cur)}) is not in the colour of its card’s spine (${spine.borderLeftColor}, ${spine.borderLeftWidth} wide)`);
        for (const [what, el] of [['the tab', tab], ['the conversation’s row', its], ['the card', mid], ['the inbox', tab.closest('.inbox, .rail')]]) if (el && colour(cur) === colour(el)) out.push(`the row of what is open is the colour of ${what}: it does not stand out`);
        // D15: the way back is the first thing in the card's head, at its left edge, and nothing in the head closes it on the right.
        const fold = mid.querySelector('.titlerow .foldback');
        if (!fold) out.push('the card has no Fold back');
        else {
          if (Math.abs(box(fold).left - (box(mid).left + parseFloat(spine.borderLeftWidth))) > 1) out.push(`Fold back begins at ${Math.round(box(fold).left)}: it is not at the card’s spine`);
          if (colour(fold) !== spine.borderLeftColor) out.push('Fold back is not in the colour of the spine it sits on');
          if (box(fold).left + box(fold).width / 2 > box(mid).left + box(mid).width / 2) out.push('Fold back is on the right half of the card');
        }
      } else if (colour(cur) !== colour(mid)) out.push('the row of what is open is not on its card’s ground');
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

// played runs in the page: it shows a move's state before, presses Play, and returns what is wrong with the move as
// sentences. moving: whether the page is one that moves things (not reduced motion). It waits on no clock: Play has
// done all its drawing by the time it first waits, so the animations it started are read at once and each is told to
// finish.
const played = async ({ hash, kind, moving }) => {
  const out = [];
  location.hash = hash;
  O.show();
  await document.fonts.ready;
  const stage = document.querySelector('[data-stage]');
  const s = O.scenarios.find((x) => x.id === hash.split('&')[0]);
  const move = s.motion[kind];
  const before = stage.innerHTML;
  const done = O.play();
  const running = document.getAnimations().filter((a) => /^mo-/.test(a.animationName || ''));
  // A strength's keyframes (css/move.css) are its move's, named with the strength after two dashes: mo-rise--bolder is
  // the card's rise, drawn bolder.
  const names = new Set(running.map((a) => a.animationName.replace(/--[a-z]+$/, '')));
  // What each move must move. The names are the sheet's keyframes (css/design.css, 14).
  const MOVES = {
    desk: { open: ['mo-rise', 'mo-over', 'mo-neck', 'mo-tab'], switch: ['mo-rise', 'mo-fold', 'mo-neck', 'mo-neck-back', 'mo-leave'], other: ['mo-rise', 'mo-fold', 'mo-neck', 'mo-neck-back', 'mo-leave', 'mo-arrive', 'mo-tab'], close: ['mo-fold', 'mo-over', 'mo-neck-back', 'mo-leave'] },
    phone: { open: ['mo-rise-down', 'mo-arrive'], close: ['mo-fold-up', 'mo-leave'] },
  };
  const must = (MOVES[kind] || {})[move.move];
  if (!must) out.push(`the move “${move.move}” is not one the sheet knows for the ${kind}`);
  else if (moving) {
    for (const n of must) if (!names.has(n)) out.push(`nothing runs ${n}`);
    for (const n of names) if (!must.includes(n)) out.push(`${n} runs, which this move does not have`);
    if (stage.querySelectorAll('.app').length !== 2 || !stage.querySelector('.app.mo-was')) out.push('while it plays, the state before does not lie over the state after');
    if (kind === 'desk') {
      const cards = [...stage.querySelectorAll('.xmid')].filter((c) => c.getClientRects().length);
      for (const c of cards) if (!c.style.getPropertyValue('--mo-y')) out.push('a card is not told the height of its row, so it would rise from its middle');
      if (must.includes('mo-over') && !(Math.abs(parseFloat(stage.querySelector('.app:not(.mo-was)').style.getPropertyValue('--mo-dx'))) > 100)) out.push('the conversation is not told how far it moves');
    }
  } else if (names.size) out.push(`with reduced motion ${[...names].join(', ')} still run${names.size === 1 ? 's' : ''}: it is to be a plain swap`);
  for (const a of running) a.finish();
  await done;
  const want = document.createElement('div');
  want.innerHTML = move.to();
  // An epic's ring names its paths by a count of the rings drawn so far, so the count is left out of the comparison.
  const drawn = (el) => el.innerHTML.replace(/ring-\d+-/g, 'ring-');
  if (stage.innerHTML === before) out.push('Play left the state before');
  if (drawn(stage) !== drawn(want)) out.push('Play did not leave exactly the state after');
  return out;
};

// open gives a page of one file at one width, with its fonts loaded. motion: 'reduce' unless the page is to move things.
const open = async (file, width, height, motion = 'reduce') => {
  const ctx = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, reducedMotion: motion });
  const page = await ctx.newPage();
  page.on('pageerror', (e) => problems.push(`${file} at ${width}: ${e.message}`));
  await page.goto(`file://${here}/${file}`);
  await page.evaluate(() => document.fonts.ready);
  return { ctx, page };
};

const lister = await open('desk.html', 1440, 900);
const scenarios = await lister.page.evaluate(() => O.scenarios.map((s) => ({ id: s.id, desk: !!s.desk, phone: !!s.phone, moves: { desk: !!(s.motion && s.motion.desk), phone: !!(s.motion && s.motion.phone) } })));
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
    if (!s.moves[kind]) continue;
    // A move: the state after, standing still; then Play with reduced motion, which must leave that same state.
    await page.evaluate((hash) => { location.hash = hash; O.show(); return document.fonts.ready; }, `${s.id}${bare ? '&bare' : ''}&end`);
    const held = await page.$('[data-stage] iframe');
    if (held) await (await held.contentFrame()).waitForLoadState('load');
    count += 1;
    for (const f of await page.evaluate(measure)) problems.push(`${file}#${s.id}&end${bare ? ' (the drawing alone)' : ''} at ${width}: ${f}`);
    if (file === 'narrow.html') continue;
    for (const f of await page.evaluate(played, { hash: `${s.id}${bare ? '&bare' : ''}`, kind, moving: false })) problems.push(`${file}#${s.id} at ${width}, Play with reduced motion: ${f}`);
  }
  await ctx.close();
}
// Play with motion, at the widths the drawing is shown at: the parts move, and the state after is left and measured.
for (const [file, width, height, kind] of [['desk.html', 1440, 900, 'desk'], ['desk.html', 1000, 900, 'desk'], ['phone.html', 412, 892, 'phone']]) {
  const { ctx, page } = await open(file, width, height, 'no-preference');
  for (const s of scenarios) {
    if (!s.moves[kind] || (want.length && !want.includes(s.id))) continue;
    for (const f of await page.evaluate(played, { hash: `${s.id}&bare`, kind, moving: true })) problems.push(`${file}#${s.id} at ${width}, Play: ${f}`);
    count += 1;
    for (const f of await page.evaluate(measure)) problems.push(`${file}#${s.id} at ${width}, after Play: ${f}`);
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
