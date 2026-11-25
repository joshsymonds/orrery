// Checks the wireframe without a browser and without a picture.
//   node check.mjs
// It runs every page's scripts against a stand-in for the page, draws every scenario for the desk and the phone, the
// board and the catalogue, and fails when a script throws, when a drawing holds a value that was never filled in
// (undefined, NaN, [object Object]), when its tags do not close in order, or when a link names a scenario that neither
// round 8 nor round 6 draws. It also holds the drawings to the owner's corrections of round 8: no control that starts
// a design, a goal-file run, research or a steelman pass; nothing that splits a contract or moves a row; every pane
// joined to exactly one lit thing it came from and headed by that thing's face and words; no action bar outside the
// baseline group; every scenario with a basis, and a proposal only in the proposals group. And it holds machine text to the mono: the guard rule in css/type.css must name code,
// pre, kbd and samp, be the only font marked important, and cover every text in a drawing that reads as code. It judges
// nothing about how a drawing looks: that is the owner's eye. It has no layout, so it cannot tell whether a page is wider
// than its window: overflow.mjs measures that, in a headless browser, from the DOM and without a picture.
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
  [/open beside|open below/, 'a label for the subject’s state that does nothing pressing the subject does not do [C L2458 96efcda0]'],
  [/New window/, 'a control that opens what was opened in a window of its own, which made no sense to the owner [C L3233 d9b8cacc] (D15)'],
  [/class="what">Working on|class="spill/, 'a “Working on” row or its pill, which the owner found meaningless and dropdown-like: what a conversation works on is a link in its title (D9)'],
];
// corrections holds one drawing to the corrections that can be read from its markup.
const corrections = (where, html, frame, baseline) => {
  for (const [pattern, why] of GONE) { const m = html.match(pattern); if (m) fail(where, `holds “${m[0]}”: ${why}`); }
  // The action bar is gone: no rail of tiles at the desk, no strip of tiles or tabs on touch. Only the baseline group
  // still draws it, to compare with.
  // In a conversation's head a control looks like one and information does not: the title row's controls are raised
  // buttons with a word, never a bare icon, and what it works on is a plain link that neither drops down nor alerts.
  for (const m of html.matchAll(/<a class="wlink[^"]*"[^>]*>[\s\S]*?<\/a>/g)) if (/chevron|class="ask"/.test(m[0])) fail(where, 'a work link in the title carries a chevron or an ask: it is a plain link (D9)');
  if (!baseline) for (const m of html.matchAll(/<header class="titlerow head7">[\s\S]*?<\/header>/g)) if (/class="btn quiet icon-only"/.test(m[0])) fail(where, 'a conversation’s title row holds a bare icon as a control: each says what it is in a word');
  if (!baseline) { const m = html.match(/class="(rail end|tilestrip[^"]*|rgroup[^"]*)"/); if (m) fail(where, `draws the action bar (${m[1]}), which the owner removed [C L2397 860e5c06]`); }
  // The inbox's tree shows who owns what by nesting blocks, never by a line from a parent to its children (D13).
  for (const m of html.matchAll(/<nav class="inbox"[\s\S]*?<\/nav>/g)) if (m[0].includes('class="steers')) fail(where, 'the inbox’s tree hangs children from a line: a child is inside its parent’s block (D13)');
  // A design is the parent of what is in its block and reads as one (D17): its row heads the block, and everything it
  // owns is in the well inside the block, never a row beside the design's own. The same on the rail, in the list of
  // a conversation's designs, and where an accepted contract heads its epic on the design's page.
  for (const m of html.matchAll(/<div class="dgroup"[^>]*>(<a class="row epic design[^"]*"[\s\S]*?<\/a>)?(<[a-z]+ class="[^"]*")?/g)) {
    if (!m[1]) fail(where, 'a design’s block does not begin with the design’s row (D17)');
    // The design's mark and name are the tab of the well under them (D18).
    else if (!/^<a class="row epic design[^"]*"[^>]*><span class="dtab"><span class="cmark">[\s\S]*?<\/span><span class="title">[^<]+<\/span><\/span>/.test(m[1])) fail(where, 'a design’s row does not begin with its tab, the design’s mark and name (D18)');
    else if (m[2] && !/class="kidwell"/.test(m[2])) fail(where, 'in a design’s block a row stands beside the design’s own: what a design owns is in the well inside its block (D17)');
  }
  for (const m of html.matchAll(/<div class="vdes"[^>]*>(<a class="vmark vdesign[^"]*"[\s\S]*?<\/a>)?(<[a-z]+ class="[^"]*")?/g)) {
    if (!m[1]) fail(where, 'on the rail a design’s pill does not begin with the design’s mark (D17)');
    else if (m[2] && !/class="vkids kidwell"/.test(m[2])) fail(where, 'on the rail a mark stands beside the design’s own: what a design owns is in the pill inside its pill (D17)');
  }
  if (/class="hkids"|class="owned"|class="dkids"/.test(html)) fail(where, 'a parent’s children are listed outside a well (D17)');
  if ((html.match(/class="hgroup nest"><a class="hrow design[^"]*"[^>]*><span class="dtab">/g) || []).length !== (html.match(/class="hgroup nest"/g) || []).length) fail(where, 'in the list of designs a design’s block does not begin with its tab (D18)');
  if ((html.match(/class="dfile"><div class="top"><span class="dtab">/g) || []).length !== (html.match(/class="wcard dcard/g) || []).length) fail(where, 'a design’s card does not begin with its tab (D18)');
  if ((html.match(/class="tr-detail under"/g) || []).length !== (html.match(/class="tr[^"]* heads"/g) || []).length) fail(where, 'a contract heads its epic without being the head of one block with it (D17)');
  // At the desk whatever is opened takes the middle, with its conversation on its right, both in one frame that the
  // conversation's tab in the inbox joins (D10's arrangement, D11's look). Nothing opens beside the chat.
  if (frame === 'desk' && !baseline) {
    if (/class="cpane|data-side="panel"/.test(html)) fail(where, 'something is open beside the chat: at the desk it takes the middle, in the frame (D11)');
    const opened = html.includes('class="page rpage"');
    const framed = html.includes('data-side="explore"') && /class="xframe[ "]/.test(html);
    if (opened !== framed) fail(where, opened ? 'something is opened and is not in the frame with its conversation (D11)' : 'the frame is drawn with nothing opened in it (D11)');
    if (framed) {
      const inbox = (html.match(/<nav class="inbox"[\s\S]*?<\/nav>/) || [''])[0];
      const rail = (html.match(/<nav class="rail start"[\s\S]*?<\/nav>/) || [''])[0];
      for (const [name, part] of [['the inbox', inbox], ['the inbox’s rail', rail]]) {
        const tabs = (part.match(/\sdata-tab[\s>]/g) || []).length;
        if (tabs !== 1) fail(where, `${name} has ${tabs} tabs for what is opened: exactly one conversation is the tab (D11)`);
      }
      if (!inbox.includes('data-tab-project')) fail(where, 'the inbox does not mark the project that holds the tab, so it cannot scroll to it');
      const at = html.search(/class="xcard (xconv|xtalk)"/);
      const mid = html.slice(html.indexOf('class="xcard xmid"'), at);
      const conv = html.slice(at);
      if (!mid.includes('class="pane-kind"')) fail(where, 'what is opened does not begin its head with the mark and the kind its row has in the tree (correction 3)');
      // The card's head (D15): the way back is its first control, Fold back, at the left, toward the row the card came
      // from; nothing in it closes the card on the right, and nothing goes up a level by a bare arrow beside it.
      const cardHead = (mid.match(/<header class="titlerow">[\s\S]*?<\/header>/) || [''])[0];
      if (!/^<header class="titlerow"><div class="line1"><a class="btn foldback" href="[^"]+"[^>]*>(?:<svg[\s\S]*?<\/svg>)<span>Fold back<\/span><kbd class="kbd">\]<\/kbd><\/a><span class="pane-kind">/.test(cardHead)) fail(where, 'the card’s head does not begin with Fold back, at its left edge, before the mark and kind (D15)');
      if ((cardHead.match(/class="btn foldback"/g) || []).length !== 1) fail(where, 'the card’s head has more than one way to fold it back (D15)');
      const cmds = (cardHead.match(/<span class="cmds">[\s\S]*?<\/span><\/div>/) || [''])[0];
      if (/Close|Fold back|class="kbd">\]</.test(cmds)) fail(where, 'the card’s head closes the card from its right end: the way back is at the left, toward its row (D15)');
      if (/class="lead"/.test(cardHead)) fail(where, 'the card’s head has a bare Back arrow beside Fold back: going up a level is the crumb’s link (D15)');
      if (conv.includes('class="wlink')) fail(where, 'the conversation beside what it works on names it again in its title: the frame says it (D10)');
      if (!conv.includes('class="dock"') && !conv.includes('dock-box ended')) fail(where, 'the conversation beside what was opened has no composer: it is the conversation, not a summary of it');
    }
  }
  if (frame === 'desk' && html.includes('data-side="panel"')) {
    const lit = (html.match(/\sdata-lit[\s>]/g) || []).length;
    if (lit !== 1) fail(where, `a pane is open and ${lit} things are lit as what opened it: exactly one is (correction 3)`);
    if (!html.includes('class="pane-kind"')) fail(where, 'a pane is open and its head does not begin with the face and words of what it came from (correction 3)');
  }
  if (frame === 'phone' && (html.includes('class="tilestrip tabs"') || html.includes('class="rechead"'))) {
    if (html.includes('class="rechead"') && !baseline && !html.includes('class="sheet tall"')) fail(where, 'a record is open on touch and is not a sheet over the chat');
    const lit = (html.match(/\sdata-lit[\s>]/g) || []).length;
    if (lit !== 1) fail(where, `${lit} things are lit as what the page under them belongs to: exactly one is (correction 3)`);
    if (html.includes('class="rechead"') && !html.includes('class="pane-kind"')) fail(where, 'a record is open and its head does not begin with the face and words of what it came from (correction 3)');
  }
};

// ---------- machine text is never in the reading face ----------

// The guard is one rule in css/type.css: a list of selectors whose font-family is the mono, marked important.
const sheets = ['css/base.css', 'css/components.css', 'css/type.css', 'css/design.css', 'css/wire.css'].map((f) => [f, read(f).replace(/\/\*[\s\S]*?\*\//g, '')]);
const guardRule = sheets.find(([f]) => f === 'css/type.css')[1].match(/([^{}]+)\{\s*font-family:\s*var\(--o-font-mono\)\s*!important;?\s*\}/);
if (!guardRule) fail('css/type.css', 'has no machine guard: a rule that sets font-family to the mono, marked important');
// A guard selector is a chain of simple parts: a tag, a class, a class with one :not(.class), or *.
const guard = guardRule ? guardRule[1].split(',').map((sel) => sel.trim().split(/\s*>\s*|\s+/).map((part) => {
  const m = part.match(/^(\*|[a-z]+)?(?:\.([\w-]+))?(?::not\(\.([\w-]+)\))?$/);
  if (!m) { fail('css/type.css', `the machine guard has a selector check.mjs cannot read: ${sel.trim()}`); return { never: true }; }
  return { tag: m[1] && m[1] !== '*' ? m[1] : '', cls: m[2] || '', not: m[3] || '' };
})) : [];
for (const tag of ['code', 'pre', 'kbd', 'samp']) if (!guard.some((chain) => chain.length === 1 && chain[0].tag === tag && !chain[0].cls)) fail('css/type.css', `the machine guard does not name ${tag}`);
for (const [file, css] of sheets) {
  for (const m of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (/font(-family)?\s*:[^;]*!important/.test(m[2]) && !(guardRule && m[0].trim() === guardRule[0].trim())) fail(file, `marks a font important outside the machine guard: ${m[1].trim().slice(0, 80)}`);
  }
}
const partFits = (part, el) => !part.never && (!part.tag || part.tag === el.tag) && (!part.cls || el.classes.includes(part.cls)) && (!part.not || !el.classes.includes(part.not));
// inMachine says whether an element with these ancestors (outermost first, itself last) inherits the guard's face.
const inMachine = (stack) => guard.some((chain) => {
  for (let end = stack.length - 1; end >= 0; end -= 1) {
    if (!partFits(chain[chain.length - 1], stack[end])) continue;
    let at = end - 1; let ok = true;
    for (let k = chain.length - 2; k >= 0 && ok; k -= 1) { while (at >= 0 && !partFits(chain[k], stack[at])) at -= 1; if (at < 0) ok = false; else at -= 1; }
    if (ok) return true;
  }
  return false;
});
// Text that reads as code: an assignment, a call, a file with its extension, a test's name, a command, a path.
const CODEY = /:=|\w\.\w+\(|\b\w+\(\)|\b[\w./~-]*\w\.(?:go|toml|ts|tsx|kt|json|db|mjs|js|css|proto)\b|\bgo test\b|\brg -n\b|\bsqlite3\b|\bTest[A-Z]\w+|(?:^|[\s(])~\/\w|\borigin\/main\b|(?:^|\s)\.\/[a-z]\w+/;
const unescape = (t) => t.replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"');
// machineText reports the first text in a drawing that reads as code and stands outside every machine element.
const machineText = (html) => {
  const stack = [];
  let last = 0; let skip = 0;
  for (const m of html.matchAll(/<(\/?)([a-zA-Z][a-zA-Z0-9]*)((?:"[^"]*"|'[^']*'|[^'">])*?)(\/?)>/g)) {
    const text = unescape(html.slice(last, m.index));
    last = m.index + m[0].length;
    if (!skip && text.trim() && CODEY.test(text) && !inMachine(stack)) return `“${text.trim().slice(0, 70)}” reads as code and is set in the reading face (in <${stack.length ? `${stack[stack.length - 1].tag} class="${stack[stack.length - 1].classes.join(' ')}"` : 'nothing'}>)`;
    const [, close, name, rest, selfClose] = m;
    const tag = name.toLowerCase();
    if (selfClose || VOID.has(tag)) continue;
    if (close) { const top = stack.pop(); if (top && (top.tag === 'svg' || top.tag === 'title')) skip -= 1; continue; }
    if (tag === 'svg' || tag === 'title') skip += 1;
    const c = rest.match(/\sclass="([^"]*)"/);
    stack.push({ tag, classes: c ? c[1].split(/\s+/).filter(Boolean) : [] });
  }
  return '';
};

// The moves the sheet has rules for (css/design.css, 14): each is named in a [data-mo="…"] selector there, or needs none
// (a switch on the desk moves only what every move moves).
const MOVES = { desk: ['open', 'switch', 'other', 'close'], phone: ['open', 'close'] };
const motionCss = sheets.find(([f]) => f === 'css/design.css')[1];
for (const m of ['open', 'other', 'close']) if (!motionCss.includes(`[data-mo="${m}"]`)) fail('css/design.css', `has no rule for the move “${m}”`);
if (!/@media \(prefers-reduced-motion: no-preference\) \{[\s\S]*animation: mo-rise/.test(motionCss)) fail('css/design.css', 'the moves are not held inside prefers-reduced-motion: no-preference, so reduced motion would not be a plain swap');
{ const outside = motionCss.replace(/@media \(prefers-reduced-motion: no-preference\) \{[\s\S]*?\n\}/g, '').match(/animation:\s*mo-[\w-]+/); if (outside) fail('css/design.css', `runs a move outside prefers-reduced-motion: no-preference (${outside[0]})`); }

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
    try { const html = s[frame](); inspect(`${frame} ${s.id}`, html, ids); corrections(`${frame} ${s.id}`, html, frame, s.group === O.BASELINE); const mt = machineText(html); if (mt) fail(`${frame} ${s.id}`, mt); drawn += 1; } catch (e) { fail(`${frame} ${s.id}`, `threw: ${e.stack.split('\n').slice(0, 3).join(' | ')}`); }
    // A move (the MOTION group): the drawing is the state before, and the state after is a drawing too, held to
    // everything a drawing is held to. A move is one the sheet has rules for, and it changes something.
    const move = s.motion && s.motion[frame];
    if (O.MOVING.includes(s.group) !== !!move) fail(`${frame} ${s.id}`, move ? 'draws a move outside the motion groups' : 'is in a motion group and draws no move for this drawing');
    if (move && move.strength && !motionCss.includes(`[data-mo-strength="${move.strength}"]`)) fail(`${frame} ${s.id}`, `names the strength “${move.strength}”, which css/design.css has no rules for`);
    if (!move) continue;
    const where = `${frame} ${s.id}, the state after`;
    if (!MOVES[frame].includes(move.move)) fail(where, `names the move “${move.move}”, which css/design.css has no rules for on the ${frame}`);
    try {
      const html = move.to(); inspect(where, html, ids); corrections(where, html, frame, false); const mt = machineText(html); if (mt) fail(where, mt); drawn += 1;
      if (html === s[frame]()) fail(where, 'is the state before: the move changes nothing');
      const opened = (h) => (frame === 'desk' ? /class="xframe[ "]/.test(h) : h.includes('class="sheet tall"'));
      if (move.move === 'open' && (opened(s[frame]()) || !opened(html))) fail(where, 'an opening does not go from nothing opened to something opened');
      if (move.move === 'close' && (!opened(s[frame]()) || opened(html))) fail(where, 'a folding back does not go from something opened to nothing opened');
      if ((move.move === 'switch' || move.move === 'other') && !(opened(s[frame]()) && opened(html))) fail(where, 'a switch does not go from one thing opened to another');
    } catch (e) { fail(where, `threw: ${e.stack.split('\n').slice(0, 3).join(' | ')}`); }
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
    if (page === 'catalog.html') { const mt = machineText(slots[slot].innerHTML); if (mt) fail(page, mt); }
  } catch (e) { fail(page, `its scripts threw: ${e.stack.split('\n').slice(0, 4).join(' | ')}`); }
}

// Every scenario the documents name must be one the board lists. DECISIONS.md also lists, by name, the scenarios the
// owner's corrections removed; those names are given here so that naming them is not a fault, and drawing one is.
const REMOVED = { 'DECISIONS.md': [
  'design-question-page', 'rail-design', 'rail-design-epics', 'bar-all', 'bar-design', 'bar-contract', 'bar-epic', 'bar-epic-one', 'bar-agents', 'bar-running', 'bar-many',
  'hold-bar-agent', 'hold-bar-design', 'hold-bar-busy', 'hold-list-agent', 'hold-list-design', 'hold-list-busy', 'hold-list-open', 'hold-shelf-agent', 'hold-shelf-design', 'hold-shelf-busy',
  'hold-shelf-open', 'hold-pane-agent', 'hold-pane-design', 'hold-pane-busy', 'hold-pane-list', 'hold-pane-open',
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
    if (/^(start|design|research|steelman|finding|ledger|closure|split|edge|row|contract|rail|project|inbox|goal|notice|android|phone|successor|delegated|bar|proposal|hold|question|subject|activity|baseline|compare|motion)-/.test(id) && !idsSeen.has(id) && !known6.has(id) && !(REMOVED[doc] || []).includes(id)) fail(doc, `names the scenario ${id}, which is not drawn`);
  }
}

if (failures) { console.error(`\n${failures} problem${failures === 1 ? '' : 's'}.`); process.exit(1); }
console.log(`${idsSeen.size} scenarios, ${drawn} drawings, the board and the catalogue: every script ran, every tag closes, every link lands.`);
