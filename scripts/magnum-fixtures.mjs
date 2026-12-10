// Converts the Magnum wireframe, round 11's alchemy drawing, into the protojson fixtures the Magnum interfaces are built and
// tested against. Each fixture is one file in the output directory, named for the call it answers (field_everyday.json is
// Field.Get of the everyday field); manifest.json names each file's message, and marks which of its data is real and which
// invented, as the wireframe marks it. Run it from anywhere:
//
//   node scripts/magnum-fixtures.mjs <outdir>
//
// The wireframe's scripts are browser scripts that expect a window, so they run here in one node vm context, in the order
// its index.html loads them. Nothing here reads a clock or random numbers: every time is a date the wireframe gives, so the
// output is the same on every run.

import { createHash } from 'node:crypto';
import { readdirSync, readFileSync, unlinkSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createContext, runInContext } from 'node:vm';

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const wireframe = join(repo, 'web/visual/wireframe/round11/alchemy');
// The scripts index.html loads, without view.js, panels.js and app.js, which draw and route and need a document.
const scripts = ['sigils.js', 'real.js', 'world.js', 'talk.js', 'field.js', 'blueprint.js', 'sheets.js'];

const outdir = process.argv[2];
if (!outdir) throw new Error('usage: node scripts/magnum-fixtures.mjs <outdir>');

// ---- the wireframe, in one context. window is the context itself, as drawingfields.test.ts does it.
const sandbox = {};
sandbox.window = sandbox;
createContext(sandbox);
for (const name of scripts) runInContext(readFileSync(join(wireframe, name), 'utf8'), sandbox, { filename: name });
const { A, W, F, B, REAL } = sandbox;

// blank is app.js's blank(): what a sitting has edited, none yet. The scenes below are the routes app.js opens.
const blank = () => ({ at: {}, conv: {}, convos: [], designs: [], cname: {}, titles: {}, answered: {}, accepted: false, beats: {}, need: false, batch: [], landed: [], bp: { made: 1, dropped: false, strays: {} } });

// ---- helpers
const sha = s => createHash('sha256').update(s).digest('hex');
const plain = s => String(s).replace(/<[^>]*>/g, '').replace(/†/g, '').replace(/\s+/g, ' ').trim();
const xml = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const i64 = n => String(n);
// secs is the unix time of a day the wireframe dates (all in 2026, in UTC); 0 when it gives none.
const secs = when => {
  if (!when) return 0;
  const t = Date.parse(`${when} 2026 UTC`);
  if (Number.isNaN(t)) throw new Error(`no date in ${JSON.stringify(when)}`);
  return t / 1000;
};
const whole = n => {
  if (!Number.isInteger(n)) throw new Error(`${n} is not a whole cell`);
  return n;
};
// cell turns the wireframe's axial place [q, r] into the protocol's column and row: odd rows sit half a cell to the right.
const cell = ([q, r]) => ({ column: whole(q) + Math.floor(whole(r) / 2), row: whole(r) });
const cellKey = c => `${c.column},${c.row}`;
const ring = cells => cells.flatMap(c => [c, ...F.LUGS.slice(1).map(n => F.add(c, n))]);
const uniq = cells => [...new Map(cells.map(c => [c.join(','), c])).values()];

// The wireframe's own statements of what is real and what is invented: world.js's header, sheets.js's header and the
// blueprint notes. Each fixture carries the statement that fits its data.
const MARK = {
  field: {
    real: 'Every conversation id, label, state and host (Sessions/ListHeadless, 1 Dec); every design, contract and epic id, start order, state, release tag and host (real.js); the contract stage\'s twelve contracts, their start order and tags (start-order.md); the meaning of every design and part title.',
    invented: 'Every code and sigil; every title and description as the drawing wrote them (invented wording with the real meaning); every place; every cluster name; who holds a part and when it last moved, and its step; the designs marked inv; the conversations\' own titles and sentences.',
  },
  blueprint: {
    real: 'The design, its parts, start order, tags and requirements, and the epics the drawing says changed each sheet (real.js and the drawing).',
    invented: 'Batch counts and dates after 3 Dec; capture commits; verdicts; what strayed; every picture (a schematic of the drawing\'s own regions); the planner\'s reasons; the drafter\'s checks; every measured figure.',
  },
};

// The four designs the drawing invents, as each one's header in sheets.js says what is real in it and what is invented.
const INVENTED_MARK = {
  'cf-planet': {
    real: 'What a planet is in Common Frame’s code: a row in the sim’s list of Epsilon Eridani’s planets, the surface features its tools read, and the scripted turns under gameplay/.',
    invented: 'The planet itself, Epsilon Eridani f, with its orbit, surface and look; the design’s parts, their order and tags; the batch dates after 3 Dec, the capture commits, the verdicts, what strayed, every picture and the drafter’s checks.',
  },
  'cf-flight': {
    real: 'The backdrop showcase’s profile flies the play session’s legs and reports frame_ms_p99_flight and pair_mean_abs_diff, on gnomon.',
    invented: 'Every figure, and every step’s size and spread; the design’s parts, their order and tags; the batch dates after 3 Dec, the capture commits, the verdicts and every picture.',
  },
  'cf-moons': {
    real: 'Epsilon Eridani b, the gas giant with its rings; the sim’s rows; Bosun’s two tools; the scripted turns under gameplay/.',
    invented: 'The three moons, their orbits, ice, plumes, craters and dark rock; the design’s parts, their order and tags; the batch dates after 3 Dec, the capture commits, the verdicts and every picture.',
  },
  'sc-link': {
    real: 'Savecraft’s link code as its worker gives it: six digits good for 20 minutes, and the link call, which makes the poster the owner at once and hands over the saves pushed before linking.',
    invented: 'The flaw, that nothing limits the tries; every probe; the design’s parts, their order and tags; the batch dates after 3 Dec, the capture commits, the verdicts and every picture.',
  },
};

// ---- the scenes: the routes the wireframe opens, each built by its own model builder.
const scenes = {
  everyday: F.build('now', blank()),
  needs: F.build('now', { ...blank(), need: true }),
  inFlight: F.build('many', blank()),
  readyProposal: F.build('accept', blank()),
  scale: F.build('scale', blank()),
};

// ---- the field, as Field.Get answers it: pieces, areas and clusters.
const CONV_STATE = { working: 'FIELD_PIECE_STATE_WORKING', idle: 'FIELD_PIECE_STATE_IDLE', failed: 'FIELD_PIECE_STATE_COULD_NOT_START' };
const orphan = p => p.st === 'quick' && !p.holder; // field.js's stalled: a quick part with no holder
const PART_STATE = { gold: 'FIELD_PIECE_STATE_LANDED', tarnish: 'FIELD_PIECE_STATE_BUILDING', lead: 'FIELD_PIECE_STATE_NOT_STARTED', wait: 'FIELD_PIECE_STATE_NEEDS_YOU', mould: 'FIELD_PIECE_STATE_PROPOSED' };

function convState(c) {
  if (c.asks) return 'FIELD_PIECE_STATE_NEEDS_YOU';
  if (!(c.state in CONV_STATE)) throw new Error(`conversation ${c.id} has state ${c.state}`);
  return CONV_STATE[c.state];
}

function designState(d) {
  if (d.parts.length && d.parts.every(p => p.st === 'mould')) return 'FIELD_PIECE_STATE_PROPOSED';
  if (!d.conv) return 'FIELD_PIECE_STATE_UNATTACHED';
  if (!d.parts.length) return 'FIELD_PIECE_STATE_SHAPING';
  if (d.parts.every(p => p.st === 'gold')) return 'FIELD_PIECE_STATE_LANDED';
  return 'FIELD_PIECE_STATE_OPEN';
}

function partState(p) {
  if (p.st === 'quick') return orphan(p) ? 'FIELD_PIECE_STATE_STALLED' : 'FIELD_PIECE_STATE_BUILDING';
  if (!(p.st in PART_STATE)) throw new Error(`part ${p.id} has state ${p.st}`);
  return PART_STATE[p.st];
}

// standing is field.js's: the parts a design's footprint is drawn from.
const standing = d => {
  const open = d.parts.filter(p => p.st !== 'gold');
  return open.every(p => p.st === 'tarnish') ? open : d.parts;
};

function piecesOf(m) {
  const out = [];
  for (const c of m.convos) {
    out.push({ id: c.id, kind: 'FIELD_PIECE_KIND_CONVERSATION', title: c.title, description: c.now, code: c.code, sigil: '', state: convState(c), host: c.host, place: cell(c.at), design: '', conversation: '', startsAfter: [], startOrder: 0 });
  }
  for (const d of m.designs) {
    out.push({ id: d.id, kind: 'FIELD_PIECE_KIND_DESIGN', title: d.nm, description: d.why, code: '', sigil: d.sig, state: designState(d), host: '', place: cell(d.at), design: '', conversation: d.conv || '', startsAfter: [], startOrder: 0 });
    d.parts.forEach((p, i) => {
      out.push({ id: p.id, kind: 'FIELD_PIECE_KIND_PART', title: p.nm, description: p.why, code: '', sigil: p.sig, state: partState(p), host: F.hostOf(p), place: cell(F.add(d.at, p.rel)), design: d.id, conversation: '', startsAfter: p.after, startOrder: i + 1 });
    });
  }
  // A piece is told apart by its kind as well as its id: a design of one contract shares its id with that contract's part.
  const ids = new Set();
  for (const p of out) {
    const key = `${p.kind} ${p.id}`;
    if (ids.has(key)) throw new Error(`piece ${key} stands twice`);
    ids.add(key);
  }
  return out;
}

// areas: each design's plate and its standing parts' places, with one cell more all round.
function areasOf(m) {
  return m.designs.map(d => {
    const footprint = [...F.LUGS, ...standing(d).map(p => p.rel)].map(c => F.add(d.at, c));
    return { design: d.id, name: F.area(d), cells: uniq(ring(footprint)).map(cell) };
  });
}

function colourOf(hue) {
  const i = W.CLUSTER_HUES.indexOf(hue);
  if (i < 0) throw new Error(`cluster hue ${hue} is not one of the six swatches`);
  return i;
}

function clustersOf(m) {
  return m.clusters.map(k => ({
    id: k.key,
    name: plain(k.name),
    ownerNamed: !!(k.mine && k.mine.name),
    colour: colourOf(k.hue),
    members: [...k.has].sort(),
    cells: k.cells.map(cell),
  }));
}

// invitedIds lists the pieces the wireframe marks invented as a whole (inv): its loose designs and conversations.
const invitedIds = m => [...m.convos, ...m.designs].filter(x => x.inv).map(x => x.id);

function fieldOf(m) {
  return { pieces: piecesOf(m), areas: areasOf(m), clusters: clustersOf(m) };
}

// ---- the projects and their minimaps.
function minimapOf(pieces, clusters) {
  const colourAt = new Map();
  for (const k of clusters) for (const c of k.cells) colourAt.set(cellKey(c), k.colour);
  const cells = new Map();
  for (const p of pieces) {
    const key = cellKey(p.place);
    if (cells.has(key)) continue;
    const out = { column: p.place.column, row: p.place.row };
    if (colourAt.has(key)) out.colour = colourAt.get(key);
    let dot = '';
    if (p.kind === 'FIELD_PIECE_KIND_CONVERSATION') dot = 'PROJECT_DOT_CONVERSATION';
    else if (p.kind === 'FIELD_PIECE_KIND_DESIGN') dot = 'PROJECT_DOT_DESIGN';
    else if (p.state === 'FIELD_PIECE_STATE_NEEDS_YOU') dot = 'PROJECT_DOT_PART_NEEDS_YOU';
    else if (p.state === 'FIELD_PIECE_STATE_BUILDING') dot = 'PROJECT_DOT_PART_BUILDING';
    if (dot) out.dot = dot;
    cells.set(key, out);
  }
  return [...cells.values()];
}

// projectsOf: a project with a field of its own (orrery, and the two W.FIELDS gives) takes its counts and minimap from the
// field the wireframe builds for it. The other projects have only the drawing's own invented counts, and each dot of its
// minimap is placed on a grid of cells scaled from the drawing's 100 by 66 sheet; its blobs are not carried.
function projectsOf() {
  const list = W.PROJECTS.map(p => {
    if (p.name === 'orrery' || W.FIELDS[p.name]) {
      const m = F.build('now', blank(), p.name);
      const ps = piecesOf(m);
      const counts = {
        conversations: ps.filter(x => x.kind === 'FIELD_PIECE_KIND_CONVERSATION').length,
        designs: ps.filter(x => x.kind === 'FIELD_PIECE_KIND_DESIGN').length,
        parts: ps.filter(x => x.kind === 'FIELD_PIECE_KIND_PART').length,
        building: ps.filter(x => x.state === 'FIELD_PIECE_STATE_BUILDING').length,
        needsYou: ps.filter(x => x.state === 'FIELD_PIECE_STATE_NEEDS_YOU').length,
      };
      return { name: p.name, path: p.path, line: p.line || '', description: p.desc, counts, minimap: minimapOf(ps, clustersOf(m)), pinnedAccount: p.name === 'orrery' ? W.ACCOUNT.name : '' };
    }
    const dots = (p.dots || []).map(([x, y, kind]) => {
      const dot = { c: 'PROJECT_DOT_CONVERSATION', b: 'PROJECT_DOT_PART_BUILDING', w: 'PROJECT_DOT_PART_NEEDS_YOU' }[kind];
      if (!dot) throw new Error(`${p.name} has a dot of kind ${kind}`);
      return { column: Math.round((x - 50) / 5), row: Math.round((y - 33) / 5), dot };
    });
    const [building, , needsYou] = p.count || [0, 0, 0];
    return {
      name: p.name,
      path: p.path,
      line: p.line || '',
      description: p.desc,
      counts: { conversations: (p.dots || []).filter(d => d[2] === 'c').length, building, needsYou },
      minimap: dots,
      pinnedAccount: '',
    };
  });
  return list.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}

// ---- Field.Since and Field.Watch: the field's events, in order.
const STATE_WORD = {
  FIELD_PIECE_STATE_LANDED: 'landed', FIELD_PIECE_STATE_BUILDING: 'building', FIELD_PIECE_STATE_STALLED: 'stalled', FIELD_PIECE_STATE_SHAPING: 'shaping',
  FIELD_PIECE_STATE_OPEN: 'open', FIELD_PIECE_STATE_PROPOSED: 'proposed', FIELD_PIECE_STATE_NOT_STARTED: 'not started', FIELD_PIECE_STATE_NEEDS_YOU: 'needs you',
  FIELD_PIECE_STATE_WORKING: 'working', FIELD_PIECE_STATE_IDLE: 'idle', FIELD_PIECE_STATE_COULD_NOT_START: 'could not start', FIELD_PIECE_STATE_UNATTACHED: 'unattached',
};

const everyPiece = piecesOf(scenes.everyday);
const pieceNamed = id => {
  const p = everyPiece.find(x => x.id === id);
  if (!p) throw new Error(`no piece ${id} on the everyday field`);
  return p;
};

// The since list: each change, with its sentence, where {id} is that piece's own name. It happened yesterday at 21:40.
const SINCE_AT = secs('1 Dec') + 21 * 3600 + 40 * 60;
const sinceEntries = W.SINCE.events.map((e, i) => {
  const piece = pieceNamed(e.id);
  const sentence = e.say.replace(/\{([^}]+)\}/g, (_, id) => plain(pieceNamed(id).title));
  return { event: { seq: i64(i + 1), time: i64(SINCE_AT), pieceChanged: { piece: piece.id, state: STATE_WORD[piece.state] } }, sentence };
});

// streamOf numbers a stream's events from 1, each as a FieldWatchResponse.
function streamOf(events) {
  return events.map((e, i) => ({ event: { seq: i64(i + 1), time: i64(e.time), ...e.body } }));
}

// The machines' readings: cpu and memory read on 30 Nov, disk and net invented (world.js). net is the label's megabytes.
function hostReadings() {
  const at = secs('30 Nov') + 12 * 3600;
  return Object.entries(W.HOSTS).map(([host, o]) => {
    const [cpu, memory, disk, net] = o.m;
    return { time: at, body: { hostReading: { host, cpu: cpu[1], memory: memory[1], disk: disk[1], netMbPerSecond: parseFloat(net[3]), time: i64(at) } } };
  });
}

// The needs stream: the part's step, its asking, and his answer to the first choice.
function needsStream() {
  const part = pieceNamed(W.NEEDS.part);
  const choice = W.WORK[W.NEEDS.part].ask.choices[0];
  const need = `${W.NEEDS.part}-switch`;
  const step = W.DRAWN['fleet-skew'].parts[W.NEEDS.part].step;
  const t = secs('1 Dec') + 22 * 3600;
  return streamOf([
    { time: t, body: { stepMoved: { epic: part.id, step } } },
    { time: t + 60, body: { needRaised: { need, epic: part.id, question: W.NEEDS.q } } },
    { time: t + 3600, body: { needSettled: { need, answer: choice.act } } },
  ]);
}

// ---- Blueprints: the blueprint records, from the wireframe's entries for each design.
const SHEET_FAMILY = { measure: 'SHEET_FAMILY_MEASURE', scenario: 'SHEET_FAMILY_SCENARIO' };
const CAPTURE_KIND = { base: 'CAPTURE_KIND_BASE', batch: 'CAPTURE_KIND_BATCH', land: 'CAPTURE_KIND_LANDING', gap: 'CAPTURE_KIND_GAP', recut: 'CAPTURE_KIND_RECUT' };
const OUTCOME = { holds: 'VERDICT_OUTCOME_HOLDS', fails: 'VERDICT_OUTCOME_FAILS', unsure: 'VERDICT_OUTCOME_UNDETERMINED' };
const DRAWN_KINDS = ['regions', 'lines', 'says', 'calls', 'beats', 'shapes'];

// elementsOf lists what a sheet draws at one revision: a box, a line of text, a turn, a call, a beat, a world's shape or a
// scenario's path. Keys are unique. text is what an element says in words; a turn keeps its speaker apart, and shown puts
// the speaker back where the hash and the picture need it.
function elementsOf(sh, rev) {
  for (const [name, fn] of Object.entries(sh)) {
    if (typeof fn === 'function' && !DRAWN_KINDS.includes(name)) throw new Error(`sheet ${sh.id} draws with ${name}, which is not carried`);
  }
  const out = [];
  if (sh.regions) for (const [key, x, y, w, h, html, o = {}] of sh.regions(rev)) out.push({ key, o, box: { x, y, width: w, height: h }, text: plain(html) });
  if (sh.lines) for (const [key, text, o = {}] of sh.lines(rev)) if (!o.head) out.push({ key, o, text: plain(text) });
  if (sh.says) for (const [key, who, text, o = {}] of sh.says(rev)) out.push({ key, o, text: plain(text), speaker: who });
  if (sh.calls) for (const [key, fromLane, toLane, text, o = {}] of sh.calls(rev)) out.push({ key, o, text: plain(text), fromLane, toLane });
  if (sh.beats) for (const [key, lane, step, span, text, o = {}] of sh.beats(rev)) out.push({ key, o, text: plain(text), lane, step, span });
  if (sh.shapes) for (const [key, markup, at, label, o = {}] of sh.shapes(rev, false)) out.push({ key, o, text: plain(label), shape: shapeOf(markup, at, label) });
  if (sh.s) for (const [key, points, barrier, from, o = {}] of sh.s.paths) if ((o.rev || 1) <= rev) out.push({ key, o, text: `${from}: ${o.open || ''}`, path: pathOf(points, barrier, from, o) });
  // A measure draws each epic's step as a column of its own, so each step is the region its epic changes.
  if (sh.m) for (const s of sh.m.steps) out.push({ key: s.part, o: { by: [s.part], at: s.at }, text: '', measured: true });
  const seen = new Set();
  for (const e of out) {
    if (seen.has(e.key)) throw new Error(`sheet ${sh.id} draws ${e.key} twice`);
    seen.add(e.key);
  }
  return out;
}

// elementsOfSheet gives each element a sheet draws over its revisions, with what happens to it. A region present at the
// first revision and gone by the last goes; one that an epic builds comes unless the sheet keeps it as it was.
function elementsOfSheet(sh) {
  const n = sh.revs ? sh.revs.length : 1;
  const perRev = Array.from({ length: n }, (_, i) => elementsOf(sh, i + 1));
  const first = new Set(perRev[0].map(e => e.key)), last = new Set(perRev[n - 1].map(e => e.key));
  const byKey = new Map();
  for (const els of perRev) for (const e of els) byKey.set(e.key, e);
  return [...byKey.values()].map(e => {
    const { o } = e;
    let disposition;
    if (o.wont) disposition = 'REGION_DISPOSITION_WONT_BUILD';
    else if (o.varies) disposition = 'REGION_DISPOSITION_VARIES';
    else if (o.gone || (first.has(e.key) && !last.has(e.key))) disposition = 'REGION_DISPOSITION_GOES';
    else if (o.same || !o.by) disposition = 'REGION_DISPOSITION_STAYS';
    else disposition = 'REGION_DISPOSITION_COMES';
    return { ...e, disposition, epics: o.by ? [].concat(o.by) : [] };
  });
}

// shown is what an element draws in words: a turn with its speaker, and any other element with its text.
const shown = e => (e.speaker === undefined ? e.text : `${e.speaker}: ${e.text}`);

// pictureOf is a schematic of a sheet at one revision: its boxes and its lines, the wireframe having drawn no pictures.
function pictureOf(sh, rev) {
  const els = elementsOf(sh, rev);
  const w = sh.tw || 900, h = sh.h || 300;
  const body = els.map((e, i) => (e.box
    ? `<rect x="${e.box.x}" y="${e.box.y}" width="${e.box.width}" height="${e.box.height}"/><text x="${e.box.x + 4}" y="${e.box.y + 14}">${xml(shown(e))}</text>`
    : `<text x="4" y="${14 + i * 16}">${xml(shown(e))}</text>`)).join('');
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}">${body}</svg>`;
}

// sentenceOf splits a 'do|did the thing' sentence into what the epic will do and what it did.
function sentenceOf(s) {
  const [pair, ...rest] = s.split(' ');
  if (!pair.includes('|')) throw new Error(`landing sentence ${JSON.stringify(s)} has no do|did pair`);
  const [doV, didV] = pair.split('|');
  return { will: [doV, ...rest].join(' '), did: [didV, ...rest].join(' ') };
}

// pairOf gives a step's two sentences: a 'do|did' sentence, or the two written out as [will, did].
const pairOf = s => (Array.isArray(s) ? { will: s[0], did: s[1] } : sentenceOf(s));

// A world's shape is drawn in ellipses, circles and paths. The record keeps each one's cx, cy, rx, ry, r and d, and its class
// as the style it is drawn in.
const SHAPE_ELEMENT = /<(ellipse|circle|path)\b([^>]*?)\/?>/g;
const SHAPE_ATTRIBUTE = /([\w-]+)="([^"]*)"/g;
const SHAPE_KEPT = ['cx', 'cy', 'rx', 'ry', 'r', 'd'];

// shapeOf reads a world's shape: its outlines, where its label sits and how it is anchored, and the name and line it is labelled with.
function shapeOf(markup, [x, y, anchor], [name = '', line = ''] = []) {
  const outlines = [...markup.matchAll(SHAPE_ELEMENT)].map(([, element, attrs]) => {
    const attributes = {};
    let style = '';
    for (const [, attr, value] of attrs.matchAll(SHAPE_ATTRIBUTE)) {
      if (attr === 'class') style = value;
      else if (SHAPE_KEPT.includes(attr)) attributes[attr] = value;
    }
    return { element, attributes, style };
  });
  if (outlines.length !== markup.split('<').length - 1) throw new Error(`a world's shape draws an element other than an ellipse, circle or path: ${markup}`);
  return { outlines, label: { x, y }, anchor, name, line };
}

// pathOf reads a scenario's path: the points it runs through, the barrier it stops at and the angle the barrier is drawn at, the
// node it starts from, what stays open, and the probe that checks it, which is empty when nothing does.
const pathOf = (points, [x, y, angle], from, o) => ({
  points: points.map(([px, py]) => ({ x: px, y: py })), barrier: { x, y }, barrierAngle: angle, from, open: o.open || '', probe: o.probe || '',
});

// drawnOf is what an element draws, in the record's own fields: a box's place and words, a turn's speaker and words, a call's
// lanes, a beat's lane, step and span, a world's shape, a scenario's path, or a line's text. A measure's step draws a number, not
// words, so it has none.
function drawnOf(e) {
  const drawn = {};
  if (e.box) Object.assign(drawn, { place: { x: e.box.x, y: e.box.y, width: e.box.width, height: e.box.height }, words: e.text });
  else if (e.shape) drawn.shape = e.shape;
  else if (e.path) drawn.path = e.path;
  else if (!e.measured) drawn.text = e.text;
  for (const k of ['speaker', 'fromLane', 'toLane', 'lane', 'step', 'span']) if (e[k] !== undefined) drawn[k] = e[k];
  return drawn;
}

// measureOf reads a measure sheet: its axis, its base and band, its histogram and the steps its epics took.
function measureOf(m) {
  const [bandLow, bandHigh] = m.band;
  return {
    low: m.lo, high: m.hi, tick: m.tick, bin: m.bin, unit: m.unit, decimals: m.dp, lessIsBetter: !!m.lower,
    base: m.base, baseSay: m.baseSay || '', bandLow, bandHigh, bandSay: m.bandSay || '',
    histogram: m.hist.map(([value, count]) => ({ value, count })),
    steps: m.steps.map(s => ({ epic: s.part, at: s.at, delta: s.d, spread: s.spread })),
  };
}

// scenarioOf reads a scenario sheet's zones and nodes. A node that no revision names first shows at the first.
function scenarioOf(s) {
  return {
    zones: s.zones.map(([x, y, width, height, name]) => ({ x, y, width, height, name })),
    nodes: s.nodes.map(([key, x, y, width, height, label, first = 1]) => ({ key, x, y, width, height, label, firstRevision: first })),
  };
}

// goalOf reads a goal with nothing to show that it is done: the goal in the owner's words, the question the conversation asks, and
// each offer but the one that leaves the goal out, numbered from 1, each with the sheet it lands on: the sheet the goal names.
function goalOf(sh, bp) {
  if (!bp.sheets.some(x => x.id === sh.to)) throw new Error(`goal ${sh.goal} lands on sheet ${sh.to}, which does not exist`);
  return {
    words: sh.goal,
    question: sh.ask,
    offers: sh.offers.filter(([kind]) => kind !== 'none').map(([, words, where], i) => ({ number: i + 1, words, where, sheet: sh.to })),
  };
}

// partsOf lists a design's epics in start order, each with the number it is known by, its title, its short title and whether it
// is an interface epic.
function partsOf(design, bp) {
  return B.order(design).map((p, i) => {
    const shortTitle = W.SHORT[p.id];
    if (!shortTitle) throw new Error(`epic ${p.id} has no short title`);
    return { epic: p.id, number: i + 1, title: p.nm, shortTitle, interface: (bp.iface || []).includes(p.id) };
  });
}

// sheetsOf gives each sheet as the record holds it: its size, lanes, columns and how; its measure, scenario and goal where it has
// them; each revision with the regions it draws; and its regions over the design's epics.
function sheetsOf(bp) {
  return bp.sheets.map(sh => {
    const revs = sh.revs || [sh.nm];
    const regions = elementsOfSheet(sh);
    const revisions = revs.map((sentence, i) => {
      const last = i === revs.length - 1;
      const check = last ? sh.check : null;
      const els = elementsOf(sh, i + 1);
      const finalPicture = sha(pictureOf(sh, i + 1));
      return {
        number: i + 1,
        sentence,
        artifactHash: sha(JSON.stringify(els.map(e => [e.key, e.box || null, shown(e)]))),
        firstPictureHash: check ? sha(`${pictureOf(sh, i + 1)}#first`) : finalPicture,
        finalPictureHash: finalPicture,
        judgeNotes: check ? check.notes.map(([what, text]) => ({ what, text })) : [],
        whatChanged: check ? check.fixed : '',
        selfCheck: check ? `Draft ${check.drafts}: nothing hard to read; colours tell apart.` : '',
        regions: els.map(e => ({ key: e.key, ...drawnOf(e) })),
      };
    });
    const record = {
      id: sh.id,
      kind: sh.kind || '',
      family: SHEET_FAMILY[sh.kind] || 'SHEET_FAMILY_SHAPE',
      name: sh.nm,
      sideEffect: !!sh.side,
      captured: sh.live === true,
      width: sh.tw || 900,
      height: sh.h,
      lanes: sh.lanes || [],
      columns: sh.cols || 0,
      how: sh.how || '',
      revisions,
      regions: regions.map(e => {
        const at = [].concat(e.o.at || []);
        if (at.length !== e.epics.length) throw new Error(`${sh.id} region ${e.key} is changed by ${e.epics.length} epics, with ${at.length} captures`);
        return {
          key: e.key,
          ...drawnOf(e),
          disposition: e.disposition,
          epics: e.epics,
          at,
          unchecked: !!e.o.unck || !!(e.path && !e.path.probe),
          wontBuildWhy: e.o.wont || '',
          check: e.o.check || '',
          goesTo: e.o.gone || '',
        };
      }),
    };
    if (sh.m) record.measure = measureOf(sh.m);
    if (sh.s) record.scenario = scenarioOf(sh.s);
    if (sh.goal !== undefined) record.goal = goalOf(sh, bp);
    if (sh.live === true) record.captureRef = { artifactKind: sh.kind || '', harnessPaths: [], argv: [] };
    return record;
  });
}

// The design each record is of, as its field builds it: the real designs and the invented ones from their projects' fields, and
// the language's worked example from its own. Each epic's tier and place in start order come from the build.
const fieldDesigns = [scenes.everyday, F.build('now', blank(), 'commonframe'), F.build('now', blank(), 'savecraft')].flatMap(m => m.designs);
const designOf = id => (id === 'bp-example' ? W.BP_EXAMPLE : fieldDesigns.find(d => d.id === id));

// blueprintRecord turns one of the wireframe's blueprint entries into a BlueprintRecord. The pictures, artifacts and commits
// are invented: the wireframe has none of its own, so each hash is of the schematic or of the drawn regions.
function blueprintRecord(design) {
  const bp = W.BP[design];
  if (!bp) throw new Error(`no blueprint for ${design}`);
  const d = designOf(design);
  if (!d) throw new Error(`no design ${design} on any field`);
  const elementsBySheet = Object.fromEntries(bp.sheets.map(sh => [sh.id, elementsOfSheet(sh)]));

  // The pins a record holds are those standing at the design's last revision, the most revisions any of its sheets has: a pin that
  // a later revision replaces, with until, is left out, so each number is one pin. A pin an accepted offer adds stands from its
  // revision on, as the wireframe shows it.
  const lastRev = Math.max(...bp.sheets.map(sh => (sh.revs ? sh.revs.length : 1)));
  const livePins = bp.pins.filter(p => (p.rev || 1) <= lastRev && !(p.until && lastRev >= p.until));
  const numbers = new Set();
  for (const p of livePins) {
    if (numbers.has(p.n)) throw new Error(`${design}: pin ${p.n} stands twice at the last revision`);
    numbers.add(p.n);
  }

  // The series, numbered from 1 at the base. A gap kept no capture, so an epic's own captures are counted without it.
  const series = bp.caps.map((c, i) => ({ id: `c${i + 1}`, kind: CAPTURE_KIND[c.k], k: c.k, epic: c.part || '', ordinal: i + 1, commit: sha(`${design}:${i + 1}`).slice(0, 40), time: secs(c.when) }));
  const kept = epic => series.filter(c => c.epic === epic && c.k !== 'gap');
  const captureOf = (epic, i) => {
    const own = kept(epic);
    if (!own[i - 1]) throw new Error(`${design}: a verdict at capture ${i} of ${epic}, which has ${own.length}`);
    return own[i - 1];
  };

  // Each pin is on the region of its sheet nearest to it, or, on a drawing with no boxes, the first element its epic changes.
  const pins = livePins.map(p => {
    const els = elementsBySheet[p.sheet];
    if (!els) throw new Error(`${design}: pin ${p.n} is on sheet ${p.sheet}, which does not exist`);
    const boxes = els.filter(x => x.box);
    let region;
    if (boxes.length) {
      const [px, py] = p.at;
      const dist = b => Math.hypot(Math.max(b.box.x - px, 0, px - (b.box.x + b.box.width)), Math.max(b.box.y - py, 0, py - (b.box.y + b.box.height)));
      region = boxes.reduce((a, b) => (dist(b) < dist(a) ? b : a)).key;
    } else {
      const hit = els.find(x => x.epics.includes(p.part)) || els[0];
      if (!hit) throw new Error(`${design}: pin ${p.n} is on sheet ${p.sheet}, which draws nothing`);
      region = hit.key;
    }
    return {
      number: p.n,
      sheet: p.sheet,
      region,
      words: p.say,
      requirement: p.req || '',
      epic: p.part,
      movedAtRevision: p.moved || 0,
      large: !!p.big,
      seen: p.seen || '',
      firstRevision: p.rev || 1,
      offered: !!p.offer,
    };
  });

  const verdicts = livePins.flatMap(p => (p.v || []).map(([i, w]) => {
    if (!(w in OUTCOME)) throw new Error(`${design}: verdict ${w} is not holds, fails or unsure`);
    return { pin: p.n, capture: captureOf(p.part, i).id, outcome: OUTCOME[w], findings: [] };
  }));

  // A diff is each capture of an epic, for each sheet, with the regions that epic's changes touched.
  const diffs = [];
  for (const c of series) {
    if (!c.epic || c.k === 'gap') continue;
    for (const sh of bp.sheets) {
      const changes = elementsBySheet[sh.id].filter(x => x.epics.includes(c.epic)).map(x => {
        const change = { region: x.key, epics: x.epics, merged: !!x.o.merged };
        if (sh.restyled && sh.restyled.part === c.epic) {
          change.restyled = { basePictureHash: sha(pictureOf(sh, 1)), tipPictureHash: sha(pictureOf(sh, (sh.revs || [1]).length)) };
        }
        return change;
      });
      if (changes.length) diffs.push({ capture: c.id, sheet: sh.id, changes });
    }
  }

  // Each sheet says what its epics do to it. An epic with steps and no sheet of its own is said against the sheet it changes.
  const landingSentences = [];
  for (const sh of bp.sheets) {
    for (const [epic, s] of Object.entries(sh.did || {})) landingSentences.push({ epic, sheet: sh.id, ...pairOf(s) });
  }
  const said = new Set(landingSentences.map(x => x.epic));
  for (const [epic, s] of Object.entries(bp.steps || {})) {
    if (said.has(epic)) continue;
    const owner = bp.sheets.find(sh => elementsBySheet[sh.id].some(x => x.epics.includes(epic)));
    landingSentences.push({ epic, sheet: owner ? owner.id : '', ...pairOf(s) });
  }

  const strays = (bp.strayed || []).map(s => ({ what: s.say, epic: s.part, raisedToOwner: true, plannerReason: '' }));
  const captures = series.map(({ id, kind, epic, ordinal, commit, time }) => ({ id, kind, epic, ordinal, commit, time }));
  return { design, sheets: sheetsOf(bp), pins, captures, diffs, verdicts, landingSentences, strays, parts: partsOf(d, bp) };
}

// ---- the three real designs' event streams: each capture, batch and landing, the judges' rulings, what strayed, and the
// design's landing once every part has landed.
const VERDICT_WORD = { VERDICT_OUTCOME_HOLDS: 'holds', VERDICT_OUTCOME_FAILS: 'fails', VERDICT_OUTCOME_UNDETERMINED: 'undetermined' };
const CAPTURE_WORD = { CAPTURE_KIND_BASE: 'base', CAPTURE_KIND_BATCH: 'batch', CAPTURE_KIND_LANDING: 'landing', CAPTURE_KIND_RECUT: 'recut' };

function buildStream(design) {
  const record = blueprintRecord(design);
  const real = REAL.find(d => d.id === design);
  const events = [];
  const batches = {};
  const judged = new Set();
  const landed = new Set();
  for (const c of record.captures) {
    if (c.kind === 'CAPTURE_KIND_BASE' || c.kind === 'CAPTURE_KIND_RECUT' || c.kind === 'CAPTURE_KIND_LANDING') {
      if (c.kind === 'CAPTURE_KIND_LANDING') {
        const tag = real.parts.find(p => p.id === c.epic).tag;
        events.push({ time: c.time, body: { landed: { epic: c.epic, tag, commit: c.commit } } });
        landed.add(c.epic);
      }
      events.push({ time: c.time, body: { captureTaken: { capture: c.id, epic: c.epic, kind: CAPTURE_WORD[c.kind], commit: c.commit } } });
    }
    if (c.kind === 'CAPTURE_KIND_BATCH' || c.kind === 'CAPTURE_KIND_GAP') {
      batches[c.epic] = (batches[c.epic] || 0) + 1;
      events.push({ time: c.time, body: { batchPassed: { epic: c.epic, batch: batches[c.epic] } } });
    }
    if (c.kind === 'CAPTURE_KIND_BATCH') {
      events.push({ time: c.time, body: { captureTaken: { capture: c.id, epic: c.epic, kind: 'batch', commit: c.commit } } });
    }
    const here = record.verdicts.filter(v => v.capture === c.id);
    if (here.length && !judged.has(c.id)) {
      judged.add(c.id);
      events.push({ time: c.time, body: { verified: { epic: c.epic, capture: c.id } } });
    }
    for (const v of here) {
      const pin = record.pins.find(p => p.number === v.pin);
      events.push({ time: c.time, body: { pinRuled: { epic: pin.epic, pin: v.pin, capture: c.id, outcome: VERDICT_WORD[v.outcome] } } });
    }
  }
  const last = record.captures.length ? record.captures[record.captures.length - 1].time : 0;
  for (const s of record.strays) events.push({ time: last, body: { strayFound: { epic: s.epic, what: s.what } } });
  if (real.parts.every(p => landed.has(p.id))) events.push({ time: last, body: { designLanded: { design } } });
  return streamOf(events);
}

// ---- the blueprint language, as B.LANGUAGE gives it, and the worked example its record ends with.
const language = {
  sections: B.LANGUAGE.map(([heading, entries]) => ({ heading, entries: entries.map(([key, name, text]) => ({ key, name, text })) })),
  example: blueprintRecord('bp-example'),
};

// ---- the sigil parts and codes, in the wireframe's order.
const sigilParts = Object.keys(A.PART);
const sigilCodes = A.CODES.map(code => ({ code, name: A.CODE[code].name }));

// ---- the outputs: each file with its manifest entry, in order.
const out = [];
const addFile = (file, entry, value) => out.push({ file, entry: { file, ...entry }, value });
const protojson = (file, message, value, marks) => addFile(file, { message, format: 'protojson', ...marks }, value);
const stream = (file, message, value, marks) => addFile(file, { message, format: 'protojson-stream', ...marks }, value);
const names = (file, value, marks) => addFile(file, { message: '', format: 'names', ...marks }, value);
const fieldMarks = (scene, m) => ({ scene, real: MARK.field.real, invented: MARK.field.invented, invitedIds: invitedIds(m) });
const blueprintMarks = (scene, mark = MARK.blueprint) => ({ scene, real: mark.real, invented: mark.invented });
const NONE = 'None: the response carries no data of the drawing.';
const TOKEN = 'The undo token.';

const everyday = fieldOf(scenes.everyday);
protojson('field_everyday.json', 'orrery.v1.FieldGetResponse', everyday, fieldMarks('The everyday field: an ordinary day, the designs, conversations and parts as they stood on 1 Dec.', scenes.everyday));
protojson('field_needs.json', 'orrery.v1.FieldGetResponse', fieldOf(scenes.needs), fieldMarks('The needs scene: the everyday field with the one part that asks him for a decision standing in it.', scenes.needs));
protojson('field_in_flight.json', 'orrery.v1.FieldGetResponse', fieldOf(scenes.inFlight), fieldMarks('Five epics in flight with one stalled: the contract stage as it stood on 23 Nov, its epics building and one of them stalled.', scenes.inFlight));
protojson('field_ready_proposal.json', 'orrery.v1.FieldGetResponse', fieldOf(scenes.readyProposal), fieldMarks('A ready proposal: round 9 as proposed on 26 Nov, its four parts proposed and none begun.', scenes.readyProposal));
protojson('field_scale.json', 'orrery.v1.FieldGetResponse', fieldOf(scenes.scale), fieldMarks('The field at scale: thirty conversations and a hundred designs, gathered by subject.', scenes.scale));

protojson('projects_list.json', 'orrery.v1.ProjectsListResponse', { projects: projectsOf() }, {
  scene: 'Every project directory as its card draws it. orrery\'s counts and minimap come from its everyday field.',
  real: 'The five directories\' names, paths and descriptions as the drawing gives them.',
  invented: 'The other directories\' counts, minimaps and pinned account (personal-1 is invented); every dot off orrery\'s field.',
});

stream('field_watch_since.json', 'orrery.v1.FieldWatchResponse', streamOf(sinceEntries.map(e => ({ time: SINCE_AT, body: { pieceChanged: e.event.pieceChanged } }))), {
  scene: 'What changed since he last looked, as the events arrive: four changes of 1 Dec.',
  real: 'The four changes and what each piece became (1 Dec).',
  invented: 'The time of the last look and the time of day.',
});
stream('field_watch_needs.json', 'orrery.v1.FieldWatchResponse', needsStream(), {
  scene: 'The events of the needs scene: a step, a part asking him for a decision, and his answer.',
  real: 'The part, its step and its question (1 Dec, the drawing).',
  invented: 'The times, the need\'s id and the answer\'s words.',
});
stream('field_watch_hosts.json', 'orrery.v1.FieldWatchResponse', streamOf([...hostReadings(), { time: secs('1 Dec') + 16 * 3600, body: { conversationState: { conversation: '712d8a34', state: 'could not start' } } }]), {
  scene: 'Each machine\'s meters, then a conversation that could not start because its machine did not answer.',
  real: 'The cpu and memory of each machine (30 Nov).',
  invented: 'The disk and net readings, the reading times and the conversation\'s change of state.',
});
for (const design of ['accounts-round9', 'hosts-push', 'host-capacity']) {
  stream(`field_watch_${design.replace(/-/g, '_')}.json`, 'orrery.v1.FieldWatchResponse', buildStream(design), {
    scene: `The events of ${design}: each capture, batch and landing, the judges' rulings, what strayed, and its landing.`,
    real: 'The epics that landed, their tags, and the captures the drawing shows.',
    invented: 'The batch dates after 3 Dec, the commits and the judges\' rulings.',
  });
}
protojson('field_since.json', 'orrery.v1.FieldSinceResponse', { entries: sinceEntries }, {
  scene: 'What changed since he last looked, each change with its sentence.',
  real: 'The changes and their sentences (1 Dec).',
  invented: 'The time of the last look.',
});

// Every other new call answers with a response of its own: the Blueprints calls, Designs.Begin, Usage.FieldTotals, and the
// arrangement calls of the field.
const accountsRecord = blueprintRecord('accounts-round9');
const headSheet = W.BP['accounts-round9'].sheets.find(s => s.id === 'head');
protojson('blueprints_get.json', 'orrery.v1.BlueprintsGetResponse', { record: accountsRecord }, blueprintMarks('Round 9\'s blueprint record, as Blueprints.Get answers it.'));
protojson('blueprints_picture.json', 'orrery.v1.BlueprintsPictureResponse', { data: Buffer.from(pictureOf(headSheet, headSheet.revs.length)).toString('base64'), mediaType: 'image/svg+xml' }, {
  scene: 'A picture of round 9\'s head sheet at its last revision, the picture its record hashes.',
  real: 'The sheet\'s own regions.',
  invented: 'The picture: a schematic of the regions, not a capture.',
});
protojson('blueprints_comment.json', 'orrery.v1.BlueprintsCommentResponse', { record: accountsRecord }, blueprintMarks('Round 9\'s record after the owner\'s words on a pin. The record has no field for the words, so it is unchanged.'));
protojson('blueprints_resolve_stray.json', 'orrery.v1.BlueprintsResolveStrayResponse', { record: accountsRecord }, blueprintMarks('Round 9\'s record after the owner settled its stray.'));
protojson('blueprints_offer.json', 'orrery.v1.BlueprintsOfferResponse', { record: blueprintRecord('host-capacity') }, blueprintMarks('Host capacity\'s record after the owner\'s call on a goal with nothing to show it.'));
protojson('blueprints_language.json', 'orrery.v1.BlueprintsLanguageResponse', language, {
  scene: 'The blueprint language, section by section, with the record of its worked example.',
  real: 'Every ink, mark and step\'s name and meaning (blueprint.js).',
  invented: 'The worked example\'s own drawing and record.',
});

protojson('blueprint_record_accounts_round9.json', 'orrery.v1.BlueprintRecord', accountsRecord, blueprintMarks('Round 9\'s blueprint record: the form a store is seeded from.'));
protojson('blueprint_record_hosts_push.json', 'orrery.v1.BlueprintRecord', blueprintRecord('hosts-push'), blueprintMarks('Hosts push their state\'s blueprint record: the form a store is seeded from.'));
protojson('blueprint_record_host_capacity.json', 'orrery.v1.BlueprintRecord', blueprintRecord('host-capacity'), blueprintMarks('Host capacity\'s blueprint record: the form a store is seeded from.'));
protojson('blueprint_record_cf_planet.json', 'orrery.v1.BlueprintRecord', blueprintRecord('cf-planet'), blueprintMarks('Common Frame’s planet, Epsilon Eridani f: its blueprint record, the form a store is seeded from.', INVENTED_MARK['cf-planet']));
protojson('blueprint_record_cf_flight.json', 'orrery.v1.BlueprintRecord', blueprintRecord('cf-flight'), blueprintMarks('Common Frame’s flight: frame time while flying, its measures and its picture, as its blueprint record.', INVENTED_MARK['cf-flight']));
protojson('blueprint_record_cf_moons.json', 'orrery.v1.BlueprintRecord', blueprintRecord('cf-moons'), blueprintMarks('Three moons for Epsilon Eridani b: its blueprint record, the form a store is seeded from.', INVENTED_MARK['cf-moons']));
protojson('blueprint_record_sc_link.json', 'orrery.v1.BlueprintRecord', blueprintRecord('sc-link'), blueprintMarks('Savecraft’s link code: its blueprint record, with the scenario of every way a stranger takes saves.', INVENTED_MARK['sc-link']));

const acceptDesign = scenes.readyProposal.designs.find(d => d.id === W.ACCEPT.design);
protojson('designs_begin.json', 'orrery.v1.DesignsBeginResponse', { epics: acceptDesign.parts.map(p => p.id) }, {
  scene: 'Begin on round 9: the epics it started, in start order.',
  real: 'The epics and their start order.',
  invented: NONE,
});
const totalOf = cost => i64(Math.round(cost * 1e6));
protojson('usage_field_totals.json', 'orrery.v1.UsageFieldTotalsResponse', {
  unit: 'tokens',
  pieces: [
    ...scenes.everyday.convos.map(c => ({ kind: 'conversation', id: c.id, total: totalOf(F.costOf(c)) })),
    ...scenes.everyday.designs.map(d => ({ kind: 'design', id: d.id, total: totalOf(F.costOf(d)) })),
    ...scenes.everyday.designs.flatMap(d => d.parts.map(p => ({ kind: 'epic', id: p.id, total: totalOf(F.costOf(p)) }))),
  ],
}, {
  scene: 'What each piece of orrery has cost, in tokens, for the pieces of the everyday field.',
  real: 'Which pieces exist.',
  invented: 'Every total: the drawing\'s own spend figures.',
});

protojson('field_move.json', 'orrery.v1.FieldMoveResponse', { undoToken: 'move-1' }, { scene: 'A move, with the token Undo reverses it with.', real: NONE, invented: TOKEN });
protojson('field_move_cluster.json', 'orrery.v1.FieldMoveClusterResponse', { undoToken: 'move-cluster-1' }, { scene: 'A cluster\'s move, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_tie.json', 'orrery.v1.FieldTieResponse', { undoToken: 'tie-1' }, { scene: 'A conversation tied to a design, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_untie.json', 'orrery.v1.FieldUntieResponse', { undoToken: 'untie-1' }, { scene: 'A design untied from its conversation, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_rename.json', 'orrery.v1.FieldRenameResponse', {}, { scene: 'A rename: empty, since Undo does not reverse a title.', real: NONE, invented: NONE });
protojson('field_hand_back_title.json', 'orrery.v1.FieldHandBackTitleResponse', {}, { scene: 'A title handed back to the model: empty.', real: NONE, invented: NONE });
protojson('field_name_cluster.json', 'orrery.v1.FieldNameClusterResponse', { undoToken: 'name-cluster-1' }, { scene: 'A cluster named, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_recolour_cluster.json', 'orrery.v1.FieldRecolourClusterResponse', { undoToken: 'recolour-cluster-1' }, { scene: 'A cluster given a swatch, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_add_to_cluster.json', 'orrery.v1.FieldAddToClusterResponse', { undoToken: 'add-to-cluster-1' }, { scene: 'A piece added to a cluster, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_draft.json', 'orrery.v1.FieldDraftResponse', { title: W.TYPED.nm, description: W.TYPED.why }, { scene: 'A line he typed, drafted into a title and a description.', real: NONE, invented: 'The typed line and the drafted title and description.' });
protojson('field_create_design.json', 'orrery.v1.FieldCreateDesignResponse', { design: 'host-meters-on-every-conversation', undoToken: 'create-design-1' }, { scene: 'A design made where he clicked, with its undo token.', real: NONE, invented: 'The design\'s id and its token.' });
protojson('field_put_away.json', 'orrery.v1.FieldPutAwayResponse', { undoToken: 'put-away-1' }, { scene: 'A design put away, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_bring_back.json', 'orrery.v1.FieldBringBackResponse', { undoToken: 'bring-back-1' }, { scene: 'A design brought back onto the field, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_reorganize_list.json', 'orrery.v1.FieldReorganizeListResponse', {
  proposals: W.REORG.map(r => ({ id: r.id, name: r.name, reason: r.why, moves: Object.entries(r.moves).map(([piece, place]) => ({ piece, place: cell(place) })) })),
}, { scene: 'The proposals Reorganize makes: each a set of moves, with its reason.', real: NONE, invented: 'The proposals, their moves and reasons, all of the drawing\'s own.' });
protojson('field_reorganize_accept.json', 'orrery.v1.FieldReorganizeAcceptResponse', { undoToken: 'reorganize-accept-1' }, { scene: 'A proposal accepted, with its undo token.', real: NONE, invented: TOKEN });
protojson('field_reorganize_skip.json', 'orrery.v1.FieldReorganizeSkipResponse', {}, { scene: 'A proposal skipped: empty, since skipping moves nothing.', real: NONE, invented: NONE });
protojson('field_undo.json', 'orrery.v1.FieldUndoResponse', {}, { scene: 'An undo: empty.', real: NONE, invented: NONE });
protojson('field_looked.json', 'orrery.v1.FieldLookedResponse', { lookedAt: i64(secs('8 Dec') + 9 * 3600) }, { scene: 'When he looked at the field.', real: NONE, invented: 'When he looked: the drawing does not give it.' });

// The sigil names and codes are plain lists, not protojson: the wireframe's own names in its own order.
names('sigil_parts.json', { parts: sigilParts }, { scene: 'The names of the sigil parts, in the wireframe\'s order (sigils.js).', real: 'The names and the drawings they name.', invented: NONE });
names('sigil_codes.json', { codes: sigilCodes }, { scene: 'The conversation codes, in the wireframe\'s order (sigils.js).', real: 'The names and their order.', invented: 'The glyphs and hues, which are not carried.' });

// ---- write: the previous fixtures are cleared, then every fixture and the manifest are written.
for (const f of readdirSync(outdir)) if (f.endsWith('.json')) unlinkSync(join(outdir, f));
for (const o of out) writeFileSync(join(outdir, o.file), `${JSON.stringify(o.value, null, 2)}\n`);
writeFileSync(join(outdir, 'manifest.json'), `${JSON.stringify({ fixtures: out.map(o => o.entry) }, null, 2)}\n`);
