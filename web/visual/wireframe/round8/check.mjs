// Checks the wireframe without a browser and without a picture.
//   node check.mjs
// It runs every page's scripts against a stand-in for the page, draws every scenario for the desk and the phone, the
// board and the catalogue, and fails when a script throws, when a drawing holds a value that was never filled in
// (undefined, NaN, [object Object]), when its tags do not close in order, or when a link names a scenario that neither
// round 8 nor round 6 draws. It also holds the drawings to the owner's corrections of round 8: no control that starts
// a design, a goal-file run, research or a steelman pass; nothing that splits a contract or moves a row; every pane
// joined to a lit tile of the action bar and headed by that tile's group; every scenario with a basis, and a proposal
// only in the proposals group. It judges nothing about how a drawing looks: that is the owner's eye.
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const read = (rel) => fs.readFileSync(path.join(here, rel), 'utf8');

// The scripts a page loads, in order, read from the page itself.
const scriptsOf = (page) => [...read(page).matchAll(/<script src="([^"]+)"><\/script>/g)].map((m) => m[1]);

// run loads scripts into a fresh page stand-in whose frame is the one given, and returns its O.
const run = (dir, scripts, frame, hash = '') => {
  const slots = {};
  const el = (name) => (slots[name] = slots[name] || { innerHTML: '', classList: { toggle() {} }, querySelectorAll: () => [] });
  const document = {
    documentElement: { dataset: { frame } }, body: { classList: { toggle() {} } }, title: '',
    querySelector: (sel) => el(sel), querySelectorAll: () => [], addEventListener() {},
  };
  const ctx = { document, location: { hash }, console, addEventListener() {}, getComputedStyle: () => ({ getPropertyValue: () => '' }) };
  ctx.window = ctx;
  vm.createContext(ctx);
  for (const src of scripts) vm.runInContext(fs.readFileSync(path.join(dir, src), 'utf8'), ctx, { filename: src });
  return { O: ctx.O, slots };
};

let failures = 0;
const fail = (where, why) => { failures += 1; console.error(`${where}: ${why}`); };

const VOID = new Set(['input', 'br', 'hr', 'img', 'meta', 'link', 'path', 'circle', 'rect', 'line', 'use']);
// balanced reports the first tag that does not close in order, or '' when every tag does.
const balanced = (html) => {
  const stack = [];
  for (const m of html.matchAll(/<(\/?)([a-zA-Z][a-zA-Z0-9]*)((?:"[^"]*"|'[^']*'|[^'">])*?)(\/?)>/g)) {
    const [, close, name, , selfClose] = m;
    const tag = name.toLowerCase();
    if (selfClose || VOID.has(tag)) continue;
    if (!close) { stack.push(tag); continue; }
    const top = stack.pop();
    if (top !== tag) return `</${tag}> closes <${top || 'nothing'}> near “${html.slice(Math.max(0, m.index - 70), m.index + 20).replace(/\s+/g, ' ')}”`;
  }
  return stack.length ? `<${stack.pop()}> is never closed` : '';
};
// A link inside a link: a browser closes the outer one where the inner one opens, so the drawing would come apart.
// (Round 6 draws a button inside a row that is a link; browsers keep that whole, and it is left alone here.)
const nested = (html) => {
  let depth = 0;
  for (const m of html.matchAll(/<(\/?)a\b[^>]*>/g)) {
    if (m[1]) depth -= 1;
    else { if (depth) return `a link inside a link near “${html.slice(Math.max(0, m.index - 60), m.index + 40).replace(/\s+/g, ' ')}”`; depth += 1; }
  }
  return '';
};

const round6 = run(path.join(here, '../round6'), scriptsOf('../round6/desk.html').map((s) => s), 'desk').O;
const known6 = new Set(round6.scenarios.map((s) => s.id));

const inspect = (where, html, ids) => {
  if (typeof html !== 'string' || !html) { fail(where, 'drew nothing'); return; }
  for (const bad of ['undefined', 'NaN', '[object Object]']) {
    const at = html.indexOf(bad);
    if (at >= 0) fail(where, `holds “${bad}” near “${html.slice(Math.max(0, at - 80), at + 30).replace(/\s+/g, ' ')}”`);
  }
  const unbalanced = balanced(html);
  if (unbalanced) fail(where, unbalanced);
  const nest = nested(html);
  if (nest) fail(where, nest);
  // An address inside the drawing itself (a ring's name along its own path) is not a scenario.
  const own = new Set([...html.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1]));
  for (const [, href] of html.matchAll(/href="([^"]*)"/g)) {
    if (href === '#' || href === '') continue;
    if (href.startsWith('#')) { if (!ids.has(href.slice(1)) && !own.has(href.slice(1))) fail(where, `links to ${href}, which round 8 does not draw`); continue; }
    const six = href.match(/^\.\.\/round6\/(?:desk|phone)\.html#(.+)$/);
    if (six) {
      if (ids.has(six[1])) fail(where, `links to round 6's ${six[1]}, which round 8 draws itself: the link was made before the scenario was registered`);
      else if (!known6.has(six[1])) fail(where, `links to round 6's ${six[1]}, which round 6 does not draw`);
      continue;
    }
    if (/^(index|desk|phone|narrow|catalog)\.html/.test(href) || href === '../round6/catalog.html' || /\.md$/.test(href) || href.startsWith('../../system/')) continue;
    fail(where, `links to ${href}`);
  }
};

// What the owner's corrections took out. A drawing that holds one of these has brought it back.
const GONE = [
  [/Run discovery|Run closure|Run it again|Run research|Run again/, 'a control that starts research or a steelman pass: the Director runs them (correction 4)'],
  [/Run a goal file|goal-file run|goal file run|New design|Start a design|Design session/, 'a way to start a design or a goal-file run (corrections 1 and 2)'],
  [/Split off|Split this contract|Move to another contract|Also hold in another contract|Move this row/, 'a control that splits a contract or moves a row (correction 5)'],
  [/Read these first/, 'a read-first list, which he turned down [G L2169]'],
];
// corrections holds one drawing to the corrections that can be read from its markup.
const corrections = (where, html, frame) => {
  for (const [pattern, why] of GONE) { const m = html.match(pattern); if (m) fail(where, `holds “${m[0]}”: ${why}`); }
  if (frame === 'desk' && html.includes('data-side="panel"')) {
    const lit = (html.match(/class="tile-w[^"]*\bon\b/g) || []).length;
    if (lit !== 1) fail(where, `a pane is open and ${lit} tiles of the action bar are lit: exactly one is its tab (correction 3)`);
    if (!html.includes('class="pane-kind"')) fail(where, 'a pane is open and its head does not begin with its tile’s face and group (correction 3)');
  }
  if (frame === 'phone' && html.includes('class="tilestrip tabs"')) {
    const lit = (html.match(/class="tile-w[^"]*\bon\b/g) || []).length;
    if (lit !== 1) fail(where, `the tab strip has ${lit} lit tabs: exactly one is joined to the page (correction 3)`);
    if (html.includes('class="rechead"') && !html.includes('class="pane-kind"')) fail(where, 'a record is open under the tabs and its head does not begin with its tab’s face and group (correction 3)');
  }
};

let drawn = 0;
const idsSeen = new Set();
for (const frame of ['desk', 'phone']) {
  let page;
  try { page = run(here, scriptsOf(`${frame}.html`), frame); } catch (e) { fail(`${frame}.html`, `its scripts threw: ${e.stack.split('\n').slice(0, 3).join(' | ')}`); continue; }
  const { O } = page;
  const ids = new Set(O.scenarios.map((s) => s.id));
  for (const s of O.scenarios) {
    idsSeen.add(s.id);
    if (!O.GROUPS.includes(s.group)) fail(s.id, `is in no known group: ${s.group}`);
    if (!s.title || !s.note) fail(s.id, 'has no title or no note');
    if (!s.basis) fail(s.id, 'names no basis');
    if ((s.group === O.PROPOSALS) !== /^proposal P\d/.test(s.basis || '')) fail(s.id, 'a proposal is drawn outside the proposals group, or the group holds something that is not one');
    if (!s.desk && !s.phone) fail(s.id, 'has no drawing');
    if (!s[frame]) continue;
    try { const html = s[frame](); inspect(`${frame} ${s.id}`, html, ids); corrections(`${frame} ${s.id}`, html, frame); drawn += 1; } catch (e) { fail(`${frame} ${s.id}`, `threw: ${e.stack.split('\n').slice(0, 3).join(' | ')}`); }
  }
}

// The frame itself: each page's own show() draws its bar and its stage for the scenario its address names.
for (const frame of ['desk', 'narrow', 'phone']) {
  const kind = frame === 'phone' ? 'phone' : 'desk';
  for (const id of [...idsSeen]) {
    try {
      const { O, slots } = run(here, scriptsOf(`${frame}.html`), frame, `#${id}`);
      if (!O.scenarios.find((x) => x.id === id)[kind]) continue;
      O.show();
      if (!slots['[data-wf-bar]'] || !slots['[data-wf-bar]'].innerHTML.includes(id)) fail(`${frame}.html#${id}`, 'the bar does not name the scenario');
      if (!slots['[data-stage]'] || !slots['[data-stage]'].innerHTML) fail(`${frame}.html#${id}`, 'the stage is empty');
      else if (slots['[data-stage]'].innerHTML.includes('wf-none')) fail(`${frame}.html#${id}`, 'the stage says no drawing is registered');
    } catch (e) { fail(`${frame}.html#${id}`, `its frame threw: ${e.stack.split('\n').slice(0, 3).join(' | ')}`); }
  }
}

for (const [page, slot] of [['index.html', '[data-board]'], ['catalog.html', '[data-catalog]']]) {
  try {
    const { O, slots } = run(here, scriptsOf(page), page === 'index.html' ? 'board' : 'catalog');
    inspect(page, slots[slot] && slots[slot].innerHTML, new Set([...O.scenarios.map((s) => s.id)]));
  } catch (e) { fail(page, `its scripts threw: ${e.stack.split('\n').slice(0, 4).join(' | ')}`); }
}

// Every scenario the documents name must be one the board lists. DECISIONS.md also lists, by name, the scenarios the
// owner's corrections removed; those names are given here so that naming them is not a fault, and drawing one is.
const REMOVED = { 'DECISIONS.md': [
  'closure-confirm', 'closure-residual', 'closure-risk-form', 'contract-accept-confirm', 'contract-before-steelman', 'design-approach-picked',
  'design-convo-archive', 'design-handover', 'design-question-other', 'design-question-picked', 'design-set-aside', 'design-taken-over',
  'edge-add', 'edge-added', 'finding-defer', 'finding-dispose', 'finding-open', 'goal-contract', 'goal-ledger', 'goal-read-after', 'goal-running',
  'ledger-disposed', 'phone-accept', 'phone-accepted', 'row-hold', 'row-move', 'row-moved', 'split-by-hand', 'split-proposed', 'start-convert',
  'start-form', 'start-goal', 'start-goal-missing', 'start-in-convo', 'start-new', 'start-project', 'start-refused', 'start-said', 'start-starting',
  'steelman-cannot-run', 'steelman-discovery-running', 'steelman-needs-decision', 'steelman-not-run', 'steelman-run-confirm', 'successor-warned',
] };
for (const id of Object.values(REMOVED).flat()) if (idsSeen.has(id)) fail('check.mjs', `${id} is listed as removed and is drawn`);
for (const doc of ['flows.md', 'DECISIONS.md', 'BACKLOG.md', 'QUESTIONS.md', 'PROPOSALS.md']) {
  if (!fs.existsSync(path.join(here, doc))) { fail(doc, 'is missing'); continue; }
  for (const [, id] of read(doc).matchAll(/`([a-z]+(?:-[a-z0-9]+)+)`/g)) {
    if (/^(start|design|research|steelman|finding|ledger|closure|split|edge|row|contract|rail|project|inbox|goal|notice|android|phone|successor|delegated|bar|proposal)-/.test(id) && !idsSeen.has(id) && !known6.has(id) && !(REMOVED[doc] || []).includes(id)) fail(doc, `names the scenario ${id}, which is not drawn`);
  }
}

if (failures) { console.error(`\n${failures} problem${failures === 1 ? '' : 's'}.`); process.exit(1); }
console.log(`${idsSeen.size} scenarios, ${drawn} drawings, the board and the catalogue: every script ran, every tag closes, every link lands.`);
