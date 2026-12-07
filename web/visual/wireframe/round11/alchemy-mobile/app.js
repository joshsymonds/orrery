// Round 11, the alchemical field on a phone: the camera, the touches, the sheet, the routes and the motion.
// Routes are the hash, <base>[/<over>]:
//   base  home · field (the list folded away) · needs (the rare day a part cannot go on without him) · many (the
//         contract stage as it stood on Nov 23: five parts being built) · accept (round 9 as it was proposed, a
//         replay) · scale (thirty conversations) · conv:<id>[:<piece it is asked about>] · notify[:open],
//         widget[:needs|:accept], tile[:needs|:accept] (Android's own surfaces, over home)
//   over  list · low (the list folded away, in a scene other than the everyday field) · since:<n> · at:<id> (the field framed on a piece) · card:<id> · ask:<part> · begun:<design> · cluster:<piece>[:name|:add]
//         · reorg · menu:<id> · tie:<design>[:<conv>] · move:<id> · here (make something at a place) · new · design
//         · find[:<words>] · help:<the over he asked from> · projects · scenes · lineage (in a conversation)
(() => {
  // sigils.js sets A, world.js sets W, real.js sets REAL, pocket.js sets K, model.js sets F, blueprint.js sets B
  // (sheets.js gives it its data) and screens.js sets V.
  const { A, W, F, V, B } = window;
  const phone = document.getElementById('phone');
  const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
  const EASE = 'cubic-bezier(.2,.8,.2,1)', SPRING = 'cubic-bezier(.3,1.5,.5,1)';
  const GOLD = '#d6ba74', PEACH = '#fab387', OX = 2700, OY = 2600; // half the size of the canvas the pieces are drawn on, in field units
  const TOP = 60, DOCK = 68, GRAB = 22; // the room the project chip, the dock and a sheet's handle take
  const SLOP = 8, FINGER = 24, HOLD = 480; // a touch that moves less than SLOP is a tap; a finger covers FINGER each way; a hold is HOLD ms
  // What he has done in this sitting: places he moved things to, ties he changed, names he gave, what he began and
  // answered, and stalled parts he handed on. off: the suggestions of a reorganization he has switched off. In a
  // conversation: unfold and showall, the tool lines he opened and the results he asked for whole; seen, the
  // conversations he marked seen. seats: the room each marker at the field's edge is keeping now. In the
  // blueprints (ed.bp): how many revisions his words have made, whether he dropped a goal that had nothing to show
  // it was done, and what he ruled on each change outside the contract.
  const S = { ed: { at: {}, conv: {}, convos: [], designs: [], answered: {}, names: {}, beats: {}, accepted: false, land: false, looked: false }, talks: {}, off: new Set(), fresh: null, made: 0, dirty: true, unfold: {}, showall: {}, seen: new Set(), seats: {} };
  S.ed.bp = { made: 1, dropped: false, strays: {} };
  // Where he is in a design's blueprints: the sheet, the layer, the revision and the capture shown, the pin he
  // picked and what he is saying about it, and whether the sheet is read at full size (as it opens) or fitted.
  const bpFresh = () => ({ sheet: null, layer: 'now', rev: 1, pin: null, note: null, at: null, fresh: null, zoom: true, looks: false, x: null });
  S.bp = bpFresh();
  // What he is making: what he typed, whether it has been drafted, its title and description, the symbol and colour
  // he chose for a conversation (none: left to chance), its place, and the unattached design it starts from, if any.
  const blank = at => ({ text: '', step: '', title: '', why: '', sym: null, hue: null, at, from: null });
  S.fresh = blank(null);
  const G = {};
  const el = html => { const t = document.createElement('template'); t.innerHTML = html.trim(); return t.content.firstElementChild; };
  const svgEl = html => el(`<svg>${html}</svg>`).firstElementChild;
  // Motion is calm by default and absent on request: with reduced motion every change is a cut.
  const anim = (node, frames, o) => node.animate(frames, { fill: 'backwards', easing: EASE, ...o, duration: calm ? 1 : o.duration, delay: calm ? 0 : o.delay || 0 });
  const keep = (node, frames, o) => anim(node, frames, { fill: 'both', ...o });

  phone.innerHTML = A.defs() + `<div class="stage"><div class="world"><svg width="${2 * OX}" height="${2 * OY}"><g class="origin" transform="translate(${OX} ${OY})"></g></svg><div class="names"></div></div></div>
    <div class="edges"></div><svg class="trail"><defs><linearGradient id="trailg" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="currentColor" stop-opacity=".06"/><stop offset="1" stop-color="currentColor" stop-opacity=".2"/></linearGradient></defs><path class="tw"/><path class="te"/></svg><div class="marks"></div><header class="top"></header><div class="scrim"></div><section class="sheet main"><div class="grab"><i></i></div><div class="sbody"></div></section><nav class="dock"></nav><div class="float"></div>
    <section class="convl"></section><div class="scrim two"></div><section class="sheet up"><div class="grab"><i></i></div><div class="sbody"></div></section><section class="shade"></section><div class="flyl"></div>`;
  const [stage, world, origin, names, edges, top, scrim, dock, float, convl, scrim2, shade, flyl] = ['.stage', '.world', '.origin', '.names', '.edges', '.top', '.scrim', '.dock', '.float', '.convl', '.scrim.two', '.shade', '.flyl'].map(s => phone.querySelector(s));
  const piece = id => origin.querySelector(`.pc[data-id="${id}"]`);
  // The stone is the stage's own ground: one tile, laid from the field's centre and scaled with the camera.
  const TILE = F.floor();
  stage.style.backgroundImage = `url("data:image/svg+xml,${encodeURIComponent(TILE.svg)}")`;
  const ground = c => ({ backgroundSize: `${(TILE.w * c.s).toFixed(2)}px ${(TILE.h * c.s).toFixed(2)}px`, backgroundPosition: `${c.tx.toFixed(1)}px ${c.ty.toFixed(1)}px` });
  const nameOf = id => names.querySelector(`[data-lk="${id}"]`);
  document.getElementById('index').innerHTML = '<h1>The field on a phone</h1><p>Round 11 · alchemy-mobile. Drawn at 412 × 915. Open it on a phone, or use it here: drag to pan, wheel to zoom.</p>' + V.SCENES.map(([go, t]) => `<a href="#${go}">${t}</a>`).join('') + '<p>† invented for the drawing</p>';

  // ------------------------------------------------------------------ the camera
  // A camera is a scale and where the field's centre falls on the screen.
  const tf = c => `translate(${c.tx.toFixed(1)}px, ${c.ty.toFixed(1)}px) scale(${c.s.toFixed(4)})`;
  const toScreen = ([x, y], c = S.cam) => [c.tx + c.s * x, c.ty + c.s * y];
  const toField = (x, y) => [(x - S.cam.tx) / S.cam.s, (y - S.cam.ty) / S.cam.s];
  const fit = (pts, rc, max, pad) => {
    const xs = pts.map(p => p[0]), ys = pts.map(p => p[1]), x0 = Math.min(...xs), x1 = Math.max(...xs), y0 = Math.min(...ys), y1 = Math.max(...ys);
    const s = Math.min(max, (rc.w - 2 * pad) / (x1 - x0), (rc.h - 2 * pad) / (y1 - y0));
    return { s, tx: rc.x + rc.w / 2 - (s * (x0 + x1)) / 2, ty: rc.y + rc.h / 2 - (s * (y0 + y1)) / 2 };
  };
  // The room the field has: under the project chip, above the sheet; or above the bar that floats while he chooses a place.
  const room = () => ({ x: 0, y: TOP, w: G.w, h: Math.max(140, Math.min(sheets.main.top, G.h - 96) - TOP - 4) });
  // The whole field: clear of the two round buttons at the right, and with room at the left for a cluster's name,
  // which keeps its size on the glass and so reaches past its cluster when the field is far off.
  const whole = () => fit(F.extent(S.m), { ...room(), x: 34, w: G.w - 90 }, 1, 10);
  // A lineage framed in the room the field has. One too wide to show whole with its words is framed about the
  // piece he asked for. least: the least scale it may be shown at.
  function frame(ids, focus, least = 0.4) {
    const pts = F.extent(S.m, ids), rc = room(), c = fit(pts, rc, 1, 14);
    if (c.s >= least || !focus) return c;
    // the window, at the least scale that keeps titles legible and apart, that holds the piece he asked for with
    // its words and as much of the rest as it can: slid from the piece toward the middle of the whole. (Near, a
    // piece says more under its title, so the window keeps more room below it.)
    const [x, y] = F.placeOf(S.m, focus), w = rc.w / least, h = rc.h / least, mid = k => (Math.min(...pts.map(p => p[k])) + Math.max(...pts.map(p => p[k]))) / 2;
    // (at the right the piece and its words also keep clear of the column of round buttons)
    const x0 = Math.max(x + 84 + 66 / least - w, Math.min(x - 84, mid(0) - w / 2)), y0 = Math.max(y + (least < 0.85 ? 116 : 240) - h, Math.min(y - 120, mid(1) - h / 2));
    return { s: least, tx: rc.x - least * x0, ty: rc.y - least * y0 };
  }
  function setCam(c, ms) {
    const from = S.cam, least = whole().s * 0.85, s = Math.max(least, Math.min(2.4, c.s)), k = s / c.s;
    // a pinch past either end holds the point under the fingers where it is
    const rc = room(), cx = rc.x + rc.w / 2, cy = rc.y + rc.h / 2, [x0, y0, x1, y1] = S.box, edge = 90;
    // and a pan never carries the plate out of the room: some of it always stays in view
    c = { s, tx: Math.max(rc.x + edge - s * x1, Math.min(rc.x + rc.w - edge - s * x0, cx - (cx - c.tx) * k)), ty: Math.max(rc.y + edge - s * y1, Math.min(rc.y + rc.h - edge - s * y0, cy - (cy - c.ty) * k)) };
    S.cam = c;
    world.style.transform = tf(c);
    Object.assign(stage.style, ground(c));
    // words are sized as the desk sizes them: with the field while it is near, and never under a legible least
    // (mobile.css). As the field draws away they outgrow their rooms, and thin() gives room in order of what matters
    world.style.setProperty('--k', c.s.toFixed(4));
    // a seal keeps 22 px across on the glass as the field draws away, so a code is found from the whole of the
    // everyday field. Further off than that it would lie on its neighbours, so it stops growing and the clusters'
    // names take over
    world.style.setProperty('--sk', Math.min(3.4, Math.max(1, 11 / (23 * c.s))).toFixed(3));
    // a cluster's border and its name keep their weight on the glass at any distance
    world.style.setProperty('--bk', (1 / Math.min(1, c.s)).toFixed(3));
    world.classList.toggle('near', c.s >= 0.85);
    // a part's description shows only when he is close, and a building part's closer still, after its step (the desk's steps)
    world.classList.toggle('close', c.s >= 1.45);
    world.classList.toggle('closest', c.s >= 1.9);
    world.classList.toggle('wee', c.s < 0.48);
    world.classList.toggle('far', c.s < 0.4); // (the desk says 0.58: a phone needs its titles from further off, and thin() keeps the ones that have room)
    world.classList.toggle('vfar', c.s < 0.3); // (the desk says 0.36: a cluster framed on a small phone is nearer than that, and still has titles to show)
    if (from && ms) { anim(world, [{ transform: tf(from) }, { transform: tf(c) }], { duration: ms }); anim(stage, [ground(from), ground(c)], { duration: ms }); }
    if (!from || from.s !== c.s) thin(); else sink();
    drawEdges();
    if (!ms) trail(0);
  }
  // Words never fall under a least size on the glass, so as the field draws away they outgrow their rooms and can
  // meet. Each asks for room in turn, in order of what matters: the selected piece, what needs him, a
  // conversation's code, its title, a part being built, a design's title, a part's title, and last of all who is
  // building and the descriptions. A cluster's name asks after the titles while he is near, where the pieces are
  // what he reads, and before them once the field is far off, where the clusters are; of two clusters' names, the
  // one that holds something that needs him asks first.
  // Near, where the phone's words are larger than the rooms the model keeps for them, a cluster's name that would
  // lie on a title rises a little off its border instead of stepping out. A request that would lie on what is
  // already placed is refused, and the name keeps what it had: so a title is shown whole or not at all, and a
  // description steps aside before any title does. Anything the open sheet has dimmed asks after everything else,
  // and every piece keeps its own room before any name is placed.
  // Boxes are worked out in the field's own units, from layout, so a camera in flight does not disturb them.
  function thin() {
    const dim = world.classList.contains('focus'), far = world.classList.contains('far'), pad = 2 / S.cam.s, kept = new Map(), got = new Map(), stop = new Set();
    const rank = e => (dim && !e.classList.contains('lit') ? 10 : 0) + (e.classList.contains('sel') ? 0 : e.matches('.dn, .pn') && e.querySelector('.asks') || e.matches('.st-wait') ? 1 : e.classList.contains('cl') ? (far ? 2 : 5.5) - (e.querySelector('u') ? 0.1 : 0) : e.classList.contains('cn') ? 3 : e.querySelector('.lv') ? 4.5 : e.classList.contains('dn') ? 5 : 6);
    // (so a conversation's code asks at 3 and its title at 4, before any design's title at 5)
    // a conversation's name and a cluster's stand above their place; the rest hang below it
    const box = (e, w, h) => { const up = e.classList.contains('cn') || e.classList.contains('cl'); return [e.offsetLeft - w / 2 - pad, e.offsetTop - (up ? h : 0) - pad, e.offsetLeft + w / 2 + pad, e.offsetTop + (up ? 0 : h) + pad]; };
    // whether a box would lie on what is already placed. any: pieces count even for a cluster's name
    const meets = (b, but, any) => [...kept].some(([own, k]) => own !== but && own !== but.dataset.lk && !(typeof own === 'string' && but.classList.contains('cl') && !any) && b[0] < k[2] && b[2] > k[0] && b[1] < k[3] && b[3] > k[1]);
    // the pieces themselves keep their room first: no name lies on a seal, a plate or a part that is not its own.
    // (A cluster's name is placed by the model where its border is clearest, and yields only to other names.)
    const sk = parseFloat(world.style.getPropertyValue('--sk'));
    // (a part's cell comes to a point at its top and its foot: the room it keeps is the cell's full width, less the points)
    for (const sp of F.spots(S.m)) if (sp.r) { const r = sp.kind === 'seal' ? 23 * sk : sp.kind === 'design' ? 48 : sp.r, ry = sp.kind === 'part' ? 18 : r; kept.set(sp.id, [sp.at[0] - r, sp.at[1] - ry, sp.at[0] + r, sp.at[1] + ry]); }
    for (const e of names.children) { e.classList.remove('out', 'short', 'brief', 'mute'); e.style.marginTop = ''; }
    // what each asks for, as the class it would then wear: short is a code alone, mute is a title alone, brief is
    // without its description and without who is building it. A part being built asks for its title first, then
    // for the line that says what is being done to it
    const asks = [...names.children].filter(e => e.offsetWidth).flatMap(e => {
      const n = rank(e), told = [...e.querySelectorAll('.ds, .who')].some(x => x.offsetHeight) ? [{ e, n: n + 7, as: '' }] : [], most = { e, n: n + 0.1, as: told.length ? 'brief' : '' };
      return e.classList.contains('cn') ? [{ e, n, as: 'short' }, { e, n: n + 1, as: 'brief' }, ...told] : e.querySelector('.lv') ? [{ e, n, as: 'mute' }, most, ...told] : [{ ...most, n }, ...told];
    }).sort((x, y) => x.n - y.n);
    for (const { e, as } of asks) {
      if (stop.has(e)) continue;
      const had = got.get(e), code = as === 'short' && e.querySelector('.cd');
      e.classList.remove('short', 'brief', 'mute');
      if (as) e.classList.add(as);
      let b = code ? box(e, code.offsetWidth, code.offsetHeight) : box(e, e.offsetWidth, e.offsetHeight);
      // a cluster's name that would lie on a title rises off its border, a line at a time, to the first place clear
      // of words and of pieces; with none, it steps out
      let risen = false;
      if (e.classList.contains('cl') && meets(b, e)) for (let up = 1; up <= 4 && !risen; up++) { e.style.marginTop = -up * (e.offsetHeight + 2 * pad) + 'px'; b = box(e, e.offsetWidth, e.offsetHeight); risen = !meets(b, e, true); }
      if (risen || !meets(b, e)) { kept.set(e, b); got.set(e, as); continue; }
      e.style.marginTop = '';
      stop.add(e);
      e.classList.remove('short', 'brief', 'mute');
      e.classList.add(had === undefined ? 'out' : had);
    }
    S.words = [...kept].filter(([e]) => typeof e !== 'string');
    S.rooms = [...kept].filter(([e]) => typeof e === 'string').map(([, b]) => b); // the room each piece keeps
    sink();
  }
  // Words the sheet's top edge would cut through step out whole, so no title is ever shown sliced; so do words a
  // marker at the field's edge had to be seated on (S.seats). This runs on every move of the camera, from the
  // boxes thin() worked out, and reads no layout.
  const onGlass = (b, c = S.cam) => [c.tx + c.s * b[0], c.ty + c.s * b[1], c.tx + c.s * b[2], c.ty + c.s * b[3]];
  const meet = (q, o) => q[0] < o[2] && q[2] > o[0] && q[1] < o[3] && q[3] > o[1];
  function sink() {
    const edge = Math.min(sheets.main.top, G.h), seats = Object.values(S.seats).flat();
    for (const [e, b] of S.words) { const q = onGlass(b); e.classList.toggle('under', (q[1] < edge && q[3] > edge - 22) || seats.some(o => meet(q, o))); } // (and through the shade just above it)
  }
  // The field has the screen, with the list folded to its strip.
  const bare = r => r.base === 'home' && !r.shade && ((r.over === '' && r.low) || r.over === 'at');
  // A marker at the field's edge (V.edge) is a piece's mark and, on the field's side of it, the piece's title. It
  // walks along its edge to the nearest seat where neither lies over a piece, a piece's words, another marker, the
  // project card or the round buttons; if that whole edge is taken it steps one row in, then two (the desk's rule).
  // A phone's field is often too full of words for that. Then it takes the nearest seat clear of everything but
  // words, and the words under it step out (sink).
  // px, py: where the piece is on the glass, as the camera c sees it. box: the room the middle of its mark may
  // stand in. taken: the seats already given; this one is added to them.
  const SEAT = [212, 56]; // the room a marker keeps: its mark, and its title on up to three lines
  function seat([px, py], [x0, y0, x1, y1], c, taken) {
    const mid = (x0 + x1) / 2, fixed = [[0, 0, G.w, TOP + 8], [G.w - 62, 0, G.w, TOP + 116], ...taken, ...S.rooms.map(b => onGlass(b, c))], words = S.words.map(([, b]) => onGlass(b, c));
    const rect = (x, y) => (x > mid ? [x - SEAT[0] + 28, y - SEAT[1] / 2, x + 28, y + SEAT[1] / 2] : [x - 28, y - SEAT[1] / 2, x + SEAT[0] - 28, y + SEAT[1] / 2]);
    const clear = held => ([x, y]) => { const q = rect(x, y); return q[0] >= 0 && q[2] <= G.w && !held.some(o => meet(q, o)); };
    let ex = Math.max(x0, Math.min(x1, px)), ey = Math.max(y0, Math.min(y1, py));
    const side = ex !== px && (ey === py || Math.abs(px - ex) > Math.abs(py - ey)), lo = side ? y0 : x0, hi = side ? y1 : x1, from = side ? ey : ex;
    const walk = Array.from({ length: 2 * Math.ceil((hi - lo) / 22) + 1 }, (_, i) => from + (i % 2 ? 1 : -1) * Math.ceil(i / 2) * 22).filter(v => v >= lo && v <= hi);
    const seats = [0, 56, 112].flatMap(d => { const o = side ? ex + (ex > mid ? -d : d) : ey + (ey > (y0 + y1) / 2 ? -d : d); return walk.map(v => (side ? [o, v] : [v, o])); });
    const at = seats.find(clear([...fixed, ...words])) || seats.find(clear(fixed));
    if (at) [ex, ey] = at;
    taken.push(rect(ex, ey));
    return { x: ex, y: ey, left: ex > mid, turn: (Math.atan2(py - ey, px - ex) * 180) / Math.PI };
  }
  // Something that needs him and is out of view gets a marker at the field's edge: its part's own mark in peach,
  // an arrow toward it, and its title. While the list is up its tray already names it, so the markers are for
  // when the field has the screen.
  function drawEdges() {
    const r = S.route, rc = room(), taken = [], band = float.offsetHeight; // (the band that says what needs him lies over the foot of the room)
    edges.innerHTML = !bare(r) ? '' : S.m.needs.map(w => {
      const at = toScreen(F.placeOf(S.m, w.part));
      if (at[0] > rc.x + 12 && at[0] < rc.x + rc.w - 12 && at[1] > rc.y && at[1] < rc.y + rc.h - 12) return '';
      return V.edge(S.m, w.part, seat(at, [rc.x + 30, rc.y + 38, rc.x + rc.w - 30, rc.y + rc.h - 32 - band], S.cam, taken), `data-go="${V.H}/at:${w.part}"`, PEACH, 'Needs you, this way');
    }).join('');
    S.seats.needs = taken;
    sink();
  }

  // ------------------------------------------------------------------ the sheet
  // One sheet rises over the field, and one over a conversation. A sheet holds one thing at a time; when what it
  // holds changes it moves to the height that thing needs. where: a top in px, or 'fit' for as tall as its content.
  function makeSheet(node) {
    const body = node.querySelector('.sbody');
    const sheet = { node, body, top: 1e4, key: '' };
    sheet.set = (html, key, where, o = {}) => {
      const was = sheet.top, same = key === sheet.key, scroll = body.scrollTop;
      body.innerHTML = html;
      node.classList.add('on');
      body.style.height = '';
      const foot = o.dock ? DOCK : 0, least = o.least || 28;
      const to = where === 'fit' ? Math.max(least, G.h - foot - GRAB - body.scrollHeight) : where;
      body.style.height = G.h - foot - GRAB - to + 'px';
      body.scrollTop = same ? scroll : 0; // (something else in the sheet starts at its top)
      windowOn(body);
      node.style.top = to + 'px';
      Object.assign(sheet, { top: to, key });
      if (was !== to && !o.cut) anim(node, [{ transform: `translateY(${Math.min(was, G.h) - to}px)` }, { transform: 'none' }], { duration: 380 });
      // what a swipe brought comes in from the side it was swiped from; anything else fades in where it stands
      if (S.side && !o.cut) anim(body, [{ opacity: 0, transform: `translateX(${S.side * 72}px)` }, { opacity: 1, transform: 'none' }], { duration: 260 });
      else if (!same && !o.cut) anim(body, [{ opacity: 0 }, { opacity: 1 }], { duration: 220, delay: 80 });
      S.side = 0;
    };
    // A sideways swipe on a sheet steps to its neighbour: the next change of the replay, or the next piece along a
    // design and its parts. A press that was a swipe presses nothing.
    let from = null;
    body.addEventListener('pointerdown', e => { from = [e.clientX, e.clientY]; });
    body.addEventListener('pointerup', e => {
      const dx = e.clientX - from[0], dy = e.clientY - from[1], ring = stepsOf(S.route), to = ring[ring.indexOf(S.route.path) + (dx < 0 ? 1 : -1)];
      if (Math.abs(dx) < 56 || Math.abs(dx) < 2 * Math.abs(dy)) return;
      S.swiped = true;
      if (to) { S.side = dx < 0 ? 1 : -1; nav(to); }
    });
    sheet.hide = cut => {
      if (sheet.top >= G.h) return;
      const was = sheet.top;
      Object.assign(sheet, { top: 1e4, key: '' });
      if (cut) { node.classList.remove('on'); return; }
      keep(node, [{ transform: 'none' }, { transform: `translateY(${G.h - was}px)` }], { duration: 300 }).finished.then(a => { a.cancel(); if (sheet.top >= G.h) node.classList.remove('on'); });
    };
    return sheet;
  }
  const sheets = { main: makeSheet(phone.querySelector('.sheet.main')), up: makeSheet(phone.querySelector('.sheet.up')) };
  // The routes a sheet's swipe steps along, in order.
  function stepsOf(r) {
    const base = here(), hit = r.over === 'card' && F.find(S.m, r.arg);
    return r.over === 'since' ? W.SINCE.events.map((_, i) => `${V.H}/since:${i}`) : hit ? [hit.d, ...B.order(hit.d)].map(x => `${base}/card:${x.id}`) : [];
  }

  // ------------------------------------------------------------------ the field
  function drawWorld(o) {
    const d = F.draw(S.m, { ...o, sel: S.sel, plan: S.plan });
    origin.innerHTML = d.pieces;
    names.innerHTML = d.names;
    world.classList.toggle('focus', !!S.lit);
    world.classList.toggle('crowd', !!S.m.far);
    for (const e of world.querySelectorAll('[data-lk]')) e.classList.toggle('lit', !!S.lit && e.dataset.lk.split(' ').every(i => S.lit.has(i)));
    for (const e of origin.querySelectorAll('.pc')) e.classList.toggle('sel', e.dataset.id === S.sel);
    thin();
  }
  // A code is never given twice while its conversation, or that conversation's history, exists.
  const usedCodes = () => new Set([...W.CONVOS, ...W.ENDED, ...S.ed.convos].map(c => c.code.split('@')[0]));
  // The seal a conversation he is making would wear: its symbol, and its colour where he chose one.
  const sealOf = o => (o.sym || A.nextCode(usedCodes())) + (o.hue === null ? '' : '@' + o.hue);
  // The conversation whose seal stands nearest a place.
  const nearSeal = (m, at) => { const [x, y] = F.px(at); return [...m.convos].sort((a, b) => Math.hypot(F.px(a.at)[0] - x, F.px(a.at)[1] - y) - Math.hypot(F.px(b.at)[0] - x, F.px(b.at)[1] - y))[0]; };
  const making = r => r.base === 'home' && ['here', 'new', 'design'].includes(r.over);
  // What stands above the pieces while he makes something or chooses a place: where the thing would be set. While
  // he is offered a design, a dotted line runs from the place to the seal of the conversation that would be asked.
  function ghostOf(r) {
    if (making(r)) {
      const [x, y] = F.px(S.fresh.at), near = nearSeal(S.m, S.fresh.at), [sx, sy] = F.px(near.at);
      const line = `<path class="hereline" style="--h:${A.code(near.code).hue}" d="M${x} ${y}L${sx} ${sy}"/>`;
      if (r.over === 'new') return { over: `<g class="ghostseal" transform="translate(${x} ${y})" style="--h:${A.code(sealOf(S.fresh)).hue}"><circle class="gr" r="23"/><circle class="gp" r="34"/></g>` };
      return r.over === 'design' ? { ghost: F.LUGS.map(n => F.add(S.fresh.at, n)), over: line } : { over: line + `<circle class="herespot" cx="${x}" cy="${y}" r="27"/>` };
    }
    if (!S.place || !S.place.to) return {};
    // a seal's place is one cell; a design's is its plate. A seal's designs are shown where they would follow it.
    return { ghost: Object.entries(S.place.to).flatMap(([id, at]) => (F.find(S.m, id).kind === 'seal' ? [at] : F.LUGS.map(n => F.add(at, n)))) };
  }

  // ------------------------------------------------------------------ routes
  function parse() {
    const path = location.hash.slice(1) || 'home', [b, o = ''] = path.split('/'), [bv, b1, b2] = b.split(':'), [over, ...rest] = o.split(':');
    // a notification exists only on the day something needs him; the widget and the tile are drawn on any day
    const sys = ['notify', 'widget', 'tile'].includes(bv), scene = !sys ? bv : bv === 'notify' ? 'needs' : b1 || 'home';
    const r = { path, base: bv === 'conv' ? 'conv' : 'home', over, arg: decodeURIComponent(rest.join(':')), low: bv === 'field', shade: sys ? (bv === 'notify' ? b1 || 'closed' : bv) : '' };
    if (over === 'low') Object.assign(r, { over: '', low: true }); // any scene's list folds away, as the everyday field's does to "field"
    if (bv === 'conv') Object.assign(r, { cid: b1, ref: b2 });
    else Object.assign(r, { home: scene, variant: ['needs', 'many', 'accept', 'scale'].includes(scene) || scene in W.MOMENTS ? scene : 'now' });
    return r;
  }
  const nav = route => { if (location.hash.slice(1) === route) go(); else location.hash = route; };
  const a0 = r => r.arg.split(':')[0];
  // The piece a route is about, if any: it is selected, its lineage is lit, and the camera frames it.
  function focusOf(r) {
    if (r.base !== 'home') return null;
    if (['at', 'menu', 'tie', 'card', 'ask', 'begun', 'move'].includes(r.over)) return r.arg.split(':')[0];
    if (r.over === 'since') return W.SINCE.events[+r.arg].id;
    return null;
  }
  // A card, drawn with where he is in its design's blueprints. A card of another design starts its blueprints afresh.
  function cardOf(m, r, base) {
    const d = F.find(m, r.arg).d;
    if (S.bpOf !== d.id) { S.bp = bpFresh(); S.bpOf = d.id; }
    return V.card(m, r.arg, base, { parts: S.parts, bp: { ...S.bp, ...S.ed.bp }, toast: S.toast && S.toast.path === r.path ? S.toast.text : '' });
  }
  // A sheet read at full size is wider than the glass: it slides sideways in its window. Over the window stands a
  // small map of the whole sheet, with each pin as a dot and a frame that says where the window is. A pin he picked
  // is brought to the middle of the window; otherwise the window stays where he left it, and opens on the first pin.
  function windowOn(body) {
    const win = body.querySelector('.bp:not(.k-none) .bpw.zoomed'); // (a goal with nothing to show it is done has no drawing to map)
    if (!win) return;
    const v = win.querySelector('.bpv'), k = win.clientWidth / v.offsetWidth, pin = n => win.querySelector(`.pin[data-pin="${n}"]`), first = body.querySelector('.pnote .pin b');
    const map = document.createElement('div');
    map.className = 'bpmap';
    map.style.height = Math.ceil(v.offsetHeight * k) + 'px';
    map.innerHTML = `<div style="width:${v.offsetWidth}px;height:${v.offsetHeight}px;transform:scale(${k.toFixed(4)})">${v.outerHTML}</div>${[...win.querySelectorAll('.pin')].map(e => `<i class="mp${e.matches('.on') ? ' on' : ''}" style="left:${(e.offsetLeft * k).toFixed(1)}px;top:${(e.offsetTop * k).toFixed(1)}px">${e.dataset.pin}</i>`).join('')}<i class="bpframe"></i>`;
    map.querySelector('.pins')?.remove();
    win.before(map);
    const frame = map.querySelector('.bpframe'), show = () => { frame.style.left = win.scrollLeft * k + 'px'; frame.style.width = win.clientWidth * k + 'px'; S.bp.x = win.scrollLeft; };
    const to = S.bp.pin && pin(S.bp.pin) ? pin(S.bp.pin) : S.bp.x === null && first && pin(first.textContent);
    win.scrollLeft = to ? to.offsetLeft - win.clientWidth / 2 : S.bp.x || 0;
    win.addEventListener('scroll', show);
    // a touch on the map brings that place to the middle of the window
    map.addEventListener('click', e => { win.scrollLeft = (e.clientX - map.getBoundingClientRect().left) / k - win.clientWidth / 2; });
    show();
  }
  // What the sheet over the field holds on this route, and how tall it stands.
  function mainSheet(m, r) {
    const a = r.arg, half = Math.round(G.h * 0.45);
    switch (r.over) {
      case '': return r.low ? { html: V.strip(m), key: 'strip', where: G.h - DOCK - GRAB - 52, dock: true } : { html: V.home(m), key: 'list', where: half, dock: true };
      case 'list': return { html: V.home(m), key: 'list', where: 28, dock: true };
      case 'since': return { html: V.since(m, +a), key: 'since', where: 'fit' };
      case 'cluster': return { html: V.cluster(m, a), key: 'cluster:' + a, where: 'fit', least: a.includes(':') ? 28 : half };
      case 'reorg': return { html: V.reorg(m, S.sug, new Set(S.sug.filter(p => !S.off.has(p.id)).map(p => p.id)), S.plan), key: 'reorg', where: 'fit', least: Math.round(G.h * 0.42) };
      case 'at': return { html: V.strip(m), key: 'strip', where: G.h - DOCK - GRAB - 52, dock: true }; // the field framed on a piece: the list folds away
      case 'card': return { html: cardOf(m, r, V.H), key: 'card:' + a, where: 28, veil: true };
      case 'ask': return { html: V.ask(m, a, V.H, m.answered[a]), key: 'ask:' + a, where: 'fit', veil: true };
      case 'begun': return { html: V.begun(m, a, V.H), key: 'begun', where: 'fit', veil: true };
      case 'menu': return { html: V.menu(m, a), key: 'menu:' + a, where: 'fit', veil: true };
      case 'tie': return { html: V.tie(m, a), key: 'tie:' + a, where: 'fit', least: half, veil: true };
      case 'here': return { html: V.here(nearSeal(m, S.fresh.at)), key: 'here', where: 'fit', veil: true };
      case 'new': return { html: V.fresh(S.fresh, A.CODES.filter(k => !usedCodes().has(k)).slice(0, 4)), key: 'new', where: 'fit', veil: true };
      case 'design': return { html: V.design(S.fresh, nearSeal(m, S.fresh.at)), key: 'design', where: 'fit', veil: true };
      case 'help': return { html: V.help(m, a, V.H), key: 'help:' + a, where: 'fit', veil: true };
      case 'find': return { html: V.find(m, a), key: 'find', where: 28, veil: true };
      case 'projects': return { html: V.projects(m), key: 'projects', where: 'fit', veil: true };
      case 'scenes': return { html: V.scenes(), key: 'scenes', where: 'fit', veil: true };
      default: return null; // choosing a place: the field has the whole screen
    }
  }
  function go() {
    const r = parse(), prev = S.route, box = phone.getBoundingClientRect(), cam0 = S.cam, top0 = Math.min(sheets.main.top, 1e4);
    if (prev && prev.path !== r.path) S.parts = false; // a part's list of its design's parts folds when he goes anywhere
    // a step of the replay plays what happened once, when he arrives at it or asks for it again. The first step is
    // the landing he missed: the field is put back to the moment before it, and it lands.
    if (r.base === 'home' && r.over === 'since' && (!prev || prev.path !== r.path || S.again)) {
      S.again = false;
      if (+r.arg === 0) { S.ed.land = true; S.dirty = true; S.fx = land; } else S.fx = () => beat(W.SINCE.events[+r.arg].id);
    }
    Object.assign(G, { w: box.width, h: box.height, x: box.left, y: box.top });
    const variant = r.variant || S.variant || 'now', jump = !prev || variant !== S.variant || G.w !== S.w || G.h !== S.h;
    if (variant !== S.variant || S.dirty) { S.m = F.build(variant, S.ed); const pts = F.extent(S.m); S.box = [Math.min(...pts.map(p => p[0])), Math.min(...pts.map(p => p[1])), Math.max(...pts.map(p => p[0])), Math.max(...pts.map(p => p[1]))]; }
    const m = S.m;
    V.H = r.home || S.home || 'home';
    V.W = G.w;
    Object.assign(S, { variant, home: V.H, dirty: false, route: r, w: G.w, h: G.h });
    if (S.toast && S.toast.path !== r.path) S.toast = null;
    S.place = r.over === 'move' ? (S.place && S.place.id === r.arg ? S.place : { id: r.arg, to: null }) : null;
    // a reorganization is worked out afresh whenever he looks at it: what is suggested, and what the rows he has
    // left switched on would do. It is only ever drawn; reorganize() is what carries it out.
    S.sug = r.base === 'home' && r.over === 'reorg' ? F.suggest(m) : null;
    S.plan = S.sug ? F.plan(variant, S.ed, m, S.sug.filter(p => !S.off.has(p.id))) : null;
    // the landing he missed is played only on the step of the replay that tells it
    if (S.ed.land && !(r.over === 'since' && +r.arg === 0)) { S.ed.land = false; S.dirty = true; go(); return; }

    // from cold the field is framed, in the room the half-open list leaves, on what needs him or is ready to begin;
    // with neither, on the part that moved last of those being built, near enough to read what is being done to it; with
    // nothing being built, on the whole plate
    if (!S.cam) S.cam = { s: 1, tx: 0, ty: 0 };
    if (jump) {
      const need = m.needs[0], ready = F.ready(m)[0], now = F.live(m);
      sheets.main.top = Math.round(G.h * 0.45);
      setCam(need ? frame(new Set(F.lineage(m, need.conv)), need.part) : ready ? frame(new Set(F.lineage(m, ready.conv)), ready.id) : now.length ? frame(F.kin(m, now[0].d.id), now[0].p.id, 0.85) : whole(), 0);
    }
    // from "+", the thing he makes is offered a place near the middle of what the field shows above its sheet: the
    // nearest with room for a design to stand. From a hold, the place is where he held. Leaving puts it out of mind
    if (making(r) && !S.fresh.at) S.fresh.at = F.freeNear(m, { id: 'new', parts: [] }, F.snap(F.cellsOf(toField(G.w / 2, TOP + 130))));
    if (!making(r) && r.base === 'home' && r.over !== 'help' && S.fresh.at) S.fresh = blank(null);

    const ms = mainSheet(m, r.base === 'home' ? r : { over: '' }); // under a conversation the list waits, as he left it
    if (ms) sheets.main.set(ms.html, ms.key, ms.where, { dock: ms.dock, least: ms.least, cut: jump }); else sheets.main.hide(jump);
    scrim.className = 'scrim' + (ms && ms.veil ? ' on' + (['ask', 'begun', 'here', 'new', 'design'].includes(r.over) ? ' clear' : '') : '');
    dock.innerHTML = V.dock();
    dock.classList.toggle('on', !!(ms && ms.dock));
    // help is asked about what the sheet holds, and closing it returns there
    top.innerHTML = V.top(m, r.over === 'help' ? r.arg : r.over ? r.over + (r.arg ? ':' + r.arg : '') : r.low && V.H !== 'field' ? 'low' : '');
    top.classList.toggle('on', r.base === 'home' && sheets.main.top > 260);
    const placed = S.place && F.find(m, S.place.id), into = S.place && S.place.into && m.clusters.find(cl => cl.has.has(S.place.into));
    float.style.bottom = S.place ? '0' : G.h - Math.min(G.h, sheets.main.top) + 'px'; // a toast rides on the sheet's top edge
    float.innerHTML = S.place ? V.placing(placed.kind === 'seal' ? A.code(placed.c.code).name : placed.d.nm, !!S.place.to, into && into.name) : S.toast && r.over !== 'card' ? V.toast(S.toast.text) : bare(r) ? V.urgent(m) : '';

    // the field: what is lit, what is selected, and where the camera rests
    // a cluster is lit as a whole: its seals, its designs and their parts
    const focus = focusOf(r), cl = r.base === 'home' && r.over === 'cluster' && m.clusters.find(c => c.has.has(r.arg.split(':')[0]));
    const all = cl ? new Set([...cl.has].flatMap(id => [id, ...(m.designs.find(d => d.id === id) || { parts: [] }).parts.map(p => p.id)])) : null;
    // what he opened last stays picked out on the field after its card or its conversation closes, until he opens
    // something else or taps the stone: its whole lineage lit, and the rest drawn back
    if (r.base === 'conv') S.picked = r.cid; else if (r.over === 'card') S.picked = a0(r); else if (r.over && !['list', 'help'].includes(r.over)) S.picked = null;
    const picked = !focus && r.base === 'home' && S.picked && F.spots(m).some(sp => sp.id === S.picked) ? S.picked : null;
    S.lit = all || (focus && r.over !== 'move' ? F.kin(m, focus) : picked ? F.kin(m, picked) : null);
    S.sel = focus && !['ask', 'begun', 'since', 'card'].includes(r.over) ? focus : picked;
    drawWorld(ghostOf(r));
    const look = S.plan && S.sug.find(p => p.id === S.look && !S.off.has(p.id)), aim = all ? `${cl.key}@${sheets.main.top}` : S.plan ? `plan:${S.look}:${[...S.off]}@${sheets.main.top}` : focus ? `${focus}@${sheets.main.top}` : 'rest';
    // a suggestion he pressed is framed from where its pieces stand to where they would; with none pressed, all of them
    if (S.plan && aim !== S.aim) { const ids = (look ? Object.keys(look.moves) : Object.keys(S.plan.at)), pts = ids.flatMap(id => [F.placeOf(m, id), F.px(S.plan.at[id])]).flatMap(([x, y]) => [[x - 80, y - 130], [x + 80, y + 100]]); setCam(pts.length ? fit(pts, room(), 1, 10) : whole(), jump ? 0 : 520); }
    else if (all && aim !== S.aim) setCam(fit(F.extent(m, all), room(), 1, 14), jump ? 0 : 520);
    else if (r.base === 'home' && focus && aim !== S.aim && r.over !== 'card' && !(S.place && S.place.to)) setCam(frame(F.kin(m, focus), focus), jump ? 0 : 520);
    // the place of what he is making is brought into the room with the seal of the nearest conversation, no nearer
    // than he was looking
    else if (making(r)) { const pts = [S.fresh.at, nearSeal(m, S.fresh.at).at].map(F.px).flatMap(([x, y]) => [[x - 70, y - 70], [x + 70, y + 70]]); setCam(fit(pts, room(), Math.min(1, S.cam.s), 10), jump ? 0 : 420); }
    else drawEdges();
    S.aim = aim;

    // a conversation, full screen, and the sheet that rises over it
    const was = prev && prev.base === 'conv';
    if (r.base === 'conv') {
      const from = !was && !jump && sourceBox(r.cid), turns = convl.querySelector('.turns'), scroll = turns && prev.cid === r.cid && turns.scrollTop !== S.rested ? turns.scrollTop : null;
      const head = r.over === 'head', hadHead = was && prev.cid === r.cid && prev.over === 'head';
      convl.innerHTML = V.conv(m, r.cid, { ref: r.ref, turns: S.talks[r.cid], head, seen: S.seen.has(r.cid), open: S.unfold, all: S.showall });
      // the whole head comes down from under its row, and goes back up under it
      const panel = convl.querySelector('.hpanel');
      if (head && !hadHead && !jump) anim(panel, [{ transform: 'translateY(-100%)' }, { transform: 'none' }], { duration: 240 });
      if (hadHead && !head && !jump) { panel.hidden = false; keep(panel, [{ transform: 'none' }, { transform: 'translateY(-100%)' }], { duration: 200 }).finished.then(a => { a.cancel(); panel.hidden = true; }); }
      convl.classList.add('on');
      // it opens where today's does: at the rule over what is new since he looked, or with none at the end. Until he
      // moves the page it is set there again each time it is drawn, so a face of type that loads late (the page is
      // drawn again when one does) does not leave it short of the end
      const t = convl.querySelector('.turns'), fresh = t.querySelector('.rule.new');
      t.scrollTop = scroll === null ? (fresh ? fresh.offsetTop - t.offsetTop - 10 : t.scrollHeight) : scroll;
      if (scroll === null) S.rested = t.scrollTop;
      // the seal's flight is measured to where the head will rest, before the screen starts to slide in
      if (!was && !jump) { if (from) { fly(convl.querySelector('.sealwrap'), from); trailTo(from, A.code(m.convos.find(c => c.id === r.cid).code).hue, true); } anim(convl, [{ transform: 'translateX(100%)' }, { transform: 'none' }], { duration: 340 }); }
      const b = here(), a = r.arg;
      const us = r.over === 'help' ? { html: V.help(m, a, b), where: 'fit' } : r.over === 'more' ? { html: V.more(m, r.cid, b), where: 'fit' } : r.over === 'lineage' ? { html: V.lineage(m, r.cid, b), where: 'fit', least: Math.round(G.h * 0.3) } : r.over === 'card' ? (V.steered(m, a, b) ? { html: cardOf(m, r, b), where: 28 } : { html: V.peek(m, a, b), where: 'fit' }) : r.over === 'peek' ? { html: V.peek(m, a, b), where: 'fit' } : r.over === 'ask' ? { html: V.ask(m, a, b, m.answered[a]), where: 'fit' } : r.over === 'begun' ? { html: V.begun(m, a, b), where: 'fit' } : null;
      if (us) sheets.up.set(us.html, r.over + ':' + a, us.where, { least: us.least, cut: jump }); else sheets.up.hide(jump);
      scrim2.classList.toggle('on', !!us);
    } else {
      sheets.up.hide(true);
      scrim2.classList.remove('on');
      if (was && !jump && piece(prev.cid)) trailTo(piece(prev.cid).getBoundingClientRect(), A.code(m.convos.find(c => c.id === prev.cid).code).hue, false);
      if (was && !jump) keep(convl, [{ transform: 'none' }, { transform: 'translateX(100%)' }], { duration: 280 }).finished.then(a => { a.cancel(); if (S.route.base !== 'conv') { convl.classList.remove('on'); convl.innerHTML = ''; } });
      else { convl.classList.remove('on'); convl.innerHTML = ''; }
    }

    // the Android shade, over everything
    if (r.shade) { shade.innerHTML = r.shade === 'widget' ? V.widget(m) : r.shade === 'tile' ? V.tile(m) : V.shade(m, r.shade); shade.classList.add('on'); }
    else if (prev && prev.shade && !jump) keep(shade, [{ opacity: 1 }, { opacity: 0 }], { duration: 260 }).finished.then(a => { a.cancel(); shade.classList.remove('on'); });
    else shade.classList.remove('on');

    trail(jump ? 0 : 420, cam0, top0);
    const inp = r.base === 'home' && ['find', 'new', 'design', 'cluster'].includes(r.over) && sheets.main.body.querySelector('.inp');
    if (inp) { inp.focus({ preventScroll: true }); inp.setSelectionRange(inp.value.length, inp.value.length); }
    if (S.fx) { const fx = S.fx; S.fx = null; fx(); }
  }
  // Where a conversation's seal is on the glass right now: its row in the list if that shows, else its piece.
  function sourceBox(cid) {
    const row = sheets.main.body.querySelector(`[data-row="${cid}"] .seal`), pc = piece(cid);
    if (row && row.getBoundingClientRect().top < G.y + G.h - DOCK) return row.getBoundingClientRect();
    return pc ? pc.getBoundingClientRect() : null;
  }
  // An emblem travels from where it was pressed to the head of what opened, so the eye keeps hold of it.
  function fly(target, from) {
    const to = target.getBoundingClientRect(), ghost = el(`<div class="fly" style="left:${to.left - G.x}px;top:${to.top - G.y}px;width:${to.width}px;height:${to.height}px">${target.innerHTML}</div>`);
    flyl.append(ghost);
    anim(ghost, [{ transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width})` }, { transform: 'none' }], { duration: 420 }).finished.then(() => ghost.remove());
    anim(target, [{ opacity: 0 }, { opacity: 0 }], { duration: 400 });
  }

  // ------------------------------------------------------------------ touches in the field
  // One finger that moves pans, wherever it started: on a piece or on open stone. Two fingers pinch, about the
  // point between them. One tap opens: a seal its conversation, a design or a part its card, a cluster's name its
  // sheet, Orrery's mark what changed. A tap on open stone closes what is open and makes nothing. A hold on a seal
  // or a design opens its menu. Nothing
  // in the field is dragged from its place.
  const fingers = new Map();
  let press = null;
  const local = e => [e.clientX - G.x, e.clientY - G.y];
  const spread = () => { const [a, b] = [...fingers.values()]; return { d: Math.hypot(a[0] - b[0], a[1] - b[1]), mid: [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2] }; };
  // What is under a finger, nearest first. A finger covers FINGER px each way, so a piece is hit when its edge is
  // within that. A cluster's name stands on its border (or a little above it, where thin() raised it), is as wide
  // as its words, and is hit anywhere along them unless it has stepped out.
  // (and not at all while a suggested reorganization is drawn over the field)
  const shown = s => s.kind !== 'cluster' || (!S.plan && !names.querySelector(`.nm.cl[data-cl="${s.id}"]`).classList.contains('out'));
  const under = ([x, y]) => F.spots(S.m).filter(shown).map(s => { const [sx, y0] = toScreen(s.at), sy = s.kind === 'cluster' ? y0 - 11 + S.cam.s * (parseFloat(names.querySelector(`.nm.cl[data-cl="${s.id}"]`).style.marginTop) || 0) : y0, along = Math.max(0, Math.abs(sx - x) - (s.wide || 0) * 4.4); return { ...s, far: Math.hypot(along, sy - y), reach: Math.max(FINGER, s.r * S.cam.s) }; }).filter(s => s.far <= s.reach).sort((a, b) => a.far - b.far);
  stage.addEventListener('pointerdown', e => {
    stage.setPointerCapture(e.pointerId);
    fingers.set(e.pointerId, local(e));
    clearTimeout(press && press.hold);
    // the field answers its own touches, on the lift or on a hold. The click the browser sends after such a touch
    // belongs to nothing: by then a sheet or a conversation the touch opened may lie under the finger
    S.spent = true;
    if (fingers.size === 2) { press = { pinch: spread(), cam: S.cam, moved: true }; return; }
    const at = local(e);
    press = { at, cam: S.cam, moved: false, hold: setTimeout(() => { if (press && !press.moved) { press.moved = true; held(at); } }, HOLD) };
  });
  stage.addEventListener('pointermove', e => {
    if (!fingers.has(e.pointerId) || !press) return;
    fingers.set(e.pointerId, local(e));
    if (press.pinch) {
      if (fingers.size < 2) return;
      const now = spread(), was = press.pinch, k = now.d / was.d;
      setCam({ s: press.cam.s * k, tx: now.mid[0] - (was.mid[0] - press.cam.tx) * k, ty: now.mid[1] - (was.mid[1] - press.cam.ty) * k }, 0);
      return;
    }
    const [x, y] = local(e), dx = x - press.at[0], dy = y - press.at[1];
    if (!press.moved && Math.hypot(dx, dy) < SLOP) return;
    press.moved = true;
    clearTimeout(press.hold);
    setCam({ s: press.cam.s, tx: press.cam.tx + dx, ty: press.cam.ty + dy }, 0);
  });
  const lift = e => {
    if (!fingers.delete(e.pointerId) || !press) return;
    clearTimeout(press.hold);
    // one finger of a pinch lifted: the other carries on as a pan from where the field now is
    if (fingers.size === 1) { press = { at: [...fingers.values()][0], cam: S.cam, moved: true }; return; }
    const p = press;
    press = null;
    if (!p.moved && e.type === 'pointerup') tap(p.at);
  };
  stage.addEventListener('pointerup', lift);
  stage.addEventListener('pointercancel', lift);
  function tap(at) {
    // choosing a place: it settles on the clear place nearest his finger, and one more press puts it there
    if (S.place) {
      const id = S.place.id;
      S.place = { id, to: F.settle(S.m, F.movedTo(S.m, id, F.snap(F.cellsOf(toField(...at))))) };
      go();
      return;
    }
    const near = under(at), best = near[0];
    if (!best) { if (S.route.over) nav(V.H); else if (S.picked) { S.picked = null; go(); } return; }
    // a tap that could mean two pieces is not guessed at: the field comes closer, about the finger, until it means one
    // (the centre mark is not a rival: it is never what a tap on a piece beside it meant)
    const rival = best.kind !== 'cluster' && near.slice(1).find(s => { const [ax, ay] = toScreen(best.at), [bx, by] = toScreen(s.at); return s.kind !== 'centre' && s.kind !== 'cluster' && Math.hypot(ax - bx, ay - by) < 2 * FINGER; });
    const apart = rival && Math.hypot(toScreen(best.at)[0] - toScreen(rival.at)[0], toScreen(best.at)[1] - toScreen(rival.at)[1]);
    if (rival && S.cam.s < 2.4) { const k = Math.min(2.4 / S.cam.s, Math.max(1.6, (2.3 * FINGER) / Math.max(apart, 6))); setCam({ s: S.cam.s * k, tx: at[0] - (at[0] - S.cam.tx) * k, ty: at[1] - (at[1] - S.cam.ty) * k }, 360); return; }
    nav(best.kind === 'centre' ? `${V.H}/since:0` : best.kind === 'cluster' ? `${V.H}/cluster:${best.id}` : best.kind === 'seal' ? 'conv:' + best.id : `${V.H}/card:${best.id}`);
  }
  function held(at) {
    const best = under(at)[0];
    if (best && best.kind !== 'centre' && !S.place) nav(`${V.H}/${best.kind === 'part' ? 'card' : best.kind === 'cluster' ? 'cluster' : 'menu'}:${best.id}`);
    // a hold on empty field makes something there: the nearest place with room for it
    if (!best && !S.place) { S.fresh = blank(F.freeNear(S.m, { id: 'new', parts: [] }, F.snap(F.cellsOf(toField(...at))))); nav(`${V.H}/here`); }
  }
  // On a desk, for trying the wireframe with a mouse: the wheel stands in for a pinch.
  stage.addEventListener('wheel', e => {
    e.preventDefault();
    const [x, y] = local(e), k = Math.exp(-e.deltaY * 0.0015);
    setCam({ s: S.cam.s * k, tx: x - (x - S.cam.tx) * k, ty: y - (y - S.cam.ty) * k }, 0);
  }, { passive: false });

  // A sheet is dragged by its handle. The list has three heights: folded away, half, and the whole screen. Any
  // other sheet is dragged down to put it away.
  for (const sheet of Object.values(sheets)) {
    const grab = sheet.node.querySelector('.grab');
    let from = null;
    grab.addEventListener('pointerdown', e => { grab.setPointerCapture(e.pointerId); from = { y: e.clientY, top: sheet.top }; });
    grab.addEventListener('pointermove', e => { if (from) sheet.node.style.top = Math.max(28, from.top + e.clientY - from.y) + 'px'; });
    grab.addEventListener('pointerup', e => {
      if (!from) return;
      const to = Math.max(28, from.top + e.clientY - from.y), rest = from.top, r = S.route, list = sheet === sheets.main && r.base === 'home' && ['', 'list'].includes(r.over);
      from = null;
      sheet.top = to; // the sheet settles from where his finger left it
      // the everyday field folds its list away to the route "field"; any other scene to its own name and "/low"
      if (list) { const home = V.H === 'field' ? 'home' : V.H, stops = [[28, home + '/list'], [Math.round(G.h * 0.45), home], [G.h - DOCK - GRAB - 52, home === 'home' ? 'field' : home + '/low']]; nav(stops.sort((a, b) => Math.abs(a[0] - to) - Math.abs(b[0] - to))[0][1]); }
      else if (to > rest + 90) nav(sheet === sheets.up ? here() : V.H);
      else go();
    });
  }

  // ------------------------------------------------------------------ trails
  // A translucent channel joins a piece on the field to the sheet that is about it. It is the desk's: one soft wedge
  // and two thin lines in the piece's own colour, closed round the piece by an arc. On the desk it reaches sideways
  // to a pane; here it reaches down to the middle of the sheet's top edge. It follows the
  // camera, and it runs out and back with the sheet. A sheet that rises past its piece (a card) takes the channel up
  // with it, over itself, and lets it go once it is at rest; a conversation, which comes in from the side, draws it
  // from its seal to its head.
  const trailEl = phone.querySelector('.trail'), marks = phone.querySelector('.marks'), SPAN = 150, asPath = d => `path("${d}")`;
  // (the wedge and its two lines are one shape, drawn twice: filled, and as an open line)
  const trailAnim = (frames, o) => { for (const e of trailEl.querySelectorAll('path')) anim(e, frames, o); };
  const trailSet = (d, hue, on) => { trailEl.style.color = hue; for (const e of trailEl.querySelectorAll('path')) { e.setAttribute('d', d); e.style.opacity = on ? 1 : 0; } };
  const hueOf = hit => (hit.kind === 'seal' ? A.code(hit.c.code).hue : hit.kind === 'design' ? '#d9c48e' : hit.p.st === 'wait' ? PEACH : hit.p.st === 'gold' ? GOLD : hit.p.st === 'quick' ? '#eaf0ff' : '#8590a2');
  // The channel from a piece to a sheet whose top edge is at top, as the camera c sees it. It never disappears:
  // when the piece is out of the field's room, the channel runs to the edge of the room nearest it, and the
  // piece's marker stands there: its mark, an arrow, and its title (off: where, which way, and the title's side).
  function channel(id, top, c) {
    const hit = F.find(S.m, id), [px, py] = toScreen(F.placeOf(S.m, id), c), open = top - TOP > 150, out = open && (px < 14 || px > G.w - 14 || py < TOP || py > top - 12);
    const kept = [], off = out ? seat([px, py], [32, TOP + 38, G.w - 32, top - 40], c, kept) : null, x = out ? off.x : px, y = out ? off.y : py;
    const w = out ? 27 : Math.max(9, (hit.kind === 'seal' ? 23 : hit.kind === 'design' ? 42 : 24) * c.s) + 7, on = top > y + w;
    return { id, hue: hueOf(hit), on, off, kept, d: `M${G.w / 2 - SPAN / 2} ${top}L${(x - w).toFixed(1)} ${y.toFixed(1)}A${w.toFixed(1)} ${w.toFixed(1)} 0 0 ${on ? 1 : 0} ${(x + w).toFixed(1)} ${y.toFixed(1)}L${G.w / 2 + SPAN / 2} ${top}` };
  }
  // was, top0: the camera and the sheet's top edge as they were, when this is a change to be shown as one.
  function trail(ms, was, top0) {
    const r = S.route, id = r.base === 'home' && ['card', 'ask', 'begun', 'menu', 'tie', 'since'].includes(r.over) && focusOf(r), top = Math.min(sheets.main.top, G.h), prev = S.trail;
    const now = id && piece(id) ? channel(id, top, S.cam) : null, show = k => ({ d: asPath(k.d), opacity: k.on ? 1 : 0 });
    if (now) trailSet(now.d, now.hue, now.on); else if (prev) trailSet(prev.d, prev.hue, false);
    marks.innerHTML = now && now.off ? V.edge(S.m, id, now.off, `data-do="aim:${id}"`, now.hue, 'Go to it on the field') : '';
    S.seats.trail = now ? now.kept : [];
    sink();
    // a new channel runs out from where the sheet's edge was; one that is put away runs back to where it now is
    // (one that ends above its piece, under a card, stays a moment over the card before it goes)
    if (ms && now && !(prev && prev.id === now.id)) trailAnim([{ d: asPath(channel(id, Math.min(top0, G.h), was).d), opacity: 1 }, { d: asPath(now.d), opacity: 1, offset: now.on ? 1 : 0.6 }, show(now)], { duration: now.on ? ms : 760 });
    else if (ms && now) trailAnim([show(prev), show(now)], { duration: ms });
    else if (ms && prev && piece(prev.id)) trailAnim([{ d: asPath(prev.d), opacity: 1 }, { d: asPath(channel(prev.id, top, S.cam).d), opacity: 0 }], { duration: ms });
    S.trail = now;
  }
  // The same for a conversation: from its seal on the field, or in its row, to the head of its screen as that slides
  // in, and back as it slides out.
  function trailTo(from, hue, opens) {
    const x = from.left + from.width / 2 - G.x, y = from.top + from.height / 2 - G.y, w = from.width / 2 + 7, edge = e => `M${e} 112L${x} ${y + w}A${w} ${w} 0 0 1 ${x} ${y - w}L${e} 0`;
    trailSet(edge(0), hue, false);
    trailAnim(opens ? [{ d: asPath(edge(G.w)), opacity: 1 }, { d: asPath(edge(0)), opacity: 1, offset: 0.6 }, { d: asPath(edge(0)), opacity: 0 }] : [{ d: asPath(edge(0)), opacity: 1 }, { d: asPath(edge(G.w)), opacity: 1, offset: 0.7 }, { d: asPath(edge(G.w)), opacity: 0 }], { duration: opens ? 620 : 460 });
    S.trail = null;
  }

  // ------------------------------------------------------------------ motion in the field
  // Nothing here loops. Each motion is one thing that happened, played once.
  // Where every piece stands now, so a change that moves pieces can be shown as a move.
  const places = () => Object.fromEntries(F.spots(S.m).map(s => [s.id, s.at]));
  // Pieces that stand somewhere else than they did slide there; what joins them is drawn in after.
  function slide(was) {
    for (const [id, to] of Object.entries(places())) {
      const from = was[id], pc = piece(id), name = nameOf(id);
      if (!from || !pc || (from[0] === to[0] && from[1] === to[1])) continue;
      anim(pc.firstElementChild, [{ transform: `translate(${from[0] - to[0]}px, ${from[1] - to[1]}px)` }, { transform: 'none' }], { duration: 460, easing: SPRING });
      if (name) anim(name, [{ translate: `${from[0] - to[0]}px ${from[1] - to[1]}px` }, { translate: '0px 0px' }], { duration: 460, easing: SPRING });
      for (const line of origin.querySelectorAll(`.rod[data-rod="${id}"], .cord[data-cord="${id}"], .knot[data-knot="${id}"]`)) anim(line, [{ opacity: 0 }, { opacity: 0, offset: 0.7 }, { opacity: 1 }], { duration: 520 });
    }
  }
  // One ring runs out from a piece: the mark of one thing that happened to it. In the replay its colour says what:
  // red for a conversation that could not start, white for work that moved.
  function beat(id, hue) {
    const pc = piece(id), hit = F.find(S.m, id);
    if (!pc) return;
    const ring = svgEl(`<circle class="fx ring" r="26" style="--h:${hue || (hit.c && hit.kind === 'seal' && hit.c.state === 'failed' ? '#f38ba8' : '#eaf0ff')}"/>`);
    pc.firstElementChild.prepend(ring);
    keep(ring, [{ transform: 'scale(1)', opacity: 0.9 }, { transform: 'scale(2.6)', opacity: 0 }], { duration: 700, easing: 'ease-out' }).finished.then(() => ring.remove());
  }
  // The piece that asked has its answer: the peach drains out of it and one ring runs out from where it stood.
  function settle(id) {
    const pc = piece(id);
    if (!pc) return;
    beat(id, PEACH);
    for (const shape of pc.querySelectorAll('.pl')) anim(shape, [{ fill: PEACH, stroke: '#ffd3b4', offset: 0 }], { duration: 620 });
    anim(pc.firstElementChild, [{ color: '#2a1708', offset: 0 }], { duration: 620 });
    if (nameOf(id)) anim(nameOf(id), [{ color: PEACH, offset: 0 }], { duration: 620 });
  }
  // Quicksilver runs the length of a rod, from the piece it starts after to the piece it feeds, then the rod takes its own metal.
  const run = (rod, width, ms, wait) => { const len = rod.getTotalLength(); anim(rod, [{ strokeDasharray: `0 ${len}`, stroke: '#fff', strokeWidth: width }, { strokeDasharray: `${len} ${len}`, stroke: '#fff', strokeWidth: width, offset: 0.8 }, { strokeDasharray: `${len} ${len}`, offset: 0.99 }], { duration: ms, delay: wait, easing: 'ease-in' }); };
  // Let's begin: quicksilver runs down each rod in start order, and each mould it reaches takes its metal.
  function pour(id) {
    for (const p of S.m.designs.find(x => x.id === id).parts) {
      const wait = 200 + p.tier * 620, pc = piece(p.id);
      for (const rod of origin.querySelectorAll(`.rod[data-rod="${p.id}"] .r1`)) run(rod, 5, 620, wait);
      anim(pc.querySelector('.pl'), [{ stroke: '#4d5767', strokeDasharray: 'none', fill: '#05070a', offset: 0 }, { stroke: '#fff', fill: 'rgba(234,240,255,.5)', offset: 0.5 }], { duration: 520, delay: wait + 420 });
      anim(pc.firstElementChild, [{ color: '#4d5767', offset: 0 }], { duration: 300, delay: wait + 420 });
      anim(nameOf(p.id), [{ color: '#8590a2', offset: 0 }], { duration: 300, delay: wait + 420 });
    }
  }
  // A cord forms from the seal to the design, and its knot closes.
  function tieFx(did) {
    const cord = origin.querySelector(`.cord[data-cord="${did}"]`), knot = origin.querySelector(`.knot[data-knot="${did}"]`);
    anim(cord.querySelector('.c0'), [{ opacity: 0 }, { opacity: 1 }], { duration: 200, delay: 520 });
    anim(cord.querySelector('.c1'), [{ strokeDasharray: '0 1' }, { strokeDasharray: '1 1' }], { duration: 480, delay: 160, easing: 'ease-in-out' });
    anim(knot, [{ transform: 'scale(0)' }, { transform: 'scale(1.6)', offset: 0.7 }, { transform: 'scale(1)' }], { duration: 300, delay: 600 });
  }
  // A conversation appears: a ring closes on the place and the seal sets into it.
  function appear(cid) {
    const pc = piece(cid), ring = svgEl('<circle class="fx ring" r="26"/>');
    pc.firstElementChild.before(ring);
    keep(ring, [{ transform: 'scale(3.2)', opacity: 0 }, { transform: 'scale(1.5)', opacity: 0.9, offset: 0.5 }, { transform: 'scale(1)', opacity: 0 }], { duration: 620 }).finished.then(() => ring.remove());
    anim(pc.firstElementChild, [{ transform: 'scale(.2)', opacity: 0 }, { transform: 'scale(1.14)', opacity: 1, offset: 0.7 }, { transform: 'none', opacity: 1 }], { duration: 520, delay: 180 });
  }
  // What landed while he was away, played once: Engine work's vessel fills and turns gold; a pulse runs back along
  // the rods it grew from, into the design; it was the last, so every part folds into the rim and the plate turns gold.
  function land() {
    const { d, p } = F.partOf(S.m, 'host-engine-work'), cell = piece(p.id), home = F.px(d.at), at = q => F.px(F.add(d.at, q.rel));
    keep(cell.querySelector('.liq'), [{ transform: 'none' }, { transform: 'translateY(-12px)' }], { duration: 380 });
    keep(cell.querySelector('.pl'), [{ stroke: GOLD, fill: '#1d1a15' }], { duration: 340, delay: 380 });
    keep(cell.firstElementChild, [{ color: GOLD }], { duration: 340, delay: 380 });
    keep(nameOf(p.id), [{ color: GOLD }], { duration: 340, delay: 380 });
    // the way home: this part, then each part it started after, then the plate, back along each one's rod
    const way = [p];
    while (way[way.length - 1].ups.length) way.push(way[way.length - 1].ups[0]);
    const pts = [at(p), ...way.flatMap(q => [...q.ways[0].pts].reverse().slice(1).map(c => F.add(home, c)))];
    const len = pts.slice(1).map((q, i) => Math.hypot(q[0] - pts[i][0], q[1] - pts[i][1])), total = len.reduce((a, b) => a + b, 0);
    const pulse = svgEl('<g class="fx pulse"><circle r="13" fill="url(#glow-gold)"/><circle r="4.5"/></g>');
    origin.append(pulse);
    let done = 0;
    keep(pulse, pts.map((q, i) => { const f = { transform: `translate(${q[0]}px, ${q[1]}px)`, offset: done / total }; done += len[i] || 0; return f; }), { duration: 900, delay: 640, easing: 'ease-in-out' });
    keep(pulse, [{ opacity: 0 }, { opacity: 1, offset: 0.1 }, { opacity: 1, offset: 0.9 }, { opacity: 0 }], { duration: 1000, delay: 600 });
    const plate = piece(d.id);
    keep(plate.querySelector(`[data-seg="${p.id}"]`), [{ stroke: '#fff0c2' }, { stroke: GOLD }], { duration: 420, delay: 1500 });
    d.parts.forEach(q => {
      const c = at(q), t = 2150 + (3 - q.tier) * 90;
      keep(piece(q.id).firstElementChild, [{ transform: 'none', opacity: 1 }, { transform: `translate(${(home[0] - c[0]) * 0.86}px, ${(home[1] - c[1]) * 0.86}px) scale(.3)`, opacity: 0 }], { duration: 520, delay: t, easing: 'cubic-bezier(.5,0,.9,.4)' });
      keep(nameOf(q.id), [{ opacity: 0 }], { duration: 200, delay: t });
      for (const rod of origin.querySelectorAll(`.rod[data-rod="${q.id}"]`)) keep(rod, [{ opacity: 0 }], { duration: 300, delay: t + 200 });
    });
    for (const lug of plate.querySelectorAll('.lug')) keep(lug, [{ stroke: '#a48b52', fill: '#1f1c1a' }], { duration: 420, delay: 2700 });
    keep(plate.firstElementChild, [{ color: GOLD }], { duration: 420, delay: 2700 });
    keep(nameOf(d.id), [{ color: GOLD }], { duration: 420, delay: 2700 }).finished.then(() => { if (S.ed.land) { S.ed.land = false; S.dirty = true; go(); } });
  }

  // ------------------------------------------------------------------ what a press does
  // Something he did that can be put back: the toast says what happened and offers Undo until he does something else.
  const did = (text, path, undo) => { S.toast = { text, path }; S.undo = undo; };
  // The screen he is on, as the base of a route: a conversation, or home.
  const here = () => (S.route.base === 'conv' ? 'conv:' + S.route.cid + (S.route.ref ? ':' + S.route.ref : '') : V.H);
  const DO = {
    whole: () => { setCam(whole(), 520); S.aim = 'whole'; },
    // An answer is carried out at once: the part stops asking and goes on, doing what he picked.
    answer: (id, i) => { S.ed.answered[id] = +i; S.dirty = true; S.fx = () => settle(id); go(); },
    unanswer: id => { delete S.ed.answered[id]; S.dirty = true; go(); },
    // Let's begin starts every part of a proposal, in start order. It can be put back until a part lands.
    begin: id => { S.ed.accepted = true; S.dirty = true; S.fx = () => pour(id); nav(`${here()}/begun:${id}`); },
    unbegin: id => { S.ed.accepted = false; S.dirty = true; nav(`${here()}/card:${id}`); },
    // Tying is said by name, confirmed, and can be put back. An empty conversation unties.
    tie: (id, cid) => {
      const m = S.m, d = m.designs.find(x => x.id === id), was = d.conv, to = m.convos.find(c => c.id === cid), path = `${V.H}/at:${id}`;
      S.ed.conv[id] = cid || null; S.dirty = true;
      did(to ? `“${d.nm}” is tied to ${A.code(to.code).name}.` : `“${d.nm}” is untied.`, path, () => { S.ed.conv[id] = was; });
      if (to) S.fx = () => tieFx(id);
      nav(path);
    },
    place: () => {
      const { id, to } = S.place, before = { ...S.ed.at }, was = places(), path = `${V.H}/at:${id}`, hit = F.find(S.m, id);
      Object.assign(S.ed.at, to); S.dirty = true;
      did(`${hit.kind === 'seal' ? A.code(hit.c.code).name : `“${hit.d.nm}”`} moved.`, path, () => { S.ed.at = before; });
      S.fx = () => slide(was);
      nav(path);
    },
    unplace: () => nav(`${V.H}/at:${S.place.id}`),
    undo: () => { S.undo(); S.toast = null; S.dirty = true; go(); },
    sym: k => { S.fresh.sym = k || null; go(); },
    hue: i => { S.fresh.hue = i === '' ? null : +i; go(); },
    // A model drafts a title and a description from what he typed. The wireframe has the desk's draft for one line
    // of each kind; for anything else it keeps his words as the title and leaves the description to him.
    draft: () => {
      const o = S.fresh, t = S.route.over === 'design' ? W.TYPED : W.TYPED_CONV, hit = o.text.trim() === t.text;
      if (o.text.trim()) { Object.assign(o, { step: 'draft', title: hit ? t.title || t.nm : o.text.trim(), why: hit ? t.now || t.why : '' }); go(); }
    },
    // A conversation is made only with a title and a description. Its seal sets into its place, and it opens. One
    // begun from an unattached design is tied to it.
    start: () => {
      const o = S.fresh;
      if (!(o.title.trim() && o.why.trim())) return;
      const id = 'n' + ++S.made;
      S.ed.convos.push({ id, code: sealOf(o), label: o.title.trim(), title: o.title.trim(), state: 'working', host: 'ultraviolet', at: o.from ? F.freeSeal(S.m, o.at) : o.at, now: o.why.trim(), inv: true });
      S.talks[id] = o.text ? [{ k: 'you', text: o.text, inv: true }] : [];
      if (o.from) S.ed.conv[o.from] = id;
      Object.assign(S, { dirty: true, fresh: blank(null), fx: () => appear(id) });
      nav('conv:' + id);
    },
    // A design is asked of the nearest conversation only with a title and a description. Its plate is set where he
    // chose, tied to that conversation, and can be taken back.
    lay: () => {
      const o = S.fresh, near = nearSeal(S.m, o.at);
      if (!(o.title.trim() && o.why.trim())) return;
      const id = 'd' + ++S.made, path = `${V.H}/at:${id}`;
      S.ed.designs.push({ id, conv: near.id, nm: o.title.trim(), why: o.why.trim(), sig: o.title.trim() === W.TYPED.nm ? W.TYPED.sig : A.sigilFor(o.title), at: o.at, inv: true });
      did(`“${o.title.trim()}” created.`, path, () => { S.ed.designs = S.ed.designs.filter(d => d.id !== id); });
      Object.assign(S, { dirty: true, fresh: blank(null), fx: () => tieFx(id) });
      nav(path);
    },
    // An unattached design: a conversation for it is made the same way, set above it, already drafted.
    pluck: id => { const d = S.m.designs.find(x => x.id === id); S.fresh = { ...blank(F.add(d.at, [1, -3])), step: 'draft', title: d.nm, why: `A conversation to turn “${d.nm}” into contracts.`, from: id }; nav(`${V.H}/new`); },
    again: () => { S.again = true; go(); },
    // The piece whose sheet is open has been panned out of view: the field goes back to it.
    aim: id => { const was = S.cam; setCam(frame(F.kin(S.m, id), id), 520); trail(520, was, sheets.main.top); },
    // A stalled part is handed to the planner: it moves at once, and one ring runs out from it.
    hand: id => { S.ed.beats[id] = 'planner'; Object.assign(S, { dirty: true, fx: () => beat(id) }); go(); },
    looked: () => { S.ed.looked = true; S.dirty = true; nav(V.H); },
    // On a part's card: the list of its design's parts folds open, and shut.
    parts: () => { S.parts = !S.parts; go(); },
    // In a conversation. A tool line or a run opens and folds; a long result shows all of itself. Mark seen takes
    // the rule over what is new away. An option of a question the conversation asked is said as his turn.
    unfold: at => { const cid = S.route.cid, key = `${cid}:${at}`, it = at.split('.').reduce((x, i, n) => (n ? x.calls[i] : (S.talks[cid] || W.TRANSCRIPT[cid])[i]), null); S.unfold[key] = !(key in S.unfold ? S.unfold[key] : it.open); go(); },
    showall: at => { const key = `${S.route.cid}:${at}`; S.showall[key] = !S.showall[key]; go(); },
    seen: () => { S.seen.add(S.route.cid); nav(here()); },
    reply: n => { const cid = S.route.cid, said = S.talks[cid] || W.TRANSCRIPT[cid], ask = said.find(x => x.k === 'ask'); S.talks[cid] = [...said.filter(x => x !== ask), { k: 'you', text: ask.options[n][0] }]; go(); },
    // A reading arrives from each machine: every meter on the glass moves to it, and the row at a conversation's
    // head gains or loses the chip for one that has gone red.
    tick: () => {
      V.tick();
      const red = S.route.base === 'conv' && convl.querySelector('.alerts');
      if (red) red.innerHTML = V.alerts(S.m, S.route.cid);
      for (const e of phone.querySelectorAll('[data-meter]')) {
        const [host, i] = e.dataset.meter.split(':'), r = V.readings(host)[i], line = e.querySelector('polyline');
        e.classList.toggle('l-warn', r.level === ' l-warn'); e.classList.toggle('l-crit', r.level === ' l-crit');
        e.querySelector('s').style.width = r.v + '%'; e.querySelector('b > span').textContent = r.num;
        if (line) line.setAttribute('points', r.pts);
      }
    },
    // A cluster's name and tint are his to change. What he gives is kept with every unit then in it; taking his
    // name away again leaves it to Haiku.
    rename: (key, name) => { for (const id of S.m.clusters.find(c => c.has.has(key)).ids) S.ed.names[id] = { ...S.ed.names[id], name }; S.dirty = true; go(); },
    haiku: key => { for (const id of S.m.clusters.find(c => c.has.has(key)).ids) delete S.ed.names[id].name; S.dirty = true; go(); },
    tint: (key, i) => { for (const id of S.m.clusters.find(c => c.has.has(key)).ids) S.ed.names[id] = { ...S.ed.names[id], hue: W.CLUSTER_HUES[i] }; S.dirty = true; go(); },
    // Adding a piece to a cluster is moving it there: it is offered the clear place at the cluster's rim where it
    // joins that cluster and no other (the desk's rule), and he puts it there or taps another. A conversation
    // brings its designs.
    into: (key, id) => {
      const m = S.m, cl = m.clusters.find(c => c.has.has(key)), c = m.convos.find(x => x.id === id);
      S.place = { id, to: F.join(m, cl, c ? [c, ...m.designs.filter(d => d.conv === id)] : [m.designs.find(d => d.id === id)]), into: key };
      // the field shows the cluster, what would move, and the place offered, together
      S.fx = () => setCam(fit([...F.extent(m, new Set([...cl.has, ...Object.keys(S.place.to)])), ...Object.values(S.place.to).flatMap(at => { const [x, y] = F.px(at); return [[x - 96, y - 122], [x + 96, y + 108]]; })], room(), 1, 14), 520);
      nav(`${V.H}/move:${id}`);
    },
    // Reorganize: a row's switch takes a suggestion or leaves it out; a press on the row looks at it; Accept
    // carries out the rows left on, and only those. It can be undone whole.
    pick2: id => { if (!S.off.delete(id)) S.off.add(id); go(); },
    look: id => { S.look = id; go(); },
    reorganize: () => {
      const before = { ...S.ed.at }, was = places(), names = S.sug.filter(p => !S.off.has(p.id)).map(p => p.name);
      Object.assign(S.ed.at, S.plan.at);
      Object.assign(S, { dirty: true, off: new Set(), look: null, fx: () => slide(was) });
      did(`Gathered into ${names.join(' and ')}.`, V.H, () => { S.ed.at = before; });
      nav(V.H);
    },
    // ---- in the blueprints (the desk's actions). Each draws the card again where he is.
    bpsheet: id => { Object.assign(S.bp, { sheet: id, pin: null, note: null, fresh: null, x: null }); go(); },
    bplayer: k => { S.bp.layer = k; go(); },
    bpzoom: () => { S.bp.zoom = !S.bp.zoom; go(); },
    bplooks: () => { S.bp.looks = !S.bp.looks; go(); },
    bprev: n => { Object.assign(S.bp, { rev: +n, fresh: null }); go(); },
    bpat: i => { S.bp.at = +i; go(); },
    // A pin he picks takes what he says about it: a note opens under the sheet, and the window goes to the pin.
    bppin: n => { const on = S.bp.pin === +n; Object.assign(S.bp, { pin: on ? null : +n, note: on ? null : { pin: +n, text: '' } }); go(); },
    bpnote: () => { Object.assign(S.bp, { note: null, pin: null }); go(); },
    // What he said is sent. Before acceptance it is written into the contract as his words and its conversation
    // revises the drawing: the sheet's next revision stands, and the transcript gains his words and the new card.
    // After, the planner is told, naming the pin.
    bpsay: () => {
      const d = S.m.designs.find(x => x.id === S.bpOf), pin = B.of(d).pins.find(x => x.n === S.bp.pin), sh = B.of(d).sheets.find(x => x.id === pin.sheet), text = S.bp.note.text, was = { bp: { ...S.bp }, made: S.ed.bp.made, talk: S.talks[d.conv] };
      if (!F.ready({ designs: [d] }).length) { Object.assign(S.bp, { note: null, pin: null }); did(`Sent to the planner, about pin ${pin.n}.`, S.route.path, () => { S.bp = was.bp; }); return go(); }
      S.talks[d.conv] = [...(S.talks[d.conv] || W.TRANSCRIPT[d.conv] || []), { k: 'you', text, pin: `pin ${pin.n} · ${sh.nm}`, inv: true }, { k: 'reply', md: sh.revs[1], inv: true }, { k: 'art', design: d.id, sheet: sh.id, rev: 2 }];
      S.ed.bp.made = 2; Object.assign(S.bp, { note: null, pin: null, rev: 2, sheet: sh.id, fresh: sh.id, layer: 'now' });
      did('Sent. The drawing was revised.', S.route.path, () => { S.bp = was.bp; S.ed.bp.made = was.made; S.talks[d.conv] = was.talk; });
      go();
    },
    // A blueprint in a transcript opens its design's card at that sheet and revision.
    bpopen: (did, sheet, rev) => { S.bp = { ...bpFresh(), sheet, rev: +rev }; S.bpOf = did; S.ed.bp.made = Math.max(S.ed.bp.made, +rev); nav(`${here()}/card:${did}`); },
    // What he rules on a change outside the contract: the planner undoes it, or it becomes a blueprint of its own.
    bpstray: (k, what) => { const was = { bp: { ...S.bp }, strays: { ...S.ed.bp.strays } }; S.ed.bp.strays[k] = what; if (what === 'keep') Object.assign(S.bp, { sheet: k, fresh: k, x: null }); did(what === 'fix' ? 'Handed to the planner to put back.' : 'Kept. It’s a side-effect blueprint now.', S.route.path, () => { S.bp = was.bp; S.ed.bp.strays = was.strays; }); go(); },
    // The model's offer for a goal with nothing to show it is done: he takes it, or drops the goal.
    bpoffer: i => { const was = { bp: { ...S.bp }, ed: { ...S.ed.bp } }; Object.assign(S.ed.bp, { made: 2, dropped: !!+i }); Object.assign(S.bp, { rev: 2, sheet: 'paths', fresh: +i ? null : 'paths', x: null }); did(+i ? 'Goal dropped.' : 'Added to the scenario.', S.route.path, () => { S.bp = was.bp; Object.assign(S.ed.bp, was.ed); }); go(); },
    // A notification's body, a widget's row and the tile open the app on the same Ask or the same card: it grows
    // from where the thing he pressed was.
    openask: key => { sheets.main.top = shade.querySelector(`[data-do="openask:${key}"]`).getBoundingClientRect().top - G.y; nav(`${V.H}/ask:${key}`); },
    opencard: id => nav(`${V.H}/card:${id}`),
    openhome: () => nav(V.H),
    opensince: () => nav(`${V.H}/since:0`),
  };
  phone.addEventListener('pointerdown', () => { S.swiped = false; S.spent = false; }, true);
  // A touch outside a conversation's pulled-down head puts the head back, whether it goes on to be a tap or a scroll.
  // The touch is answered when it lands, so the click that may follow it belongs to nothing either.
  phone.addEventListener('pointerdown', e => { if (e.target.closest('.hveil')) { S.spent = true; nav(here()); } });
  phone.addEventListener('click', e => {
    const t = e.target.closest('[data-go], [data-do]');
    if (S.swiped || S.spent) return;
    if (!t) { if (e.target === scrim) nav(V.H); if (e.target === scrim2) nav(here()); return; }
    if (t.dataset.go) nav(t.dataset.go); else { const [name, ...args] = t.dataset.do.split(':'); DO[name](...args); }
  });
  phone.addEventListener('input', e => {
    // what he types is kept as he types it; the button that drafts, or makes the thing, is live only while there
    // is something to draft from, or both a title and a description
    // (what he says about a pin is kept as he types it, and can be sent once there is something to send)
    if (e.target.matches('.pnotebox textarea')) { S.bp.note.text = e.target.value; e.target.closest('.pnotebox').querySelector('.primary').disabled = !e.target.value.trim(); }
    const f = e.target.closest('.fresh');
    if (f) {
      const o = S.fresh;
      o[e.target.matches('.what') ? 'text' : e.target.matches('.title') ? 'title' : 'why'] = e.target.value;
      f.querySelector('.make').classList.toggle('off', !(o.step ? o.title.trim() && o.why.trim() : o.text.trim()));
    }
    if (e.target.matches('.inp.name') && e.target.value.trim()) DO.rename(S.route.arg.split(':')[0], e.target.value);
    if (e.target.matches('.find .inp')) { history.replaceState(null, '', '#' + V.H + '/find' + (e.target.value ? ':' + encodeURIComponent(e.target.value) : '')); go(); }
  });
  phone.addEventListener('keydown', e => {
    if (e.key !== 'Enter') return;
    if (e.target.matches('.find .inp')) { const best = [...phone.querySelectorAll('.find a.fr')].pop(); if (best) nav(best.dataset.go); }
    if (e.target.matches('.fresh .what, .fresh .title')) (!S.fresh.step ? DO.draft : S.route.over === 'design' ? DO.lay : DO.start)();
  });
  window.addEventListener('hashchange', go);
  window.addEventListener('resize', go);
  // a face of type first needed by what was just drawn arrives after it: everything measured is measured again
  document.fonts.addEventListener('loadingdone', go);
  // The page is live: readings arrive, and a conversation that is working shows it. ?still holds it, for a picture;
  // with reduced motion readings still arrive, and nothing turns or breathes.
  if (!location.search.includes('still')) { phone.classList.add('live'); setInterval(DO.tick, 2600); }
  document.fonts.ready.then(go);
})();
