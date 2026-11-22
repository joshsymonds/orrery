// Checks the wireframe without a browser and without a picture.
//   node check.mjs
// It runs every page's scripts against a stand-in for the page, draws every scenario for the desk and the phone, the
// board and the catalogue, and fails when a script throws, when a drawing holds a value that was never filled in
// (undefined, NaN, [object Object]), when its tags do not close in order, or when a link names a scenario that neither
// round 8 nor round 6 draws. It judges nothing about how a drawing looks: that is the owner's eye.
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
  for (const [, href] of html.matchAll(/href="([^"]*)"/g)) {
    if (href === '#' || href === '') continue;
    if (href.startsWith('#')) { if (!ids.has(href.slice(1))) fail(where, `links to ${href}, which round 8 does not draw`); continue; }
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
    if (!s.desk && !s.phone) fail(s.id, 'has no drawing');
    if (!s[frame]) continue;
    try { inspect(`${frame} ${s.id}`, s[frame](), ids); drawn += 1; } catch (e) { fail(`${frame} ${s.id}`, `threw: ${e.stack.split('\n').slice(0, 3).join(' | ')}`); }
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

// Every scenario the documents name must be one the board lists.
for (const doc of ['flows.md', 'DECISIONS.md', 'BACKLOG.md', 'QUESTIONS.md']) {
  if (!fs.existsSync(path.join(here, doc))) { fail(doc, 'is missing'); continue; }
  for (const [, id] of read(doc).matchAll(/`([a-z]+(?:-[a-z0-9]+)+)`/g)) {
    if (/^(start|design|research|steelman|finding|ledger|closure|split|edge|row|contract|rail|project|inbox|goal|notice|android|phone|successor)-/.test(id) && !idsSeen.has(id) && !known6.has(id)) fail(doc, `names the scenario ${id}, which is not drawn`);
  }
}

if (failures) { console.error(`\n${failures} problem${failures === 1 ? '' : 's'}.`); process.exit(1); }
console.log(`${idsSeen.size} scenarios, ${drawn} drawings, the board and the catalogue: every script ran, every tag closes, every link lands.`);
