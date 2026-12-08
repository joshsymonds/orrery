// Round 11, concept "alchemy": routes, panels, gestures, keys and motion. Routes are the hash:
//   #field   and any of these joined by +:   epic:<part> or design:<id> (open at the left)   conv:<id> (open at
//   the right)   new:<q>,<r> (a place pressed)   bp:key=value,… (a place in the open design's blueprints)
//   #needs  #accept  #land  #many  #tarnish  #scale   (scenes; what is opened inside one follows a slash)
//   #mid  #pour  #done  #hmid  #measure  #scenario  #sealed   (moments of one design's blueprints filling)
// Three layouts: the field; one pane beside the field; and work, a piece with the conversation that steers it and
// no field. A piece and a conversation are never open together unless that conversation steers the piece.
// Keys: ? opens help for what is on screen; 1 to 0 jump between scenes; Esc closes what was opened last; / finds;
// Space flies to the next part being built; l folds and unfolds Building now; a code's first letters fly to it; Alt,
// h and $ are held for detail, machines and spend; Ctrl+Z undoes.
// This file draws the desk only: the phone is its own view, in ../alchemy-mobile/.
(() => {
  // sigils.js sets A, world.js sets W, field.js sets F, view.js sets V and panels.js sets P; index.html loads them first.
  const { A, W, F, V, P, B } = window;
  const app = document.getElementById('app');
  const SPRING = 'cubic-bezier(.3,1.5,.5,1)', GOLD = '#d6ba74';
  const REPLAY = { accept: ['accounts-round9', `a replay · round 9 as proposed on ${W.ACCEPT.when} · 4 contracts, accepted 82 seconds after the link`], land: ['hosts-push', ''], tarnish: ['host-capacity', 'what a failed live check would look like · invented'],
    many: [W.STAGE.id, 'a replay · the contract stage on Nov 23, after v0.86.176 · 12 contracts in start order'],
    ...Object.fromEntries(Object.entries(W.MOMENTS).map(([k, mo]) => [k, [mo.design, mo.say]])) };
  const blank = () => ({ at: {}, conv: {}, convos: [], designs: [], cname: {}, titles: {}, answered: {}, accepted: false, beats: {}, need: false, batch: [], landed: [], bp: { made: 1, dropped: false, strays: {} } });
  // What he has done in this sitting (ed), and what is open over the field just now.
  const S = { ed: blank(), talks: {}, pop: null, made: 0, undo: [], list: 'now', unfold: {}, showall: {}, draft: {}, split: 0.6 };
  // Where he is in the open design's blueprints: whether one track is opened, the sheet, the column of its time
  // axis he is looking at ('today', 'p:<epic>' for a landing, 'now', 'f:<layer>' for the plan, 'goal' (none: where the work has
  // reached, or the goal on a proposal), the revision he is
  // looking at, a pin he has picked with what he is writing on it, and a capture he has scrubbed back to. What he
  // has done to them is in ed.bp, so Undo puts it back: how many revisions his words have made, a goal he
  // dropped, and what he ruled on a change outside the contract.
  const bpFresh = () => ({ sheet: null, rev: 1, pin: null, note: null, at: null, fresh: null, zoom: false, looks: false, checking: false, pic: false, open: false, full: false, talk: false, con: false, ban: false, pan: null, unfold: [] });
  S.bp = bpFresh();
  const G = {};
  const el = html => { const t = document.createElement('template'); t.innerHTML = html.trim(); return t.content.firstElementChild; };
  // Motion is absent on request: with reduced motion every change is a cut.
  const anim = (node, frames, o) => node.animate(frames, { fill: 'backwards', easing: V.EASE, ...o, duration: V.calm ? 1 : o.duration, delay: V.calm ? 0 : o.delay || 0 });

  app.innerHTML = A.defs() + '<div class="stage"></div><svg class="trails"></svg><aside class="left"></aside><aside class="right"></aside><div class="divider" role="separator" aria-orientation="vertical" aria-label="The divider between the piece and its conversation" tabindex="0" title="Drag to give either side more room. Double-click for 60 / 40."></div><div class="over"></div>';
  const [stage, trails, left, right, divider, over] = ['.stage', '.trails', '.left', '.right', '.divider', '.over'].map(s => app.querySelector(s));
  V.init(stage, F.tile());
  const piece = (id, kind) => stage.querySelector(`.pc[data-id="${id}"]${kind ? `[data-kind="${kind}"]` : ':not(.knot)'}`);
  const nameOf = id => stage.querySelector(`.nm[data-lk="${id}"]`);
  const codeOf = c => A.code(c.code);

  // ------------------------------------------------------------------ the field
  const kin = (m, id) => {
    if (m.convos.some(c => c.id === id)) return new Set(F.lineage(m, id));
    const hit = F.partOf(m, id), d = hit ? hit.d : m.designs.find(x => x.id === id);
    return new Set(d ? [id, d.id, d.conv, ...d.parts.map(p => p.id)] : [id]);
  };
  // Everything connected to a piece: its conversation, every design that conversation steers, and their parts.
  // A design with no conversation is itself and its parts.
  const line = (m, id) => { const hit = F.partOf(m, id), d = hit ? hit.d : m.designs.find(x => x.id === id), cid = d ? d.conv : id; return m.convos.some(c => c.id === cid) ? new Set(F.lineage(m, cid)) : kin(m, id); };
  // Stands the model on the plate: what is open rises, what is lit stays bright, the rest steps back.
  function drawWorld(m, o = {}) {
    V.mount(F.items(m, { up: S.up, ...o }), o.marks, o.ms || 0);
    stage.classList.toggle('aiming', !!o.aiming); // a design held over a seal is seen through, so the seal and its ring show
    light();
  }
  function light() {
    const { lit, sel } = S;
    stage.classList.toggle('focus', !!lit);
    for (const e of stage.querySelectorAll('[data-lk]')) e.classList.toggle('lit', !!lit && e.dataset.lk !== '' && e.dataset.lk.split(' ').every(i => lit.has(i)));
    for (const e of stage.querySelectorAll('.pc')) e.classList.toggle('sel', e.dataset.id === sel && e.dataset.kind !== 'knot');
    // an open part shows its design as its parent: the plate is ringed, and the rods from it down to the part are a channel
    const up = S.parent || { rods: new Set() };
    for (const e of stage.querySelectorAll('.pc.des')) e.classList.toggle('par', e.dataset.id === up.id);
    for (const e of stage.querySelectorAll('.rod')) e.classList.toggle('path', up.rods.has(e.dataset.rod));
  }
  // Hovering a piece or a row lights it, its lineage and its row. ids: what to light, or null.
  // one: a single part the pointer is on by its row in a pane or a card, which the field picks out among the rest.
  function heat(ids, one) {
    stage.classList.toggle('hotting', !!ids);
    for (const e of stage.querySelectorAll('.pc.eye, .pc[data-kind="part"]')) e.classList.toggle('eye', !!one && e.dataset.id === one);
    for (const e of app.querySelectorAll('[data-lk]')) e.classList.toggle('hot', !!ids && e.dataset.lk !== '' && e.dataset.lk.split(' ').every(i => ids.has(i)));
    for (const e of app.querySelectorAll('[data-row]')) e.classList.toggle('hot', !!ids && ids.has(e.dataset.row));
  }
  // Every code that is live, or whose conversation's history still exists. None of these is given again.
  const usedCodes = m => new Set([...m.convos, ...W.ENDED].map(c => c.code.split('@')[0]));
  // The seal a new conversation would take: the symbol and colour he picked, or the next free ones.
  const sealOf = (m, o) => (o.sym || A.nextCode(usedCodes(m))) + (o.hue === null ? '' : '@' + o.hue);
  // A place on empty field is pressed. The nearest conversation is the one a design would be asked of.
  const popAt = (at, more) => {
    const [x, y] = F.px(at), near = [...S.m.convos].sort((a, b) => Math.hypot(F.px(a.at)[0] - x, F.px(a.at)[1] - y) - Math.hypot(F.px(b.at)[0] - x, F.px(b.at)[1] - y))[0];
    S.pop = { cid: near.id, mode: null, step: 'ask', text: '', title: '', desc: '', sym: null, hue: null, about: null, ...more };
  };
  const cells = (list, cls = '') => list.map(c => { const [x, y] = F.px(c); return `<path class="ghostcell ${cls}" d="${F.hex(x, y, F.R - 1.2)}"/>`; }).join('');
  const plateCells = at => F.LUGS.map(n => F.add(at, n));
  const ring = (c, cls, r = 34) => { const [x, y] = F.px(c.at); return `<circle class="dropring ${cls}" style="--h:${codeOf(c).hue}" cx="${x}" cy="${y}" r="${r}"/>`; };

  // ------------------------------------------------------------------ what he has done, and undoing it
  // Every change to the field is remembered first, says what it did, and can be undone.
  const remember = () => S.undo.push(JSON.stringify({ ed: S.ed, talks: S.talks }));
  function commit(text, change, fx) {
    remember();
    change();
    Object.assign(S, { dirty: true, toast: text, fx, menu: null, confirm: null, cmenu: null });
    go();
  }
  function undo() {
    if (!S.undo.length) return;
    const back = JSON.parse(S.undo.pop());
    if (back.reorg && S.reorg) S.reorg.done = S.reorg.done.filter(id => id !== back.reorg);
    Object.assign(S, { ed: back.ed, talks: back.talks, dirty: true, toast: null, menu: null, confirm: null, cmenu: null });
    if (back.hash) location.hash = back.hash; else go();
  }

  // ------------------------------------------------------------------ routes
  // The left side and the right side are opened and closed apart: a part or a design at the left, a conversation
  // at the right, joined by +. A scene keeps its name in front of what is opened inside it: #many/epic:<part>.
  // #needs is the everyday field with the one thing that needs him standing in it.
  // A field is one project directory's. Orrery's has plain addresses; another project's are under p:<project>/,
  // as in #p:commonframe/field. A scene is in its own project's field whether or not the address says so.
  function parse() {
    const whole = location.hash.slice(1) || 'field', named = whole.startsWith('p:') ? whole.slice(2).split('/')[0] : '';
    const raw = named ? whole.slice(named.length + 3) || 'field' : whole, [pre, path] = raw.includes('/') ? raw.split('/') : [null, raw], segs = path.split('+').map(x => (x.includes(':') ? [x.slice(0, x.indexOf(':')), x.slice(x.indexOf(':') + 1)] : [x])), scene = pre || (segs[0][0] in REPLAY || ['scale', 'needs'].includes(segs[0][0]) ? segs[0][0] : '');
    const r = { path: whole, scene, need: scene === 'needs', variant: scene && scene !== 'needs' ? scene : 'now', project: (W.MOMENTS[scene] || {}).project || (named in W.FIELDS ? named : 'orrery') };
    for (const [v, a] of segs) { if (v === 'conv') r.cid = a; if (v === 'epic') r.pid = a; if (v === 'design') r.did = a; if (v === 'new') r.pop = a.split(',').map(Number); if (v === 'bp') r.bp = Object.fromEntries(a.split(',').map(kv => kv.split('='))); }
    r.view = r.pid ? 'epic' : r.did ? 'design' : r.cid ? 'conv' : 'field';
    return r;
  }
  // In work there is no field beside the piece, and the field is not put away either: it is the picture in the
  // piece's title block. The stage itself is seated there, inside that small box, with its camera on the design,
  // so what the picture shows is the field as it is now, drawn by the field's own code, and it goes wherever its
  // box goes. A press on it is a press on the block's button round it, which goes back to the field. Before a
  // pane is drawn again the stage is taken back out, so it is never thrown away with the pane that held it.
  const unseat = () => { if (stage.parentElement !== app) app.insertBefore(stage, trails); stage.classList.remove('crop'); };
  function seat(work) {
    const box = work && left.querySelector('.pane.work:not(.out) .fcv');
    if (!box) { unseat(); return null; }
    if (stage.parentElement !== box) box.append(stage);
    stage.classList.add('crop');
    return { w: box.clientWidth, h: box.clientHeight };
  }
  // Its camera: on the design, its parts and its seal, all of them where they fit at a size that can be told;
  // where they do not (a design of many parts), on the plate, with as much round it as that size shows.
  const cropCam = (m, d, { w, h }) => {
    const c = m.convos.find(k => k.id === d.conv), pts = [[d.at, 64], ...(F.stateOf(d) === 'gold' ? [] : d.parts.map(p => [F.add(d.at, p.rel), 34])), ...(c ? [[c.at, 34]] : [])].map(([q, r]) => [F.px(q), r]);
    const x0 = Math.min(...pts.map(([q, r]) => q[0] - r)), x1 = Math.max(...pts.map(([q, r]) => q[0] + r)), y0 = Math.min(...pts.map(([q, r]) => q[1] - r)), y1 = Math.max(...pts.map(([q, r]) => q[1] + r)), s = Math.min((w - 44) / (x1 - x0), (h - 40) / (y1 - y0), 0.5), P = F.px(d.at); // with room round them: from far off pieces are drawn larger than the field they stand on
    return s >= 0.24 ? { s, fx: (x0 + x1) / 2, fy: (y0 + y1) / 2, cx: w / 2, cy: h / 2 } : { s: 0.24, fx: P[0] + w * 0.9, fy: P[1], cx: w / 2, cy: h / 2 };
  };
  // Places a pane in its side, beside the one it replaces; go() then starts every motion at once.
  function place(host, html, key, width) {
    for (const gone of host.querySelectorAll(':scope > .out')) gone.remove();
    const old = host.firstElementChild;
    if ((old ? old.dataset.key : '') === key) {
      if (!old) return {};
      const neo = el(html), roll = n => n.querySelector('.bov') || n, top = roll(old).scrollTop; // a design's pane scrolls in its slate
      neo.dataset.key = key; neo.style.width = width + 'px';
      old.replaceWith(neo); roll(neo).scrollTop = top;
      return {};
    }
    const neo = html ? el(html) : null;
    if (neo) { neo.dataset.key = key; neo.style.width = width + 'px'; host.append(neo); }
    return { neo, old };
  }
  // folding: the pane is unfolding from its plate, or folding back into it, and is seen whole while it does
  function enter({ neo, old }, from, folding) {
    if (neo && !folding) anim(neo, [{ opacity: 0, transform: `translateX(${from}px)` }, { opacity: 1, transform: 'none' }], { duration: 360, delay: 160 });
    if (old) { old.classList.add('out'); anim(old, folding ? [{ opacity: 1 }, { opacity: 1, offset: 0.75 }, { opacity: 0 }] : [{ opacity: 1 }, { opacity: 0 }], { duration: folding ? UNFOLD : 200, fill: 'forwards', ...(folding ? { easing: 'linear' } : {}) }).finished.then(() => old.remove()); }
  }
  // A design's pane is its plate, unfolded. Opening beside the field, the pane grows out of the plate where the
  // plate stands: from the plate's place and size, cut to the plate's hexagon, to the pane's own place, size and
  // square corners. Closing, it folds back into the plate the same way. The beam stays on the pane's edge all the
  // while (joined() reads the edge as it moves). With reduced motion both are a cut.
  const UNFOLD = 560, HEX = 'polygon(50% 0%, 100% 25%, 100% 75%, 50% 100%, 0% 75%, 0% 25%)', SHEET = 'polygon(50% 0%, 100% 0%, 100% 100%, 50% 100%, 0% 100%, 0% 0%)';
  function unfold(plate, opening) {
    const L = { left: left.offsetLeft, top: left.offsetTop, width: left.offsetWidth, height: left.offsetHeight }, side = Math.max(plate.width, plate.height), x = plate.left + plate.width / 2 - side / 2, y = plate.top + plate.height / 2 - side / 2; // where the side lies, whatever is moving it
    const folded = { transformOrigin: '0 0', transform: `translate(${x - L.left}px, ${y - L.top}px) scale(${side / L.width}, ${side / L.height})`, clipPath: HEX }, open = { transformOrigin: '0 0', transform: 'none', clipPath: SHEET };
    S.unfolding = true;
    anim(left, opening ? [folded, open] : [open, folded], { duration: UNFOLD, easing: 'cubic-bezier(.5, 0, .2, 1)' }).finished.then(() => { S.unfolding = false; retrail(); }, () => { S.unfolding = false; });
  }
  // An epic opens in place and folds back: its node grows from the box it had into the one it has now. `was` is
  // that box before the pane was drawn again.
  const nodeBox = pid => { const n = pid && left.querySelector(`.pane.work:not(.out) .bn[data-pid="${pid}"]`); return n ? n.getBoundingClientRect() : null; };
  function grow(pid, was) {
    const n = pid && left.querySelector(`.pane.work:not(.out) .bn[data-pid="${pid}"]`), b = n && n.getBoundingClientRect();
    if (n && was) anim(n, [{ transformOrigin: '0 0', transform: `translate(${was.left - b.left}px, ${was.top - b.top}px) scale(${was.width / b.width}, ${was.height / b.height})` }, { transformOrigin: '0 0', transform: 'none' }], { duration: 380 });
  }
  // The slate takes the whole window, or gives it back: each column of the graph and each cell of a track moves
  // and widens from the place it had to the one it has now, as the pane does. What had no place before (a group
  // that is open now, or folded now) fades in, and so do the arrows, once the nodes they join have arrived.
  const slateCells = () => [...left.querySelectorAll('.pane.work:not(.out) .bov [data-col]')].map(n => [`${(n.closest('.btr') || { dataset: {} }).dataset.sheet || ''}|${n.dataset.col}`, n]);
  const cellBoxes = () => new Map(slateCells().map(([k, n]) => [k, n.getBoundingClientRect()]));
  function spread(was) {
    for (const [k, n] of slateCells()) {
      const a = was.get(k), b = n.getBoundingClientRect();
      if (a && a.width) anim(n, [{ transformOrigin: '0 0', transform: `translate(${a.left - b.left}px, ${a.top - b.top}px) scaleX(${a.width / b.width})` }, { transformOrigin: '0 0', transform: 'none' }], { duration: 460 });
      else anim(n, [{ opacity: 0 }, { opacity: 1 }], { duration: 240, delay: 220 });
    }
    for (const w of left.querySelectorAll('.pane.work:not(.out) .bwires')) anim(w, [{ opacity: 0 }, { opacity: 1 }], { duration: 200, delay: 320 });
  }
  // A piece's emblem travels between the plate and the head of its pane, so the eye follows what was opened.
  function fly(html, from, to) {
    const ghost = el(`<div class="fly" style="left:${to.left}px;top:${to.top}px;width:${to.width}px;height:${to.height}px">${html}</div>`);
    over.append(ghost);
    anim(ghost, [{ transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width})`, opacity: 0.9 }, { transform: 'none', opacity: 1 }], { duration: 520 }).finished.then(() => ghost.remove());
  }
  // Going somewhere changes one side and leaves the other: epic: and design: open at the left, conv: at the right,
  // new: presses a place; left and right close a side, field closes both, and here drops only a pressed place.
  const hashOf = o => { const segs = [o.pid ? 'epic:' + o.pid : o.did ? 'design:' + o.did : '', o.cid ? 'conv:' + o.cid : '', o.pop ? 'new:' + o.pop.join(',') : ''].filter(Boolean).join('+'), sc = S.route.scene, pr = S.route.project, rest = sc ? (segs ? `${sc}/${segs}` : sc) : segs || 'field'; return pr === 'orrery' ? rest : `p:${pr}/${rest}`; };
  const nav = path => {
    const r = S.route, [v, a] = path.split(':'), o = { pid: r.pid, did: r.did, cid: r.cid };
    if (v === 'field') Object.assign(o, { pid: null, did: null, cid: null });
    if (v === 'epic') Object.assign(o, { pid: a, did: null });
    if (v === 'design' || v === 'left') Object.assign(o, { pid: null, did: v === 'design' ? a : null });
    if (v === 'conv' || v === 'right') o.cid = v === 'conv' ? a : null;
    if (v === 'new') o.pop = a.split(',').map(Number);
    // A piece and a conversation are open together only when that conversation steers the piece. Opening a piece
    // the open conversation does not steer brings the piece's own conversation with it, or none if it has none;
    // opening a conversation that does not steer the open piece closes the piece. Either way a line says what
    // closed, and Undo opens it again.
    const d = designOf(S.m, o), was = designOf(S.m, r);
    let closed = '';
    if (d && o.cid && d.conv !== o.cid) {
      if (v === 'conv') { closed = r.pid ? F.partOf(S.m, r.pid).p.nm : was.nm; o.pid = o.did = null; }
      else { closed = S.m.convos.find(c => c.id === o.cid).title; o.cid = d.conv || null; }
    }
    if (closed) { S.undo.push(JSON.stringify({ ed: S.ed, talks: S.talks, hash: location.hash.slice(1) || 'field' })); S.toast = `Closed: ${closed}`; }
    location.hash = hashOf(o);
  };
  // The design a route's left side belongs to: the one opened, or the one whose part is.
  const designOf = (m, o) => (o.pid ? (F.partOf(m, o.pid) || {}).d : o.did ? m.designs.find(x => x.id === o.did) : null) || null;
  const kindOf = id => (S.m.convos.some(c => c.id === id) ? 'seal' : S.m.designs.some(d => d.id === id) ? 'design' : 'part');

  function go() {
    const r = parse(), prev = S.route || {}, first = !S.route;
    Object.assign(G, { w: innerWidth, h: innerHeight });
    app.className = `app v-${r.view}${r.variant in REPLAY ? ' replay' : ''}${S.detail ? ' detail' : ''}${S.lens ? ' lens-' + S.lens : ''}${app.dataset.live ? ' live' : ''}${S.bp.pic ? ' pic' : ''}`;
    const onSlate = !!(document.activeElement && document.activeElement.closest('.left .bov')); // the timeline has the focus, and keeps it when it is drawn again
    if (G.w < 760) { over.innerHTML = '<div class="narrow card"><b>The phone has its own view.</b><p>It is drawn in <a href="../alchemy-mobile/">alchemy-mobile</a>. This page is the desk.</p></div>'; return; }
    const jump = first || r.scene !== prev.scene || r.project !== prev.project, was = S.dirty && !jump && clustersNow();
    S.ed.need = r.need;
    // a view of the whole field stays a view of the whole field when a piece is added or moved
    const all = S.dirty && !jump && S.fieldCam && (w => Math.abs(w.s - S.fieldCam.s) < 1e-4 && Math.abs(w.fx - S.fieldCam.fx) < 0.5 && Math.abs(w.fy - S.fieldCam.fy) < 0.5)(V.fit(F.extent(S.m), S.rc, 1, 20));
    if (!first && r.project !== prev.project) S.fieldCam = null; // each project's field is seen whole when he arrives
    if (jump || S.dirty) S.m = F.build(r.variant, S.ed, r.project);
    if (all) S.fieldCam = null;
    const m = S.m;
    // something that was open is no longer there (its making was undone): that side closes
    const there = { pid: r.pid && F.partOf(m, r.pid) ? r.pid : null, did: r.did && m.designs.some(d => d.id === r.did) ? r.did : null, cid: r.cid && m.convos.some(c => c.id === r.cid) ? r.cid : null };
    if (['pid', 'did', 'cid'].some(k => (r[k] || null) !== there[k])) { Object.assign(S, { route: r, variant: r.variant, dirty: true }); location.hash = hashOf(there); return; }
    // a link to a pair that does not match opens the piece with its own conversation
    const pd = designOf(m, r);
    if (pd && r.cid && pd.conv !== r.cid) { Object.assign(S, { route: r, variant: r.variant, dirty: true }); location.hash = hashOf({ pid: r.pid, did: r.did, cid: pd.conv || null }); return; }
    if (r.pop && !S.pop) popAt(r.pop);
    if (!r.cid || (S.about && S.about.cid !== r.cid)) S.about = null; // what he asked about goes with the conversation he asked
    if (r.cid !== prev.cid) S.headFold = false; // a conversation opens with its whole header
    const ldid = r.did || (r.pid && F.partOf(m, r.pid).d.id) || null;
    if (!jump && ldid === S.bpOf && (r.pid || null) !== (prev.pid || null)) { S.bp.pan = null; if (r.pid) S.bp.at = null; } // an epic opened or folded: the road finds it again
    if (jump || ldid !== S.bpOf) { S.bp = { ...bpFresh(), ...(r.bp ? { ...r.bp, rev: +(r.bp.rev || 1), pin: r.bp.pin ? +r.bp.pin : null, open: !!(r.bp.sheet || r.bp.open || r.bp.note || r.bp.pin), at: r.bp.at || null, unfold: r.bp.unfold ? r.bp.unfold.split('|') : [], note: r.bp.note ? { pin: +r.bp.note, text: r.bp.text ? decodeURIComponent(r.bp.text) : '' } : null } : {}) }; S.ed.bp.made = Math.max(S.ed.bp.made, S.bp.rev); S.bpOf = ldid; }
    if (prev.path !== r.path) Object.assign(S, { retitle: null, help: false, headMore: false, projects: false, peek: null, card: null, since: S.keep === 'since', find: null, menu: null, confirm: null, cmenu: null, reorg: S.keep === 'reorg' ? { done: [] } : null, hud: null, keep: null });
    Object.assign(S, { variant: r.variant, dirty: false, route: r });
    const conv = r.cid && m.convos.find(c => c.id === r.cid), lopen = !!(r.pid || r.did), open = lopen || !!conv, focus = REPLAY[r.variant];

    // what is lit, what is up, what is selected
    const mine = lopen ? kin(m, r.pid || r.did) : conv ? new Set(F.lineage(m, r.cid)) : null;
    // what is open lights everything connected to it; the rest recedes
    S.lit = mine ? new Set([...(lopen ? line(m, r.pid || r.did) : []), ...(conv ? F.lineage(m, r.cid) : [])]) : (S.since ? new Set(m.since.events.flatMap(e => [...kin(m, e.id)])) : focus ? kin(m, focus[0]) : null);
    S.up = mine || (r.variant === 'many' ? S.lit : new Set());
    S.sel = r.pid || r.did || null;
    const hit = r.pid && F.partOf(m, r.pid), ld = hit ? hit.d : r.did && m.designs.find(d => d.id === r.did);
    const chain = q => (q ? [q.id, ...chain(q.ups[0])] : []);
    S.parent = hit ? { id: ld.id, rods: new Set(chain(hit.p)) } : null;

    // Three layouts. The field. One pane and the field: a design, a part or a conversation in two thirds of the
    // window, the field in the other third. Work: a piece at the left and the conversation that steers it at the
    // right, with a divider he can drag between them, and no field. There is no bar: panes run the window's height.
    // And the design with the whole window, when he asks for it: the same pane, as wide as the window, with no
    // field. Its conversation is then not a pane: it is a panel that opens over the slate's right edge and closes
    // to a chip, and the slate keeps its place under it.
    const pair = lopen && !!conv, full = lopen && !!S.bp.full && ld.parts.length > 0, work = pair || full, third = Math.round(G.w / 3), wide = G.w - third;
    const afloat = full && S.bp.talk && ld.conv ? m.convos.find(c => c.id === ld.conv) : null, tconv = full ? afloat : conv, tcid = tconv ? tconv.id : null; // the conversation that is drawn at the right
    const lpx = full ? G.w : pair ? Math.round(G.w * S.split) : lopen ? wide : S.reorg ? 348 : 0, rw = full ? (afloat ? Math.min(480, Math.round(G.w * 0.36)) : 0) : pair ? G.w - lpx : conv ? wide : 0;
    // The project card stands at the field's top left. With no pane open, what is being built folds out under it
    // as he left it, and the field keeps clear of it; beside a pane it is folded unless he opens it.
    const list = lpx || rw ? S.peek || 'off' : S.list, CARD = 340, lw = lpx || (list === 'off' ? 0 : CARD);
    // the blueprints are drawn to the pane's width, at the moment he stepped to. With none, a design stands where
    // its work has reached; and one nothing has been built of yet stands at its goal, with every part's share drawn
    // as a plan.
    const bd = lopen && B.of(ld) ? ld : null, bconv = bd && bd.conv && m.convos.find(c => c.id === bd.conv), offer = bd && bd.parts.some(q => q.st === 'mould');
    const forming = offer || S.ed.accepted, bp = lopen ? { ...S.bp, ...S.ed.bp, w: lpx - (pair && !full ? 26 : 22), W: G.w, H: G.h, here: bd ? B.hereOf(bd) : {}, rev: forming ? Math.min(S.bp.rev, S.ed.bp.made) : 9, made: forming ? S.ed.bp.made : 9, note: bd && S.bp.note && { ...S.bp.note, to: offer && bconv ? codeOf(bconv).name : 'the planner' } } : S.bp;
    const design = more => P.work(m, { pid: r.pid, did: r.did, lay: full ? 'full' : pair ? 'work' : 'field', from: full && (pair ? codeOf(conv).name : 'the field'), talk: !!afloat, slim: lpx < 1180, lens: S.lens, corner: S.bp.corner }, S.retitle, conv && r.cid, { ...bp, ...more });
    const lhtml = lopen ? design() : S.reorg ? P.reorg(m, pending()) : '';
    const typing = document.activeElement && document.activeElement.matches('.composer input');
    const rhtml = tconv ? P.talk(m, tcid, { about: S.about && S.about.id, turns: S.talks[tcid], pin: S.about && S.about.pin && bd && B.pinNo(bd, S.about.pin, bp.rev), edit: S.retitle, narrow: work && rw < 620, left: ld && ld.id, fold: S.headFold, more: S.headMore, open: S.unfold, all: S.showall, draft: S.draft[tcid] }) : '';
    // what was said keeps its place when its pane is drawn again, and a conversation just opened is at its newest
    const said = right.querySelector('.pane:not(.out) .turns'), saidAt = said && said.scrollTop;
    // The left pane is one design's. An epic of it opens in place, in the graph, and folds back there.
    const turned = !jump && ld && prev.ld === ld.id && (prev.pid || null) !== (r.pid || null), boxes = turned && [nodeBox(r.pid), nodeBox(prev.pid)];
    const wider = !jump && ld && prev.ld === ld.id && !!prev.full !== full && cellBoxes();
    unseat();
    const lp = place(left, lhtml, ld ? 'work:' + ld.id : S.reorg ? 'reorg' : '', lpx);
    const rp = place(right, rhtml, rhtml && 'talk:' + tcid, rw);
    const now = right.querySelector('.pane:not(.out) .turns');
    // where it was put, so a scroll of his own can be told from this one
    if (now) { now.scrollTop = rp.neo ? now.scrollHeight : saidAt; Object.assign(now.dataset, { at: now.scrollTop, tall: now.scrollHeight, room: now.clientHeight, end: rp.neo || (said && said.dataset.end) ? 1 : '' }); }
    if (typing && now) { const box = right.querySelector('.pane:not(.out) .composer input'); box.focus({ preventScroll: true }); box.setSelectionRange(box.value.length, box.value.length); }
    left.style.width = (lpx || prev.lpx || third) + 'px'; right.style.width = (rw || prev.rw || third) + 'px';
    left.classList.toggle('shut', !lpx); right.classList.toggle('shut', !rw);
    app.classList.toggle('work', work); app.classList.toggle('full', full);
    if (S.focus && right.querySelector('.pane:not(.out) ' + S.focus)) { const box = right.querySelector('.pane:not(.out) ' + S.focus); S.focus = null; box.focus({ preventScroll: true }); box.setSelectionRange(box.value.length, box.value.length); }
    divider.style.left = lpx - 6 + 'px';

    // The camera: everything; or what is open, in the room the two sides leave, nearer. The room stops under the
    // band that says something needs him, when it shows, and under the project card where the card is in it. The
    // band steps aside only while the part it is about is the one open at the left: its Ask is there.
    // In work there is no field: the band crosses the top of the window and the panes begin under it.
    const band = m.needs.length && r.pid !== m.needs[0].part ? 56 : 0, top = (lw === CARD && !lpx ? 8 : 128) + band, tabw = lopen && !work ? TAB.w + 14 : 0, rc = work ? prev.rc || { x: 0, y: 8, w: G.w, h: G.h - 16 } : { x: lw + tabw, y: top, w: G.w - lw - rw - tabw, h: G.h - top - 8 }, old = V.cam(); // a design's tab stands out into the field, and the field's room begins past it
    app.style.setProperty('--ptop', (work && band ? band + 10 : 0) + 'px');
    const whole = () => V.fit(F.extent(m), rc, 1, 20);
    // What is open is shown with everything it belongs to, if that fits the field's room at a size where titles
    // are drawn. If it does not, the view holds the pieces that have panes, the part or design and the seal; and
    // if those two stand too far apart for the room, the one at the left.
    const box = ([x, y], rx, up, down) => [[x - rx, y - up], [x + rx, y + down]], SMALL = 0.56;
    const held = () => {
      const a = hit ? box(F.px(F.add(hit.d.at, hit.p.rel)), 84, 44, 112) : box(F.px(ld.at), 130, 80, 150);
      // an open part is shown with its design, its parent, whenever the two fit the room together at a size
      // where a crowded tree's words still stand clear of each other
      const pair = hit && V.fit([...a, ...box(F.px(hit.d.at), 130, 80, 150)], rc, 0.9, 16);
      return pair && pair.s >= 0.85 ? pair : V.fit(a, rc, 0.9, 16);
    };
    // A conversation by itself: as much of what it steers as the room shows at that size, with its seal in view.
    const steered = fit => { const [sx] = F.px(conv.at), half = (rc.w / 2 - 70) / SMALL; return { ...fit, s: SMALL, fx: Math.max(sx - half, Math.min(sx + half, fit.fx)) }; };
    const lineage = mine && V.fit(F.extent(m, mine), rc, r.view === 'epic' ? 1.5 : 1.3, 16);
    // Back from work, the field is shown with the camera on the piece that was open.
    const back = S.backTo && r.view === 'field' && V.fit(F.extent(m, kin(m, S.backTo)), rc, 1.2, 70);
    const crop = seat(work), cam = crop ? cropCam(m, ld, crop) : old && r.pop ? old : back ? back : mine ? (lineage.s >= SMALL ? lineage : lopen ? held() : steered(lineage))
      : focus ? V.fit(F.extent(m, r.variant === 'land' ? new Set(F.lineage(m, 'd8cfd49a')) : kin(m, focus[0])), rc, 1.25, 44)
      : r.variant === 'now' && S.fieldCam ? { ...S.fieldCam, cx: rc.x + rc.w / 2, cy: rc.y + rc.h / 2 } : whole();
    S.rc = rc;
    if (back) { const id = S.backTo; S.backTo = null; S.fx = () => pulse(id, kindOf(id), { delay: 420 }); }
    // the field keeps the view he last had of it: a change to the field moves the camera only to keep the whole field whole
    if (r.variant === 'now' && r.view === 'field' && !r.pop) S.fieldCam = cam;
    drawWorld(m, { ms: jump ? 0 : 520, ...extras(m, r) });
    // The tab stands on the pane's edge at the height of its piece, so the beam between them is short and level.
    // It is placed when the design opens and then keeps its place, however the field is panned.
    if (tabw && (!S.tab || S.tab.id !== ld.id || !prev.lpx || prev.work)) { const b = hit && piece(hit.p.id, 'part') ? V.box('part', hit.p.id, cam) : V.box('design', ld.id, cam); S.tab = { id: ld.id, y: Math.max(top + 2, Math.min(G.h - 250, b.top + b.height / 2 - TAB.land)) }; }
    F.taken(m, s => console.warn(s));
    if (was) regroup(was);
    const flights = [];
    if (!jump && !work && !prev.work) {
      for (const p of [lp, rp]) for (const t of p.neo ? p.neo.querySelectorAll('[data-fly]') : []) if (piece(t.dataset.fly)) flights.push([t.outerHTML, piece(t.dataset.fly).getBoundingClientRect(), t.getBoundingClientRect()]);
      if (!open) for (const p of [lp, rp]) for (const t of p.old ? p.old.querySelectorAll('[data-fly]') : []) if (piece(t.dataset.fly)) flights.push([t.outerHTML, t.getBoundingClientRect(), V.box(kindOf(t.dataset.fly), t.dataset.fly, cam)]);
    }

    // The slate is laid out at the width its pane will have, before anything starts to move.
    wire(app); // the arrows first: their lanes add to the graph's height
    // The slate fills its pane: its tracks share what height is left, and an opened drawing is drawn again as
    // large as the room it turns out to have.
    const dpane = lopen && left.querySelector('.pane.work:not(.out)');
    if (dpane) {
      fill(dpane);
      const z = roomFor(dpane);
      if (z) { unseat(); dpane.querySelector('.bps').replaceWith(el(design({ zfit: z })).querySelector('.bps')); seat(work); wire(dpane); fill(dpane); }
      if (onSlate && dpane.querySelector('.bov')) dpane.querySelector('.bov').focus({ preventScroll: true });
    }
    fitStations(app);
    // a design's pane opening beside the field unfolds from its plate, where the plate stands now; closing, it
    // folds back into the plate where the plate will stand
    const turning = !jump && !S.resize && !prev.lpx !== !lpx && !work && !prev.work && (lpx ? ld && ld.id : prev.ld), plateNow = turning && lpx && piece(turning, 'design');
    const plate = !turning ? null : plateNow ? plateNow.getBoundingClientRect() : m.designs.some(d => d.id === turning) ? V.box('design', turning, cam) : null, folding = !!plate;
    // every motion of this change starts together
    V.to(cam, jump || work || prev.work ? 0 : 560);
    if (!jump && !S.resize) {
      if (folding) unfold(plate, !!lpx);
      else if (!prev.lpx !== !lpx) anim(left, [{ transform: `translateX(${lpx ? -100 : 0}%)` }, { transform: `translateX(${lpx ? 0 : -100}%)` }], { duration: 460 });
      else if (prev.lpx !== lpx) anim(left, [{ width: prev.lpx + 'px' }, { width: lpx + 'px' }], { duration: 460 });
      if (!prev.rw !== !rw) { const off = full || prev.full ? 'calc(100% + 16px)' : '100%'; anim(right, [{ transform: `translateX(${rw ? off : 0})` }, { transform: `translateX(${rw ? 0 : off})` }], { duration: full || prev.full ? 300 : 460 }); }
      else if (prev.rw !== rw) anim(right, [{ width: prev.rw + 'px' }, { width: rw + 'px' }], { duration: 460 });
    }
    enter(lp, -28, folding); enter(rp, 28);
    Object.assign(r, { lw, lpx, rw, work, full, tcid, band, list, rc, ld: ld && ld.id });
    aim(m, r, cam, jump, folding);
    // the field leaves as work begins, and comes back as it ends
    if (!jump && !S.resize && work !== !!prev.work) { anim(stage, [{ opacity: 0 }, { opacity: 1 }], { duration: 300, delay: work ? 200 : 0 }); anim(trails, [{ opacity: work ? 1 : 0, visibility: 'visible' }, { opacity: work ? 0 : 1, visibility: 'visible' }], { duration: 300 }); }
    float(m, r, cam, rc, prev);
    // the tab comes out from under the pane's edge once the pane has arrived
    const tabEl = over.querySelector('.ptabw');
    if (tabEl && !jump && prev.ld !== r.ld) anim(tabEl, [{ clipPath: 'inset(0 100% 0 0)', transform: 'translateX(-24px)' }, { clipPath: 'inset(-40px -40px -40px 0)', transform: 'none' }], { duration: 300, delay: folding ? UNFOLD - 200 : 320 });
    for (const f of flights) fly(...f);
    heat(null); tip(null);
    app.scrollTo(0, 0); // focusing something near an edge must never drag the page with it
    if (turned) { grow(r.pid, boxes[0]); grow(prev.pid, boxes[1]); }
    if (wider) spread(wider);
    // The road between today and the goal is a window on all of it. Where it is longer than the window it
    // scrolls, by the wheel over the epic graph and by the arrow keys, and opens with where the work is, and the
    // column after it, in view (or the opened epic); after that it stays where he left it.
    const slate = left.querySelector('.pane.work:not(.out) .bov');
    if (slate) {
      if (slate.scrollWidth > slate.clientWidth + 2) {
        const here = slate.querySelector('.bch.grown') || slate.querySelector('.bch.here:not(.k-today):not(.k-goal)'), after = here && !here.matches('.grown') && here.nextElementSibling.matches('.bch:not(.k-goal)') ? here.nextElementSibling : here;
        if (S.bp.pan == null) S.bp.pan = after ? panTo(slate, after.offsetLeft + after.offsetWidth - road(slate).r) : 0;
        slate.scrollLeft = S.bp.pan;
        if (jump || turned) reveal(slate.querySelector('.bch.grown, .bch.on'));
      }
      slate.onscroll = () => { S.bp.pan = slate.scrollLeft; bubbles(slate); };
      // the wheel over the epic graph scrolls the road; at either end of the road it scrolls the pane, as anywhere else
      slate.onwheel = e => { const to = Math.max(0, Math.min(slate.scrollWidth - slate.clientWidth, slate.scrollLeft + e.deltaY)); if (!e.target.closest('.bgh') || Math.abs(e.deltaY) <= Math.abs(e.deltaX) || Math.abs(to - slate.scrollLeft) < 1) return; e.preventDefault(); slate.scrollLeft = to; };
      bubbles(slate);
    }
    if (S.fx) { const fx = S.fx; S.fx = null; fx(); }
  }
  // ------------------------------------------------------------------ trails
  // A translucent channel joins each open pane to its piece on the field: the part or design to the left pane, the
  // conversation to the right one. It reaches out from the pane's edge to the piece when the pane opens, and draws
  // back when it closes. It is one soft wedge and two thin lines, in the piece's own colour, and it never moves
  // by itself.
  // The channel runs level from the pane's edge to the piece: wide at the pane, closing round the piece.
  // A design's pane has a tab on its field-facing edge, and its beam lands there: on the tab's outer edge, at
  // the tab's height, however the field is panned.
  const REACH = 44, TAB = { w: 150, land: 70 };
  const channel = (side, b, x, hue, land) => {
    const cx = b.left + b.width / 2, cy = b.top + b.height / 2, rad = b.width / 2 + 7, sweep = side === 'left' ? 1 : 0, mid = land == null ? cy : land, y0 = Math.max(6, mid - REACH), y1 = Math.min(G.h - 6, mid + REACH);
    const d = `M${x} ${y0}L${cx} ${cy - rad}A${rad} ${rad} 0 0 ${sweep} ${cx} ${cy + rad}L${x} ${y1}`;
    return `<defs><linearGradient id="tg-${side}" gradientUnits="userSpaceOnUse" x1="${x}" x2="${cx}" y1="0" y2="0"><stop offset="0" stop-color="${hue}" stop-opacity=".2"/><stop offset="1" stop-color="${hue}" stop-opacity=".06"/></linearGradient></defs>
      <path fill="url(#tg-${side})" d="${d}Z"/><path class="te" style="--h:${hue}" d="${d}"/><path class="tb" style="--h:${hue}" d="M${x} ${y0}V${y1}"/>`;
  };
  // What is joined, for a camera. A beam never disappears: when its piece lies outside the field's room, the beam
  // runs to the room's edge, where the piece's marker stands.
  const joined = (m, r, cam) => {
    const out = {}, x0 = r.lw, x1 = G.w - r.rw, pad = 34, top = S.rc.y - 8, pale = '#dfe6ff';
    if (r.work) return out; // in work there is no field to be joined to
    // Where a piece stands for this camera. Outside the room, its marker stands at the room's edge: its mark in a
    // ring, an arrow toward it, and its title beside it on the room's side. The marker walks along its edge to
    // the nearest seat where neither it nor its title lies over a piece, a piece's words, another marker or Find.
    let held = null;
    const tabbed = !!(r.pid || r.did) && r.lpx > 0 && S.tab, tabY = tabbed ? S.tab.y : 0; // the open design's tab stands out into the field here
    const taken = () => held || (held = [[x0, G.h - 62, x0 + 330, G.h], [x1 - 140, 0, x1, S.rc.y + 42], ...(tabbed ? [[x0, tabY - 8, x0 + TAB.w + 10, tabY + 200]] : []), ...V.boxes(cam).flatMap(b => { // Find; Reorganize
      const cx = b.left + b.width / 2, lo = b.top - 6, hi = b.top + b.height + 6;
      return [[b.left - 14, lo, b.left + b.width + 14, hi], ...(b.kind === 'seal' ? [[cx - 96, lo - 46, cx + 96, lo]] : b.kind === 'part' || b.kind === 'design' ? [[cx - 88, hi, cx + 88, hi + 52]] : [])];
    })]);
    const rect = (x, y) => (x > (x0 + x1) / 2 ? [x - 196, y - 24, x + 24, y + 24] : [x - 24, y - 24, x + 196, y + 24]);
    const clear = (x, y) => { const q = rect(x, y); return !taken().some(o => q[0] < o[2] && q[2] > o[0] && q[1] < o[3] && q[3] > o[1]); };
    const seat = (kind, id, hue, icon, name) => {
      const b = V.box(kind, id, cam), cx = b.left + b.width / 2, cy = b.top + b.height / 2, off = cx < x0 + 10 || cx > x1 - 10 || cy < top + 10 || cy > G.h - 10;
      if (!off) return { b, cy };
      let ex = Math.max(x0 + pad, Math.min(x1 - pad, cx)), ey = Math.max(top + pad, Math.min(G.h - pad, cy));
      const side = ex !== cx && (ey === cy || Math.abs(cx - ex) > Math.abs(cy - ey)), lo = side ? top + pad : x0 + pad, hi = side ? G.h - pad : x1 - pad, from = side ? ey : ex;
      // along its edge first; if that whole edge is taken, one row in from it, then two
      const walk = Array.from({ length: 2 * Math.ceil((hi - lo) / 22) + 1 }, (_, i) => from + (i % 2 ? 1 : -1) * Math.ceil(i / 2) * 22).filter(v => v >= lo && v <= hi);
      const at = [0, 52, 104].flatMap(d => { const o = side ? ex + (ex > (x0 + x1) / 2 ? -d : d) : ey + (ey > (top + G.h) / 2 ? -d : d); return walk.map(v => (side ? [o, v] : [v, o])); }).find(q => clear(...q));
      if (at) [ex, ey] = at;
      taken().push(rect(ex, ey));
      return { b: { left: ex - 18, top: ey - 18, width: 36, height: 36 }, cy: ey, mark: { x: ex, y: ey, rt: ex > (x0 + x1) / 2, a: Math.atan2(cy - ey, cx - ex), kind, id, hue, icon, name } };
    };
    const one = (side, kind, id, x, hue, icon, name, land) => { const s = seat(kind, id, hue, icon, name); out[side] = { key: id, html: channel(side, s.b, x, hue, land), x, y: land == null ? s.cy : land, to: [s.b.left + s.b.width / 2, s.b.top + s.b.height / 2], mark: s.mark }; };
    const hit = r.pid && F.partOf(m, r.pid), folded = hit && hit.p.st === 'gold' && F.stateOf(hit.d) === 'gold';
    if (r.pid || r.did) { const x = folded ? hit.d : hit ? hit.p : m.designs.find(d => d.id === r.did); one('left', hit && !folded ? 'part' : 'design', x.id, S.unfolding ? left.getBoundingClientRect().right : x0 + TAB.w - 7, pale, A.sigilSVG(x.sig, 20), x.nm, tabY + TAB.land); }
    if (r.cid && r.rw) { const c = m.convos.find(k => k.id === r.cid); one('right', 'seal', c.id, x1, codeOf(c).hue, A.sealSVG(c.code, 30), c.title); }
    // An open part's design is its parent. When the part is in the room and the design is not, the lit rods from
    // the part run to the room's edge, and the design's marker stands there.
    if (hit && !folded && !out.left.mark) { const d = hit.d; out.up = { mark: seat('design', d.id, pale, A.sigilSVG(d.sig, 20), d.nm).mark }; }
    // What needs him and is out of sight has a marker too, in peach, while the band shows. A press opens it.
    if (r.band) for (const w of m.needs) { const p = F.partOf(m, w.part).p, k = seat('part', p.id, '', A.sigilSVG(p.sig, 20), p.nm).mark; if (k) out['need:' + p.id] = { mark: { ...k, go: 'epic:' + p.id } }; }
    return out;
  };
  const marks = (m, cam) => Object.values(joined(m, S.route, cam)).filter(w => w.mark).map(({ mark: k }) => `<button class="edge${k.go ? '' : ' beam'}${k.rt ? ' rt' : ''}" ${k.go ? `data-go="${k.go}"` : `data-do="flyto:${k.kind}:${k.id}"`} style="left:${k.x}px;top:${k.y}px;--h:${k.hue}">${k.icon}<i style="rotate:${k.a.toFixed(2)}rad"></i><span class="en">${k.name}</span></button>`).join('');
  // folding: the left pane is unfolding from its plate; its beam is on the pane's edge as that moves, and does not reach out by itself
  function aim(m, r, cam, cutTo, folding) {
    const want = joined(m, r, cam);
    for (const side of ['left', 'right']) {
      const old = trails.querySelector(`[data-side="${side}"]:not(.out)`), w = want[side];
      if (old && (!w || old.dataset.key !== w.key)) { old.classList.add('out'); anim(old, [{ transform: 'none', opacity: 1 }, { transform: 'scaleX(0)', opacity: 0 }], { duration: 260, fill: 'forwards', easing: 'ease-in' }).finished.then(() => old.remove()); }
      if (!w) continue;
      const same = old && old.dataset.key === w.key, g = same ? old : document.createElementNS('http://www.w3.org/2000/svg', 'g');
      g.innerHTML = w.html; g.style.transformOrigin = `${w.x}px ${w.y}px`;
      if (same) continue; // it stays, and follows its piece as the camera moves
      g.setAttribute('class', 'trail'); g.dataset.side = side; g.dataset.key = w.key;
      trails.append(g);
      if (!cutTo && !(folding && side === 'left')) anim(g, [{ transform: 'scaleX(0)', opacity: 0.4 }, { transform: 'none', opacity: 1 }], { duration: 460, delay: 300, easing: 'cubic-bezier(.3, 0, .2, 1)' }); // it reaches out once the pane has arrived
    }
  }
  // Whenever the camera moves, by his hand or by itself, the channels and the markers at the edge follow it.
  const retrail = () => { const w = joined(S.m, S.route, V.cam()); for (const g of trails.querySelectorAll('.trail:not(.out)')) { const x = w[g.dataset.side]; if (x) { g.innerHTML = x.html; g.style.transformOrigin = `${x.x}px ${x.y}px`; } } };

  // What a route or an open popover adds to the field: the place a new thing would take, a proposal, a tie being
  // asked, and what Reorganize suggests (each piece's ghost where it would stand, a line from where it is, and the
  // clusters as they would then be, with a dashed border).
  function extras(m, r) {
    const over = [];
    let marks = '';
    if (r.pop) {
      const o = S.pop, c = m.convos.find(k => k.id === o.cid), [x, y] = F.px(r.pop);
      if (o.mode === 'conv') marks = `<circle class="ghostseal" style="--h:${A.code(sealOf(m, o)).hue}" cx="${x}" cy="${y}" r="24"/>`;
      else { marks = cells(plateCells(r.pop)); over.push(F.cord(F.px(c.at), [x, y], { cls: 'ghost', hue: codeOf(c).hue, loose: true })); }
    }
    if (S.confirm) { const c = m.convos.find(k => k.id === S.confirm.cid), d = m.designs.find(x => x.id === S.confirm.did); marks += ring(c, 'sure'); over.push(F.cord(F.px(c.at), F.px(d.at), { cls: 'ghost', hue: codeOf(c).hue })); }
    const open = S.reorg ? pending() : [];
    if (open.length) {
      const moves = Object.assign({}, ...open.map(p => F.settle(m, p.moves))), then = F.build('now', { ...S.ed, at: { ...S.ed.at, ...moves } }, S.route.project), keys = new Set(m.clusters.map(k => k.key));
      const tinted = new Set(m.clusters.flatMap(k => [...k.set])), xs = F.extent(m).map(p => p[0]);
      for (const k of then.clusters) if (!keys.has(k.key)) over.push(...F.clusterItems(k, 'proposed', tinted, [...F.wordsAt(m), ...F.wordsAt(then)], [Math.min(...xs) + 170, Math.max(...xs) - 170]));
      for (const id of Object.keys(moves)) {
        const a = F.px((m.convos.find(c => c.id === id) || m.designs.find(d => d.id === id)).at), b = F.px(moves[id]);
        marks += `<path class="moveline" d="M${a[0]} ${a[1]}L${b[0]} ${b[1]}"/>`;
        over.push(...F.items(then).filter(it => it.t === 'piece' && it.id === id && it.kind !== 'knot').map(it => ({ ...it, cls: it.cls + ' ghost', zkey: 'ghost:' + it.zkey, say: '' })));
      }
    }
    return { over, marks };
  }
  // The proposals of a reorganizing that he has neither accepted nor skipped.
  const pending = () => W.REORG.filter(p => !S.reorg.done.includes(p.id));
  // The clusters as they are drawn now: each one's shape and its name, to fade out of if the field regroups.
  const clustersNow = () => new Map([...stage.querySelectorAll('.clu:not(.proposed):not(.area)')].map(b => { const n = stage.querySelector(`.nm.cl[data-key="${b.dataset.key}"]`); return [b.dataset.key + '|' + n.textContent, { cells: b.outerHTML, name: n.outerHTML }]; }));
  // The field has regrouped. Quietly, once: a cluster's old cells fade out as its new ones fade in, and its old
  // name is gone before the new one arrives.
  function regroup(was) {
    const now = new Set();
    for (const b of stage.querySelectorAll('.clu:not(.proposed):not(.area)')) {
      const n = stage.querySelector(`.nm.cl[data-key="${b.dataset.key}"]`), id = b.dataset.key + '|' + n.textContent;
      now.add(id);
      if (!was.has(id)) { anim(b, [{ opacity: 0 }, { opacity: 1 }], { duration: 700, easing: 'ease-in-out' }); anim(n, [{ opacity: 0 }, { opacity: 1 }], { duration: 380, delay: 320 }); }
    }
    for (const [id, old] of was) if (!now.has(id)) {
      const cells = el(`<svg>${old.cells}</svg>`).firstElementChild, name = el(old.name);
      stage.querySelector('.clus').append(cells); stage.querySelector('.names').append(name);
      anim(cells, [{ opacity: 1 }, { opacity: 0 }], { duration: 700, easing: 'ease-in-out', fill: 'forwards' }).finished.then(() => cells.remove());
      anim(name, [{ opacity: 1 }, { opacity: 0 }], { duration: 300, fill: 'forwards' }).finished.then(() => name.remove());
    }
  }
  const retab = () => { const e = over.querySelector('.edges'); if (e) e.innerHTML = marks(S.m, V.cam()); };
  V.onFrame = () => { if (S.route && S.route.lw !== undefined && S.rc) { retrail(); retab(); } };
  // What floats over the field, placed for the camera it is coming to rest at.
  function float(m, r, cam, rc, prev) {
    const open = r.view !== 'field', at = (kind, id) => V.box(kind, id, cam), note = r.variant in REPLAY && REPLAY[r.variant][1];
    const band = r.band ? P.needs(m, r.work || G.w - r.lpx - r.rw > 820) : '', scene = r.variant !== 'now';
    const pop = r.pop ? P.create(m, { ...S.pop, codes: A.CODES.filter(k => !usedCodes(m).has(k)).slice(0, 6) }) : '';
    // help for what is on screen: in work, how work goes; a part, then the blueprints it and its design are drawn as
    const help = S.help ? P.help(r.pid || r.did ? [...(r.work ? ['work'] : []), ...(r.pid ? ['part'] : []), 'design', ...(r.work ? ['conv'] : [])] : r.cid ? ['conv'] : S.reorg ? ['reorg'] : ['field']) : '';
    const k = S.cmenu && m.clusters.find(c => c.key === S.cmenu.key);
    // In work nothing of the field's is drawn: the band, Find, help, what he just did, and a piece he is looking at.
    over.innerHTML = r.work ? band + (S.find ? P.find(m, S.find.q) : '') + (S.toast ? P.toast(S.toast) : '') + (S.card ? P.card(m, S.card.id) : '') + help
      : `<div class="edges">${marks(m, cam)}</div>` + (r.lpx && r.ld && S.tab ? `<div class="ptabw" style="left:${r.lpx - 7}px;top:${S.tab.y}px;width:${TAB.w}px">${P.tab(m, m.designs.find(d => d.id === r.ld), 'field')}</div>` : '') + band + P.project(m, { list: r.list, open: S.projects }) + P.corners(!scene && r.project === 'orrery' && !S.reorg && !r.pop && !(S.projects && G.w - r.lpx - r.rw < 620), { machines: S.lens === 'machines', spend: S.lens === 'spend', detail: S.detail }) + pop
      + (S.hud || S.find ? '' : note && !open ? `<div class="chip top">${note}</div>` : r.variant === 'scale' ? `<div class="chip top">${m.convos.length} conversations · ${m.designs.length} designs standing · ${m.clusters.length} clusters · ${m.older.toLocaleString('en')} landed and put away${'<sup class="dag">†</sup>'}</div>` : '')
      + (r.variant === 'land' ? `<button class="chip act" data-do="land">${A.ui('play', 14)}Land the last part<span>a replay of Dec 1</span></button>` : '')
      + (r.variant === 'many' && !open ? `<button class="chip act" data-do="beat:retire-gambit-orrery">${A.ui('play', 14)}A reviewer finishes its turn<span>on “${S.m.designs.flatMap(d => d.parts).find(p => p.id === 'retire-gambit-orrery').nm}” · one move, one pulse</span></button>` : '')
      + (r.variant === 'pour' && !S.ed.batch.length ? `<button class="chip act low" data-do="bppour:accounts-round9-web-head">${A.ui('play', 14)}A batch of the head passes<span>invented</span></button>` : '')
      + (r.variant === 'mid' && !S.ed.landed.length ? `<button class="chip act low" data-do="bpland:accounts-round9-web-head">${A.ui('play', 14)}The head lands<span>invented</span></button>` : '')
      + (r.variant === 'accept' && !open && !S.ed.accepted ? `<button class="chip act begin" data-do="accept">Let’s begin<span>starts all ${m.designs.flatMap(d => d.parts).filter(p => p.st === 'mould').length}</span></button>` : '')
      + (S.since ? P.since(m) : '') + (S.find ? P.find(m, S.find.q) : '')
      + (k ? P.cmenu(m, k, S.cmenu.adding) : '')
      + (S.menu ? P.menu(m, S.menu.kind, S.menu.id, S.menu.tying) : '') + (S.confirm ? P.confirm(m, S.confirm.did, S.confirm.cid) : '')
      + (S.lens ? P.lens(m, S.lens) : '') + (S.hud ? P.hud(S.hud) : '') + (S.toast ? P.toast(S.toast) : '') + (S.card ? P.card(m, S.card.id) : '') + help;
    over.style.setProperty('--lw', (r.work ? 0 : r.lw) + 'px');
    over.style.setProperty('--pl', (r.work ? 0 : r.lpx) + 'px');
    over.style.setProperty('--top', 10 + r.band + 'px');
    over.style.setProperty('--rw', (r.work ? 0 : r.rw) + 'px');
    // the card of a piece he is looking at hangs under its chip, inside the window
    const ce = over.querySelector('.peekc');
    if (ce) Object.assign(ce.style, { left: Math.max(12, Math.min(G.w - ce.offsetWidth - 12, S.card.x)) + 'px', top: (S.card.y + ce.offsetHeight + 12 > G.h ? S.card.y - S.card.h - ce.offsetHeight - 8 : S.card.y + 6) + 'px' });
    const beside = (sel, b, w, h) => { const e = over.querySelector(sel); if (e) { e.style.left = Math.max(rc.x + 8, Math.min(rc.x + rc.w - w - 8, b.left + b.width + 14)) + 'px'; e.style.top = Math.max(8, Math.min(G.h - h - 12, b.top - 20)) + 'px'; } return e; };
    const pe = over.querySelector('.pop');
    // beside the place he pressed, on whichever side has room: never over it
    if (pe) { // beside the place he pressed: never on it, and never on the conversation the dotted line runs to
      const [x, y] = V.project(F.px(r.pop), cam), gap = 54 * cam.s, w = pe.offsetWidth, h = pe.offsetHeight, [sx, sy] = V.project(F.px(m.convos.find(c => c.id === S.pop.cid).at), cam);
      const off = (l, t, px, py, pad) => px < l - pad || px > l + w + pad || py < t - pad || py > t + h + pad;
      // where the field's room is too narrow to hold it beside the place, it may lie over a pane
      const lo = rc.w < w + 2 * gap + 120 ? 8 : rc.x + 8, hi = rc.w < w + 2 * gap + 120 ? G.w - w - 8 : rc.x + rc.w - w - 8;
      const spots = [[x + gap, y - 40], [x - gap - w, y - 40], [x - w / 2, y + gap], [x - w / 2, y - gap - h]].map(([l, t]) => [Math.max(lo, Math.min(hi, l)), Math.max(8, Math.min(G.h - h - 12, t))]);
      const keep = [[x, y, 40 * cam.s], ...(S.pop.mode === 'conv' ? [] : [[sx, sy, 34]]), ...(S.pop.about ? [[...V.project(F.px(m.designs.find(d => d.id === S.pop.about).at), cam), 70 * cam.s]] : [])];
      const clear = n => spots.find(([l, t]) => keep.slice(0, n).every(([px, py, pad]) => off(l, t, px, py, pad)));
      const [l, t] = clear(3) || clear(1) || spots[0];
      pe.style.left = l + 'px'; pe.style.top = t + 'px';
      if (prev.path !== r.path) anim(pe, [{ opacity: 0, transform: 'translateY(8px)' }, { opacity: 1, transform: 'none' }], { duration: 220 });
      const first = pe.querySelector(S.focus || '.inp, button'); if (first) { first.focus({ preventScroll: true }); if (first.matches('.inp')) first.setSelectionRange(first.value.length, first.value.length); }
      S.focus = null;
    }
    if (S.menu) beside('.menu', at(S.menu.kind, S.menu.id), 330, S.menu.tying ? 520 : 200).querySelector('button').focus({ preventScroll: true });
    if (k) { const [x, y] = V.project(k.label, cam); beside(S.cmenu.adding ? '.menu' : '.cmenu', { left: x - 60, top: y + 34, width: 0 }, 330, S.cmenu.adding ? 560 : 240); if (!S.cmenu.adding) over.querySelector('.cmenu .inp').select(); }
    if (S.confirm) beside('.confirm', at('seal', S.confirm.cid), 330, 200).querySelector('.primary').focus({ preventScroll: true });
    if (S.since) { // beside the centre, on the side where it covers least of what it tells of
      const b = at('centre', 'orrery'), e = beside('.since', b, 400, 330), top = parseFloat(e.style.top), told = [...m.convos, ...m.designs].filter(x => S.lit.has(x.id)).map(x => V.project(F.px(x.at), cam));
      const under = left => told.filter(([x, y]) => x > left - 80 && x < left + 480 && y > top - 80 && y < top + 480).length, left = Math.max(rc.x + 8, b.left - 414);
      if (under(left) < under(parseFloat(e.style.left))) e.style.left = left + 'px';
    }
    if (S.find) { const f = over.querySelector('.find .inp'); f.focus({ preventScroll: true }); f.setSelectionRange(f.value.length, f.value.length); }
    // "Let's begin" sits under the whole proposal, clear of every mould and its words
    if (app.querySelector('.retitle .inp')) app.querySelector('.retitle .inp').select();
    if (r.variant === 'accept' && !open && !S.ed.accepted) { const low = Math.max(...F.extent(m, kin(m, W.ACCEPT.design)).map(p => V.project(p, cam)[1])), b = at('design', W.ACCEPT.design); Object.assign(over.querySelector('.begin').style, { left: b.left + 'px', top: low + 22 + 'px' }); }
  }

  // ------------------------------------------------------------------ the conversation's header
  // It opens whole. A scroll of what was said, or the first thing he types, folds it to one row, and it stays
  // folded until he clicks the row, its chevron, or presses M. It never unfurls by itself. The fold and the
  // unfurl are drawn: the rest of the head closes up into the row, or opens out of it.
  function fold(on) {
    if (!!S.headFold === on) return;
    S.headFold = on;
    const pane = right.querySelector('.pane.talk:not(.out)');
    if (!pane) return;
    const full = pane.querySelector('.cfull'), was = full.offsetHeight;
    pane.classList.toggle('folded', on);
    pane.querySelector('.chev').setAttribute('aria-expanded', !on);
    const now = full.scrollHeight, shut = { height: '0px', opacity: 0, visibility: 'visible' };
    if (on) anim(full, [{ height: was + 'px', opacity: 1, visibility: 'visible' }, shut], { duration: 320, easing: 'cubic-bezier(.4, 0, .2, 1)' });
    else anim(full, [shut, { height: now + 'px', opacity: 1, visibility: 'visible' }], { duration: 380, easing: 'cubic-bezier(.2, 0, .1, 1)' });
    anim(pane.querySelector('.compact'), on ? [{ opacity: 0 }, { opacity: 1 }] : [{ opacity: 1 }, { opacity: 0 }], { duration: 240, delay: on ? 120 : 0 });
  }
  // a scroll of his own: what was said has moved from where it was last put
  // A scroll of his own folds the header. A scroll the page made is not his: when what was said changes height
  // under him (a font arrives, the pane changes width), it is put back where it was and nothing folds.
  right.addEventListener('scroll', e => {
    const t = e.target;
    if (!t.matches || !t.matches('.turns')) return;
    if (t.scrollHeight !== +t.dataset.tall || t.clientHeight !== +t.dataset.room) { if (+t.dataset.end) t.scrollTop = t.scrollHeight; Object.assign(t.dataset, { at: t.scrollTop, tall: t.scrollHeight, room: t.clientHeight }); return; }
    if (Math.abs(t.scrollTop - +t.dataset.at) > 2) { t.dataset.end = ''; fold(true); }
  }, true);
  right.addEventListener('click', e => { if (e.target.closest('.talk.folded .crow') && !e.target.closest('button, a, input')) fold(false); });

  // ------------------------------------------------------------------ hovering
  // What a piece says for itself, beside it. A design's row in the list says the same, beside the list.
  function tip(e, rowKind) {
    for (const t of over.querySelectorAll('.tip')) t.remove();
    if (!e || S.menu || S.confirm || S.cmenu) return;
    const t = el(P.tip(S.m, rowKind || e.dataset.kind, rowKind ? e.dataset.row : e.dataset.id)), b = e.getBoundingClientRect();
    if (!t.firstChild) return;
    over.append(t);
    if (rowKind) { t.style.left = over.querySelector('.pcard').getBoundingClientRect().right + 10 + 'px'; t.style.top = Math.max(8, Math.min(G.h - t.offsetHeight - 10, b.top - 8)) + 'px'; return; } // beside the card its row is in
    // above the piece when there is room; else beside it, on the side with more room, so what hangs under it stays in view
    const lo = S.route.lpx + 8, hi = G.w - S.route.rw - t.offsetWidth - 8, above = b.top - t.offsetHeight - 12;
    if (above > 8) { t.style.left = Math.max(lo, Math.min(hi, b.left + b.width / 2 - t.offsetWidth / 2)) + 'px'; t.style.top = above + 'px'; return; }
    const right = b.right + 16, leftOf = b.left - 16 - t.offsetWidth;
    t.style.left = (right <= hi ? right : Math.max(lo, leftOf)) + 'px';
    t.style.top = Math.max(8, b.top + b.height / 2 - t.offsetHeight / 2) + 'px';
  }
  // A row that takes focus by the keyboard says and lights what a hovered one does; Enter opens it.
  app.addEventListener('focusin', e => { lightEpics(e.target.closest('.bov [data-pid]')); const row = e.target.closest('.lr'); if (row) { heat(line(S.m, row.dataset.row)); tip(row.matches('.ds') ? row : null, 'design'); } });
  app.addEventListener('keydown', e => { const row = e.target.closest('.lr'); if (row && e.key === 'Enter') { e.stopPropagation(); nav(row.dataset.go); } });
  app.addEventListener('mouseover', e => {
    if (S.drag) return;
    const pc = e.target.closest('.pc[data-id]'), row = e.target.closest('[data-row]'), host = e.target.closest('[data-host]');
    lightEpics(e.target.closest('.bov [data-pid], .bov [data-pids]'));
    if (pc) { tip(pc); heat(pc.dataset.kind === 'centre' ? null : line(S.m, pc.dataset.id)); }
    else if (row) { heat(line(S.m, row.dataset.row), row.dataset.row); tip(row.matches('.lr.ds') ? row : null, 'design'); }
    else if (host) heat(new Set([...S.m.convos.filter(c => c.host === host.dataset.host).map(c => c.id), ...S.m.designs.flatMap(d => d.parts.filter(p => p.st === 'quick' && p.host === host.dataset.host).map(p => p.id))]));
    else if (e.target.closest('.stage, .left, .right')) { tip(null); heat(null); }
  });

  // ------------------------------------------------------------------ moving, tying and untying
  // One description of a move serves the drag, the arrow keys and the menu. by: how far, in cells (a fraction while
  // it is in his hand). It gives where the pieces are drawn now, and where they would settle: the place he chose,
  // or the clear place nearest it. A drop is never refused.
  // What moves with what he has picked up. A seal carries its conversation alone: the designs it steers stay
  // where they are, and its cords stretch to follow it. A design carries itself, with its parts. A cluster,
  // picked up by its name, carries everything in it, each keeping its place among the others.
  const carriedBy = (kind, id) => (kind === 'seal' ? [S.m.convos.find(c => c.id === id)] : kind === 'cluster' ? (k => [...S.m.convos, ...S.m.designs].filter(x => k.has.has(x.id)))(S.m.clusters.find(c => c.key === id)) : [S.m.designs.find(d => d.id === id)]);
  // Pieces move in every field as it stands, and at each moment of a design's filling. Only a replay of something
  // that happened, and the field at scale, are fixed.
  const movable = () => (!(S.variant in REPLAY) || S.variant in W.MOMENTS) && S.variant !== 'scale';
  function carry(kind, id, by, tie) {
    const who = carriedBy(kind, id);
    const shift = s => Object.fromEntries(who.map(x => [x.id, F.add(x.at, s)])), drop = tie ? null : F.settle(S.m, shift(F.snap(by)));
    // held over a seal, a design will be tied and spring back: nothing regroups, so the clusters stay as they are
    const held = F.build(S.variant, { ...S.ed, at: { ...S.ed.at, ...shift(by) } }, S.route.project);
    if (tie) held.clusters = S.m.clusters;
    drawWorld(held, {
      carried: new Set(who.map(x => x.id)), settled: new Set(S.m.clusters.map(k => k.key)), aiming: !!tie,
      marks: tie ? ring(tie, 'aim', 66) : who.map(x => cells(S.m.convos.includes(x) ? [drop[x.id]] : plateCells(drop[x.id]))).join(''),
      over: tie ? [F.cord(F.px(tie.at), F.px(F.add(who[0].at, by)), { cls: 'ghost', hue: codeOf(tie).hue })] : [],
    });
    return drop;
  }
  const settle = (kind, id, drop) => commit(`${kind === 'seal' ? codeOf(S.m.convos.find(c => c.id === id)).name : kind === 'cluster' ? `${S.m.clusters.find(c => c.key === id).name.replace(/<.*$/, '')} and everything in it` : `“${S.m.designs.find(d => d.id === id).nm}”`} moved.`, () => Object.assign(S.ed.at, drop),
    () => { for (const k of Object.keys(drop)) for (const p of [piece(k), ...(S.m.designs.find(d => d.id === k) || { parts: [] }).parts.map(q => piece(q.id))]) if (p) anim(p.firstElementChild, [{ transform: 'translateY(-7px) scale(1.07)' }, { transform: 'none' }], { duration: 300, easing: SPRING }); });
  // Tying is asked before it is done: the question says what moves.
  const askTie = (did, cid) => { Object.assign(S, { confirm: { did, cid }, menu: null }); go(); };
  const untie = did => {
    const d = S.m.designs.find(x => x.id === did), c = S.m.convos.find(k => k.id === d.conv), was = stage.querySelector(`.cord[data-cord="${did}"] .c1`).getAttribute('d');
    commit(`“${d.nm}” untied from ${codeOf(c).name}.`, () => { S.ed.conv[did] = null; }, () => {
      const ghost = el(`<svg><g class="cord" style="--h:${codeOf(c).hue}"><path class="c1" pathLength="1" d="${was}"/></g></svg>`).firstElementChild;
      stage.querySelector('.pieces').prepend(ghost);
      anim(ghost.firstElementChild, [{ strokeDasharray: '1 1' }, { strokeDasharray: '0 1' }], { duration: 420, fill: 'forwards', easing: 'ease-in' }).finished.then(() => ghost.remove());
    });
  };

  // ------------------------------------------------------------------ gestures on the plate
  // A press on a piece opens it. A drag moves it: a seal moves alone, and its cords stretch after it; a
  // design carries its parts, by its plate or by its title, and let go on a seal's ring asks whether to tie it
  // there (untying is in the design's menu; its knot is not a handle). A cluster moves only by its name, which carries everything in
  // it. A drag on the stone, inside an area or out of it, pans, and a press on it begins something there. A part
  // does not move: its place is its start order.
  const sealAt = (pt, not) => S.m.convos.find(c => c.id !== not && Math.hypot(F.px(c.at)[0] - pt[0], F.px(c.at)[1] - pt[1]) < 34);
  stage.addEventListener('pointerdown', e => {
    if (e.button) return;
    const pc = e.target.closest('.pc');
    // pieces are moved in the field as it is; a replay or the field at scale only pans
    const name = e.target.closest('.nm.cl'), title = e.target.closest('.nm.dn');
    S.press = { x: e.clientX, y: e.clientY, kind: pc ? pc.dataset.kind : name ? 'cluster' : title ? 'design' : 'stone', id: pc ? pc.dataset.id : name ? name.dataset.key : title && title.dataset.lk, cam: V.cam(), from: V.unproject(e.clientX, e.clientY), moves: movable() && !S.route.pop && !S.confirm };
    stage.setPointerCapture(e.pointerId);
  });
  stage.addEventListener('pointermove', e => {
    const p = S.press;
    if (!p || (!S.drag && Math.hypot(e.clientX - p.x, e.clientY - p.y) < 5)) return;
    const here = V.unproject(e.clientX, e.clientY, p.cam), by = F.cellsOf([here[0] - p.from[0], here[1] - p.from[1]]);
    S.drag = true; tip(null); heat(null);
    if (p.moves && (p.kind === 'seal' || p.kind === 'cluster')) p.drop = { at: carry(p.kind, p.id, by) };
    else if (p.moves && p.kind === 'design') { const d = S.m.designs.find(x => x.id === p.id), to = sealAt(here, d.conv); p.drop = to ? { tie: to.id } : { at: carry('design', p.id, by) }; if (to) carry('design', p.id, by, to); }
    else if (p.kind !== 'part' && p.kind !== 'cluster') {
      const c = V.cam();
      V.to({ ...c, fx: c.fx + p.from[0] - V.unproject(e.clientX, e.clientY)[0], fy: c.fy + p.from[1] - V.unproject(e.clientX, e.clientY)[1] }, 0);
      if (S.route.view === 'field' && S.variant === 'now') S.fieldCam = V.cam();
    }
  });
  stage.addEventListener('pointerup', () => {
    const p = S.press, r = S.route;
    S.press = null;
    if (!p) return;
    if (!S.drag) { // a press
      if (S.menu || S.confirm || S.since || S.find || S.cmenu) { Object.assign(S, { menu: null, confirm: null, since: false, find: null, cmenu: null }); go(); }
      else if (r.pop) nav('here');
      else if (p.kind === 'cluster' && movable()) { S.cmenu = { key: p.id }; go(); }
      else if (p.kind === 'centre') DO.since();
      else if (['seal', 'design', 'part'].includes(p.kind)) DO.open(p.kind, p.id); // one press opens
      else if (p.kind === 'stone' && r.variant === 'now' && !S.reorg) DO.place(F.snap(F.cellsOf(p.from)));
      return;
    }
    S.drag = false;
    const drop = p.drop;
    if (!drop) { if (p.moves && p.kind !== 'stone') drawWorld(S.m, extras(S.m, S.route)); return; }
    if (drop.at && !Object.keys(drop.at).some(k => { const x = [...S.m.convos, ...S.m.designs].find(q => q.id === k); return x.at[0] !== drop.at[k][0] || x.at[1] !== drop.at[k][1]; })) return drawWorld(S.m, extras(S.m, S.route)); // set down where it was: nothing moved
    if (drop.at) settle(p.kind, p.id, drop.at);
    else askTie(p.id, drop.tie);
  });
  stage.addEventListener('contextmenu', e => {
    const pc = e.target.closest('.pc[tabindex]');
    e.preventDefault();
    if (pc && pc.dataset.kind !== 'centre' && movable()) { Object.assign(S, { menu: { kind: pc.dataset.kind, id: pc.dataset.id } }); go(); }
  });
  stage.addEventListener('wheel', e => {
    e.preventDefault();
    const c = V.cam(), s = Math.max(0.2, Math.min(2.2, c.s * Math.exp(-e.deltaY * 0.0015))), at = V.unproject(e.clientX, e.clientY), next = { ...c, s }, now = V.unproject(e.clientX, e.clientY, next);
    V.to({ ...next, fx: next.fx + at[0] - now[0], fy: next.fy + at[1] - now[1] }, 0);
    if (S.variant === 'now' && S.route.view === 'field') S.fieldCam = V.cam();
  }, { passive: false });

  // ------------------------------------------------------------------ motion on the plate
  const cordOf = id => stage.querySelector(`.cord[data-cord="${id}"]`);
  // One move, one pulse: a ring opens from the piece once and is gone.
  function pulse(id, kind, o = {}) {
    const pc = piece(id, kind), r = kind === 'design' ? 46 : 26, ringEl = el(`<svg><circle class="fx ring ${o.cls || ''}" r="${r}"/></svg>`).firstElementChild;
    pc.firstElementChild.prepend(ringEl);
    return anim(ringEl, [{ transform: 'scale(.9)', opacity: 0.95 }, { transform: 'scale(2.3)', opacity: 0 }], { duration: 900, delay: o.delay || 0, fill: 'both', easing: 'ease-out' }).finished.then(() => ringEl.remove());
  }
  // A cord forms from the seal to the design, and its knot closes.
  function tieFx(did, wait = 0) {
    const cord = cordOf(did), knot = piece(did, 'knot');
    anim(cord.querySelector('.c0'), [{ opacity: 0 }, { opacity: 1 }], { duration: 200, delay: wait + 620 });
    anim(cord.querySelector('.c1'), [{ strokeDasharray: '0 1' }, { strokeDasharray: '1 1' }], { duration: 440, delay: wait + 300, easing: 'ease-in-out' });
    anim(knot.firstElementChild, [{ transform: 'scale(0)' }, { transform: 'scale(1.5)', offset: 0.7 }, { transform: 'scale(1)' }], { duration: 300, delay: wait + 700 });
  }
  // A conversation appears where he pressed: a ring closes on the place and the seal sets into it.
  function appear(cid, wait = 0) {
    const pc = piece(cid), ringEl = el('<svg><circle class="fx ring" r="26"/></svg>').firstElementChild;
    pc.firstElementChild.before(ringEl);
    anim(ringEl, [{ transform: 'scale(3.2)', opacity: 0 }, { transform: 'scale(1.5)', opacity: 0.9, offset: 0.5 }, { transform: 'scale(1)', opacity: 0 }], { duration: 620, delay: wait, fill: 'both' }).finished.then(() => ringEl.remove());
    anim(pc.firstElementChild, [{ transform: 'scale(.2)', opacity: 0 }, { transform: 'scale(1.14)', opacity: 1, offset: 0.7 }, { transform: 'none', opacity: 1 }], { duration: 520, delay: wait + 180 });
    anim(nameOf(cid), [{ opacity: 0 }, { opacity: 1 }], { duration: 240, delay: wait + 560 });
  }
  // A design is born from its conversation: the cord runs out from the seal, and the plate grows at its end.
  function born(did, wait) {
    tieFx(did, wait - 300);
    anim(piece(did).firstElementChild, [{ transform: 'scale(.12)', opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: 520, delay: wait + 240, easing: SPRING });
    anim(nameOf(did), [{ opacity: 0 }, { opacity: 1 }], { duration: 260, delay: wait + 680 });
  }
  // Something runs along a part's rods: quicksilver poured out from the plate, or a pulse of gold going home.
  function run(pid, cls, o) {
    for (const r1 of stage.querySelectorAll(`.rod[data-rod="${pid}"] .r1`)) {
      const line = el(`<svg><path class="fx ${cls}" pathLength="1" d="${r1.getAttribute('d')}"/></svg>`).firstElementChild;
      r1.after(line);
      anim(line, [{ strokeDasharray: '0 1', opacity: 1 }, { strokeDasharray: '1 1', opacity: 1, offset: 0.8 }, { strokeDasharray: '1 1', opacity: 0 }], { ...o, fill: 'both' }).finished.then(() => line.remove());
    }
  }
  const keep = (node, frames, o) => anim(node, frames, { fill: 'both', ...o });

  // An epic lands. Its hex turns solid in its own colour and its edge closes, and it settles flush, its shadow
  // gone; a pulse runs back along the rods it grew from, into the design, whose circle closes by that much. It
  // was the last, so every part folds into the design.
  function land() {
    sheen('host-engine-work');
    const { d, p } = F.partOf(S.m, 'host-engine-work'), cell = piece(p.id), home = F.px(d.at), at = q => F.px(F.add(d.at, q.rel));
    const hue = cell.style.getPropertyValue('--t');
    keep(cell.querySelector('.tin'), [{ fill: '#fff', offset: 0.3 }, { fill: hue }], { duration: 480, delay: 240 });
    keep(cell.querySelector('.side'), [{ opacity: 0 }], { duration: 300, delay: 420 });
    keep(cell.firstElementChild, [{ color: '#0b0d10' }], { duration: 340, delay: 380 });
    keep(cell.querySelector('.pa'), [{ strokeDasharray: '1 1', stroke: '#fff' }, { strokeDasharray: '1 1', stroke: hue }], { duration: 700, delay: 100 }); // its edge closes
    keep(nameOf(p.id), [{ color: GOLD }], { duration: 340, delay: 380 });
    V.raise('part:' + p.id, 0, { duration: 460, delay: 380, easing: 'ease-in' });
    // the way home: this part, then each part it started after, then the plate
    const way = [p];
    while (way[way.length - 1].ups.length) way.push(way[way.length - 1].ups[0]);
    const pts = [at(p), ...way.flatMap(q => (q.ways.length ? [...q.ways[0].pts].reverse().slice(1).map(c => F.add(home, c)) : [home]))], len = pts.slice(1).map((q, i) => Math.hypot(q[0] - pts[i][0], q[1] - pts[i][1])), total = len.reduce((a, b) => a + b, 0);
    const spark = el('<svg><g class="fx spark"><circle r="13" fill="url(#glow-gold)"/><circle r="4.5"/></g></svg>').firstElementChild;
    stage.querySelector('.pieces').append(spark);
    keep(spark, [{ opacity: 0 }, { opacity: 1, offset: 0.1 }, { opacity: 1, offset: 0.9 }, { opacity: 0 }], { duration: 1000, delay: 800 });
    V.track({ duration: 900, delay: 840, easing: 'ease-in-out' }, t => {
      let far = t * total, i = 0;
      while (i < len.length - 1 && far > len[i]) far -= len[i++];
      const [x, y] = V.project([pts[i][0] + ((pts[i + 1][0] - pts[i][0]) * far) / len[i], pts[i][1] + ((pts[i + 1][1] - pts[i][1]) * far) / len[i]]);
      spark.setAttribute('transform', `translate(${x.toFixed(1)} ${y.toFixed(1)}) scale(${V.cam().s.toFixed(2)})`);
    });
    way.forEach((q, i) => run(q.id, 'homing', { duration: 520, delay: 840 + (900 * i) / way.length }));
    const plate = piece(d.id);
    for (const a of plate.querySelectorAll('.pa')) keep(a, [{ filter: 'brightness(2)' }, { filter: 'none' }], { duration: 420, delay: 1700, fill: 'backwards' });
    pulse(d.id, 'design', { cls: 'gold', delay: 1720 });
    d.parts.forEach(q => {
      const c = at(q), t = 2350 + (3 - q.tier) * 90;
      keep(piece(q.id).firstElementChild, [{ transform: 'none', opacity: 1 }, { transform: `translate(${(home[0] - c[0]) * 0.86}px, ${(home[1] - c[1]) * 0.86}px) scale(.3)`, opacity: 0 }], { duration: 520, delay: t, easing: 'cubic-bezier(.5,0,.9,.4)' });
      keep(nameOf(q.id), [{ opacity: 0 }], { duration: 200, delay: t });
      for (const rod of stage.querySelectorAll(`.rod[data-rod="${q.id}"]`)) keep(rod, [{ opacity: 0 }], { duration: 300, delay: t + 200 });
    });
    for (const lug of plate.querySelectorAll('.lug')) keep(lug, [{ stroke: '#a48b52', fill: '#1f1c1a' }], { duration: 420, delay: 2900 });
    keep(plate.firstElementChild, [{ color: GOLD }], { duration: 420, delay: 2900 });
    keep(nameOf(d.id), [{ color: GOLD }], { duration: 420, delay: 2900 }).finished.then(() => { S.fieldCam = V.cam(); location.hash = S.route.did ? 'design:' + S.route.did : 'field'; }); // the replay is over: back to the field as it is
  }

  // A revision arrives: the sheet is drafted again from the left, a bright rule crossing it, and what changed is
  // marked until he looks elsewhere.
  function redraft() {
    const view = left.querySelector('.bpanel .bpw .bpv');
    if (!view) return;
    const rule = el('<i class="draftrule"></i>');
    view.append(rule);
    keep(view.querySelector('.bpa'), [{ clipPath: 'inset(0 100% 0 0)' }, { clipPath: 'inset(0 0 0 0)' }], { duration: 900, easing: 'ease-in-out' });
    keep(rule, [{ left: '0%', opacity: 1 }, { left: '100%', opacity: 1, offset: 0.96 }, { left: '100%', opacity: 0 }], { duration: 940, easing: 'ease-in-out' }).finished.then(() => rule.remove());
    for (const n of left.querySelectorAll('.revsay.fresh, .revs.fresh')) anim(n, [{ opacity: 0, transform: 'translateY(-6px)' }, { opacity: 1, transform: 'none' }], { duration: 320, delay: 700 });
  }
  // A batch passes: each region it changed fills from the left in the part's colour, one after another across
  // the sheet, over the blueprint it was. On the field the part's cell pulses, its colour runs home along its rods
  // into the plate, and the sheet's vessel there rises.
  const INK = '#f4efe0';
  const across = sel => [...left.querySelectorAll(sel)].sort((a, b) => a.getBoundingClientRect().left - b.getBoundingClientRect().left || a.getBoundingClientRect().top - b.getBoundingClientRect().top);
  const hereOf = pid => { const d = F.partOf(S.m, pid).d; return B.hereOf(d)[pid]; };
  function pour(pid) {
    across(`.bpanel [data-n~="${pid}:${hereOf(pid)}"]`).forEach((n, i) => {
      const t = 140 + i * 110;
      if (n instanceof SVGElement) keep(n, [{ color: INK, opacity: 0.3 }, { color: '#fff', opacity: 1, offset: 0.5 }, {}], { duration: 620, delay: t, fill: 'backwards' });
      else keep(n, [{ clipPath: 'inset(0 100% 0 0)', borderColor: INK, color: INK }, { clipPath: 'inset(0 0 0 0)', borderColor: '#fff', color: '#fff', offset: 0.7 }, { clipPath: 'inset(0 0 0 0)' }], { duration: 620, delay: t, fill: 'backwards', easing: 'ease-in' });
    });
    for (const st of left.querySelectorAll(`.bst[data-pids~="${pid}"]`)) keep(st, [{ filter: 'brightness(2)' }, { filter: 'none' }], { duration: 700, delay: 200, fill: 'backwards' });
    pulse(pid, 'part');
    run(pid, 'homing', { duration: 700, delay: 200 });
  }
  // The road's window in a slate: from the right of Today, which is held at the left, to the left of the goal,
  // which is held at the right.
  const road = slate => ({ l: slate.querySelector('.bcorner').offsetWidth + slate.querySelector('.bgh > .k-today').offsetWidth + 4, r: slate.clientWidth - slate.querySelector('.bgh > .k-goal').offsetWidth - 2 });
  const steps = slate => [...slate.querySelectorAll('.bgh > .bch:not(.k-today):not(.k-goal)')];
  // Where the slate rests when it is panned to x or beyond: with a column beginning at the window's left edge, so
  // that none is cut there, or at its end.
  function panTo(slate, x) {
    const { l } = road(slate), col = steps(slate).find(c => c.offsetLeft - l >= x - 1);
    return Math.max(0, Math.min(slate.scrollWidth - slate.clientWidth, col ? col.offsetLeft - l : x));
  }
  // The slate pans, if it must, until a column is inside the window.
  function reveal(col) {
    const slate = col && !col.matches('.k-today, .k-goal') && col.closest('.bov');
    if (!slate) return;
    const { l, r } = road(slate);
    if (col.offsetLeft - l < slate.scrollLeft || col.offsetWidth > r - l) slate.scrollLeft = col.offsetLeft - l;
    else if (col.offsetLeft + col.offsetWidth > slate.scrollLeft + r) slate.scrollLeft = panTo(slate, col.offsetLeft + col.offsetWidth - r);
    S.bp.pan = slate.scrollLeft;
  }
  // What waits beyond each edge of the window: a bubble beside Today for the columns scrolled out at the left, and
  // one beside the goal for those at the right. Each says how many epics are there and how they stand, with their
  // numbers on their colours: filled once landed, washed in a white edge while built, outlined before. A press
  // on it scrolls that way. An end that the road runs under casts a shadow on it.
  function bubbles(slate) {
    const { l, r } = road(slate), x = slate.scrollLeft, out = steps(slate).map(c => [c, c.offsetLeft + c.offsetWidth / 2 - x]);
    const fill = (bub, cols, left) => {
      const ns = cols.flatMap(c => [...c.querySelectorAll('.bn')]), n = q => ns.filter(e => e.matches(q)).length;
      bub.hidden = !ns.length;
      if (!ns.length) return;
      const words = [[n('.s-done'), 'landed'], [n('.s-building'), 'building'], [n('.s-waiting, .s-blocked'), 'to come']].filter(w => w[0]).map(w => `${w[0]} ${w[1]}`).join(' · ');
      bub.innerHTML = `${left ? A.ui('left', 12) : ''}<b>${words}</b>${left ? '' : A.ui('right', 12)}<span>${ns.map(e => `<i class="tnum${e.matches('.s-done') ? '' : e.matches('.s-building') ? ' w' : ' p'}" style="--t:${e.style.getPropertyValue('--t')}">${(e.querySelector('.tnum') || e).textContent}</i>`).join('')}</span>`;
      bub.title = ns.map(e => e.title.split(' · ')[0] || (e.querySelector('b, h3') || e).textContent).join(' · ');
    };
    fill(slate.querySelector('.k-today .bub'), out.filter(([, mid]) => mid < l).map(([c]) => c), true);
    fill(slate.querySelector('.k-goal .bub'), out.filter(([, mid]) => mid > r).map(([c]) => c), false);
    slate.classList.toggle('under-l', x > 1); slate.classList.toggle('under-r', x < slate.scrollWidth - slate.clientWidth - 1);
  }
  // He chooses a column: it comes into view, its stations light, and on an opened sheet what those epics add pours
  // in. Nothing else moves.
  function arrive() {
    reveal(left.querySelector('.bch.on'));
    const pids = [...left.querySelectorAll('.bch.on .bn')].map(n => n.dataset.pid);
    for (const st of left.querySelectorAll('.bst.on:not(.end)')) keep(st, [{ filter: 'brightness(2.2)' }, { filter: 'none' }], { duration: 480, fill: 'backwards' });
    across(pids.map(p => `.bpanel .bpw [data-by~="${p}"]`).join(', ') || '.none').forEach((n, i) => keep(n, [{ opacity: 0.15, filter: 'brightness(2.4)' }, { opacity: 1, filter: 'brightness(1.5)', offset: 0.55 }, { opacity: 1, filter: 'none' }], { duration: 520, delay: 60 + i * 70, fill: 'backwards' }));
  }
  // Draws the pane again at the column S.bp.at; with an epic opened whose column that is not, by folding the epic.
  function leave(key) { const cols = B.columns(S.m.designs.find(x => x.id === S.bpOf)); if (S.route.pid && B.colOf(cols, null, S.route.pid).key !== key) nav('design:' + S.bpOf); else go(); }
  // A track opens in place. Its line stays where it is and the drawing opens under it, while the other tracks fold
  // to thin lines; and it folds back the same way. `was` is each track's height before, and the drawing's.
  const rowsNow = () => Object.fromEntries([...left.querySelectorAll('.btr')].map(n => [n.dataset.sheet, n.offsetHeight]).concat([['', (left.querySelector('.bpanel') || {}).offsetHeight || 0]]));
  function regrow(was) {
    for (const n of left.querySelectorAll('.btr')) { const h = was[n.dataset.sheet]; if (h && Math.abs(h - n.offsetHeight) > 1) anim(n, [{ height: h + 'px', overflow: 'hidden' }, { height: n.offsetHeight + 'px', overflow: 'hidden' }], { duration: 380 }); }
    const panel = left.querySelector('.bpanel'), opened = left.querySelector('.btr.open');
    if (panel && !was['']) anim(panel, [{ height: '0px', opacity: 0 }, { height: panel.offsetHeight + 'px', opacity: 1 }], { duration: 380 });
    // folded back: the room the drawing had closes under the track it belonged to
    if (!panel && was[''] && S.bp.sheet) { const row = left.querySelector(`.btr[data-sheet="${S.bp.sheet}"]`); if (row) anim(row, [{ marginBottom: was[''] + 'px' }, { marginBottom: '0px' }], { duration: 380 }); }
    if (opened) opened.scrollIntoView({ block: 'nearest' });
  }
  // The slate fills its pane. Whatever height the graph and the tracks do not need is shared among the tracks: a
  // track with a close-up takes three shares, and its close-up grows with it; with today or the goal chosen each
  // takes two, and its sheet there grows; a thin track takes one. Its line stays through the middle of what it
  // holds. With more tracks than fit, each keeps its least height and the slate scrolls. A design with no
  // blueprints is its graph, as tall as the pane. The foot of the last thing on the slate is kept clear for what
  // floats over it: the controls at the foot of the tracks' names, and a change outside the contract.
  function fill(pane) {
    const slate = pane.querySelector('.bov');
    if (!slate) return;
    const inn = slate.firstElementChild, graph = inn.querySelector('.bgh'), rows = [...inn.querySelectorAll('.btr')], panel = inn.querySelector('.bpanel'), foot = pane.querySelector('.cfoot'), ban = pane.querySelector('.strays');
    for (const [k, q] of [['--tl', '.bcorner'], ['--tw', '.bgh > .k-today'], ['--gw', '.bgh > .k-goal']]) pane.style.setProperty(k, graph.querySelector(q).offsetWidth + 'px');
    if (!rows.length) { graph.style.minHeight = slate.clientHeight - 8 + 'px'; return; }
    // an opened drawing is never cut: where what it holds is taller than the sheet says, its box is that tall
    for (const v of panel ? panel.querySelectorAll('.bpw > .bpv') : []) { const a = v.firstElementChild, need = Math.ceil(a.scrollHeight * +panel.dataset.z); if (need > v.offsetHeight + 1) v.style.height = need + 'px'; }
    const last = inn.lastElementChild, clear = () => { const keep = Math.max(foot ? foot.offsetHeight - 10 : 0, ban ? ban.offsetHeight + 16 : 0); last.style.setProperty('--foot', keep + 'px'); return keep; };
    last.classList.add('last');
    if (ban) ban.classList.remove('pill');
    let keep = clear();
    // on a slate longer than its pane a change outside the contract is its label, until he opens it
    if (ban && !S.bp.ban && inn.offsetHeight > slate.clientHeight) { ban.classList.add('pill'); keep = clear(); }
    const share = r => (r.matches('.fold, .open') ? 1 : r.matches('.ends') ? 2 : 3), free = slate.clientHeight - inn.offsetHeight, all = rows.reduce((n, r) => n + share(r), 0);
    if (free > 0 && !panel) for (const [r, h] of rows.map(r => [r, r.offsetHeight])) r.style.minHeight = h + (free * share(r)) / all + 'px';
    for (const r of rows) {
      const crop = r.querySelector('.bst:not(.shd):not(.end) > .bcrop'), h = r.offsetHeight - (r === last ? keep : 0), end = r.matches('.ends') && r.querySelector('.bst.end.on .bcrop');
      if (crop) r.style.setProperty('--ly', crop.parentElement.offsetTop + crop.offsetTop + crop.offsetHeight / 2 + 'px');
      else if (r.matches('.fold, .ends')) r.style.setProperty('--ly', h / 2 + 'px');
      // the chosen end's sheet is as large as its pillar's width and its track's height allow
      if (end && end.querySelector('.bpa')) { const a = end.querySelector('.bpa'); r.style.setProperty(end.closest('.k-goal') ? '--gh' : '--eh', Math.max(40, Math.min(h - 14, ((end.clientWidth - 4) * a.offsetHeight) / a.offsetWidth + 6)) + 'px'); }
    }
  }
  // The scale an opened drawing has room for: what it is drawn at, and as much more as the height left under the
  // slate allows, up to the pane's width. Nothing, when it is already that.
  function roomFor(pane) {
    const panel = pane.querySelector('.bpanel[data-z]'), slate = pane.querySelector('.bov');
    if (!panel || S.bp.zoom || S.bp.checking) return 0;
    const z0 = +panel.dataset.z, z = Math.min(+panel.dataset.most, z0 + (slate.clientHeight - slate.firstElementChild.offsetHeight) / +panel.dataset.h);
    return z > z0 + 0.02 ? z : 0;
  }
  // Every station and both ends of a track hold the sheet drawn whole, moved and scaled to what the box is for. A
  // close-up shows what its epics changed, never smaller than half size so the words stay readable; with more than
  // fits, it shows the first of it. A shadow shows all of the change, as small as that takes. An end shows the whole
  // sheet. In a close-up or a shadow, what those epics did not change is faint, so the change is what is seen.
  function fitStations(root) {
    for (const c of root.querySelectorAll('.bcrop')) {
      const v = c.querySelector('.bpv');
      if (!v) continue; // a goal nothing shows has no sheet
      const a = v.firstElementChild.getBoundingClientRect(), W = c.clientWidth, H = c.clientHeight, mini = c.matches('.mini');
      const own = c.dataset.fit ? c.dataset.fit.split(' ').flatMap(p => [...v.querySelectorAll(`[data-by~="${p}"]`)]) : [], hits = own.map(n => n.getBoundingClientRect()).filter(q => q.width);
      for (const n of v.querySelectorAll('.rg')) n.classList.toggle('unch', hits.length > 0 && !own.includes(n)); // an epic that only takes something away leaves the place as it is
      const x0 = hits.length ? Math.min(...hits.map(q => q.left)) - a.left : 0, y0 = hits.length ? Math.min(...hits.map(q => q.top)) - a.top : 0;
      const w = hits.length ? Math.max(...hits.map(q => q.right)) - a.left - x0 : v.offsetWidth, h = hits.length ? Math.max(...hits.map(q => q.bottom)) - a.top - y0 : v.offsetHeight;
      const pad = mini || !hits.length ? 2 : 6, fit = Math.min((W - 2 * pad) / w, (H - 2 * pad) / h), k = !hits.length ? fit : mini ? Math.min(0.5, fit) : Math.min(1.5, Math.max(0.5, fit)); // a close-up with room is drawn up to half as large again
      v.style.transform = `translate(${(w * k > W - 2 * pad ? pad : (W - w * k) / 2) - x0 * k}px, ${(h * k > H - 2 * pad ? pad : (H - h * k) / 2) - y0 * k}px) scale(${k.toFixed(3)})`;
      c.classList.toggle('more', w * k > W - pad);
    }
  }
  // The epic graph's arrows: from each epic to every epic that starts after it. Solid once the earlier one has
  // landed; dashed while it has not, which is what the later one is waiting on. A folded group stands for its
  // epics: an arrow to or from one of them is drawn to the group, once, and none is drawn inside it. In a design
  // compressed to fit, only the arrows into epics that have not landed stand: what a landed epic started after is
  // history, and its arrows are drawn only while it or one of them is pointed at.
  function wire(root) {
    for (const g of root.querySelectorAll('.bgh')) {
      const svg = g.querySelector('.bwires'), o = g.getBoundingClientRect(), end = n => n.closest('.k-group') || n, ends = [...new Set([...g.querySelectorAll('.bn')].map(end))];
      // a group's column runs the band's height; its arrows meet what is written in it
      const box = n => { const q = n.getBoundingClientRect(), b = n.matches('.k-group') ? n.lastElementChild.getBoundingClientRect().bottom + 4 : q.bottom; return { l: q.left - o.left, r: q.right - o.left, t: q.top - o.top, b: b - o.top, y: q.top - o.top + Math.min((b - q.top) / 2, 22) }; };
      const arrows = new Map();
      for (const n of g.querySelectorAll('.bn')) for (const id of n.dataset.after.split(' ').filter(Boolean)) {
        const from = g.querySelector(`.bn[data-pid="${id}"]`), a = end(from), b = end(n);
        if (a === b) continue;
        const k = ends.indexOf(a) + '>' + ends.indexOf(b), w = arrows.get(k) || { a, b, ids: [[], []], open: false, old: g.matches('.many') && n.matches('.s-done'), hue: from.style.getPropertyValue('--t') };
        w.ids[0].push(id); w.ids[1].push(n.dataset.pid); w.open = w.open || !from.matches('.s-done'); arrows.set(k, w);
      }
      const lanes = []; // the arrows that leave one node for others past its neighbours share a lane under them
      svg.setAttribute('width', g.scrollWidth); svg.setAttribute('height', g.offsetHeight);
      svg.innerHTML = '<defs><marker id="warrow" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0.5L7.5 4L0 7.5z" fill="context-stroke"/></marker></defs>' + [...arrows.values()].map(w => {
        const a = box(w.a), b = box(w.b), between = ends.map(box).filter(q => q.l > a.r && q.r < b.l);
        // in one column: round the left. With nodes between: under them, on its node's lane. Otherwise straight across.
        const lane = between.length && !w.old ? (lanes.includes(w.a) ? lanes.indexOf(w.a) : lanes.push(w.a) - 1) : 0;
        const d = b.l < a.r + 8 ? `M${a.l} ${a.y}C${a.l - 18} ${a.y} ${b.l - 20} ${b.y} ${b.l - 2} ${b.y}`
          : between.length && !w.old ? ((y, x) => `M${a.r} ${a.y + 8}h${5 + (lane % 3) * 2}V${y}H${x}V${b.y + 6}H${b.l - 2}`)(Math.max(a.b, ...between.map(q => q.b)) + 7 + 5 * lane, b.l - 6 - 3 * (lane % 3))
            : (dx => `M${a.r} ${a.y}C${a.r + dx} ${a.y} ${b.l - 2 - dx} ${b.y} ${b.l - 2} ${b.y}`)(Math.max(10, (b.l - a.r) / 2));
        return `<path class="wire${w.open ? ' dashed' : ''}${w.old ? ' old' : ''}" data-a="${w.ids[0].join(' ')}" data-b="${w.ids[1].join(' ')}" style="--t:${w.hue}" marker-end="url(#warrow)" d="${d}"/>`;
      }).join('');
      g.style.setProperty('--lanes', `${lanes.length ? 8 + 5 * lanes.length : 0}px`); // room under the nodes for those lanes, in every column
    }
  }
  // An epic's node, its arrows and the stations it adds light together, from the node or from a station.
  function lightEpics(from) {
    for (const bov of app.querySelectorAll('.bov')) {
      const pids = from && bov.contains(from) ? (from.dataset.pid || from.dataset.pids).split(' ') : [], has = n => (n.dataset.pid || n.dataset.pids || `${n.dataset.a} ${n.dataset.b}`).split(' ').some(p => pids.includes(p));
      bov.classList.toggle('tracing', pids.length > 0);
      for (const n of bov.querySelectorAll('.bn, .bst[data-pids], .tnum[data-pid], .wire')) n.classList.toggle('lit', pids.length > 0 && has(n));
      // the epics at the other end of its arrows stay in view, a little quieter
      const ends = [...bov.querySelectorAll('.wire.lit')].flatMap(w => `${w.dataset.a} ${w.dataset.b}`.split(' ')); for (const n of bov.querySelectorAll('.bn')) n.classList.toggle('near', ends.includes(n.dataset.pid) && !n.classList.contains('lit'));
    }
  }
  // A part lands: what it poured sets. A sheen crosses each of its regions as the wash turns solid; on the
  // field its cell turns to metal, and a pulse goes home along its rods and closes its segment of the rim.
  function sheen(pid) { across(`.bpanel [data-by~="${pid}"]`).forEach((n, i) => keep(n, [{ filter: 'brightness(1) saturate(.6)' }, { filter: 'brightness(2.2) saturate(1.2)', offset: 0.4 }, { filter: 'none' }], { duration: 640, delay: 200 + i * 70, fill: 'backwards' })); }
  function lands(pid) {
    const { d } = F.partOf(S.m, pid), cell = piece(pid);
    sheen(pid);
    for (const st of left.querySelectorAll(`.bst[data-pids~="${pid}"], .bn[data-pid="${pid}"]`)) keep(st, [{ filter: 'brightness(2.2)' }, { filter: 'none' }], { duration: 700, fill: 'backwards' });
    // it was the last: the design has folded its parts into its rim, and only the plate answers
    if (!cell) return void pulse(d.id, 'design', { cls: 'gold', delay: 300 });
    keep(cell.firstElementChild, [{ color: '#fff' }, {}], { duration: 520, fill: 'backwards' });
    keep(cell.querySelector('.tin'), [{ fill: '#fff' }, {}], { duration: 520, fill: 'backwards' });
    pulse(pid, 'part', { cls: 'gold' });
    run(pid, 'homing', { duration: 700, delay: 300 });
    for (const a of piece(d.id).querySelectorAll('.pa')) keep(a, [{ filter: 'brightness(2)' }, { filter: 'none' }], { duration: 420, delay: 1000, fill: 'backwards' });
    pulse(d.id, 'design', { cls: 'gold', delay: 1000 });
  }

  // ------------------------------------------------------------------ presses outside the plate
  // What he typed becomes a design's title and sigil. In the product the conversation's model chooses both.
  const DO = {
    place: (at, more) => { popAt(at, more); nav('new:' + at.join(',')); },
    popmode: mode => { S.pop.mode = mode; go(); },
    sym: k => { S.pop.sym = k || null; S.focus = `[data-do="sym:${k}"]`; go(); },
    hue: i => { S.pop.hue = i === '' ? null : +i; S.focus = `[data-do="hue:${i}"]`; go(); },
    // A model drafts a title and a description from what he typed. This wireframe has a draft for one line of
    // each kind; for anything else it keeps his words as the title and leaves the description for him.
    draft: () => {
      const o = S.pop, t = o.mode === 'conv' ? W.TYPED_CONV : W.TYPED, hit = o.text.trim() === t.text;
      Object.assign(o, { step: 'draft', title: hit ? t.title || t.nm : o.text.trim(), desc: hit ? t.now || t.why : '' });
      S.focus = hit ? '[data-do="create"]' : '.de';
      go();
    },
    // Nothing is created without a title and a description.
    create: () => {
      const o = S.pop, m = S.m, at = S.route.pop, title = o.title.trim(), desc = o.desc.trim(), n = ++S.made;
      if (!title || !desc) return;
      if (o.mode === 'design') {
        const did = 'b' + n, c = m.convos.find(k => k.id === o.cid), before = S.talks[o.cid] || W.TRANSCRIPT[o.cid] || [];
        const d = { id: did, conv: o.cid, nm: title, why: desc, sig: title === W.TYPED.nm ? W.TYPED.sig : A.sigilFor(title), inv: true };
        d.at = F.settle({ ...m, designs: [...m.designs, { ...d, at, parts: [] }] }, { [did]: at })[did];
        commit(`“${title}” created.`, () => { S.ed.designs.push({ ...d, project: S.route.project }); S.talks[o.cid] = [...before, { who: 'you', text: o.text, inv: true }, { who: 'tool', text: `design_create · ${title}` }]; }, () => born(did, 200));
        S.pop = null;
        return void (location.hash = hashOf({ did, cid: S.route.cid === c.id ? c.id : null }));
      }
      const id = 'n' + n, c = { id, code: sealOf(m, o), label: title, title, now: desc, state: 'working', host: 'ultraviolet', inv: true };
      c.at = F.settle({ ...m, convos: [...m.convos, { ...c, at }] }, { [id]: at })[id];
      commit(`${codeOf(c).name} started.`, () => { S.ed.convos.push({ ...c, project: S.route.project }); if (o.about) S.ed.conv[o.about] = id; S.talks[id] = o.text ? [{ who: 'you', text: o.text, inv: true }] : []; }, () => { appear(id); if (o.about) tieFx(o.about, 500); });
      S.pop = null;
      location.hash = hashOf({ did: o.about, cid: id });
    },
    // A design with no conversation: one is started for it, set beside it. It too needs a title and a description.
    begin: did => { const d = S.m.designs.find(x => x.id === did); DO.place(F.add(d.at, [1, -3]), { mode: 'conv', step: 'draft', about: did, title: d.nm, desc: `A conversation to turn “${d.nm}” into contracts.` }); },
    help: () => { Object.assign(S, { help: !S.help, headMore: false }); go(); },
    // In a conversation: a tool line or a run opens and folds; a long result shows all of itself; the head's More
    // opens; the meters hide and show; "Ask about this" opens the conversation with the piece attached to what he
    // says, and the tag's cross takes it off.
    unfold: (cid, at) => { const key = `${cid}:${at}`, it = at.split('.').reduce((x, i, n) => (n ? x.calls[i] : (S.talks[S.route.cid] || W.TRANSCRIPT[S.route.cid])[i]), null); S.unfold[key] = !(key in S.unfold ? S.unfold[key] : it.open); go(); },
    showall: (cid, at) => { S.showall[`${cid}:${at}`] = !S.showall[`${cid}:${at}`]; go(); },
    more: () => { S.headMore = !S.headMore; go(); },
    foldhead: () => { if (S.headMore) { S.headMore = false; go(); } fold(!S.headFold); },
    askabout: (cid, id) => { S.about = { cid, id }; nav('conv:' + cid); if (S.route.cid === cid) go(); },
    unabout: () => { S.about = null; go(); },
    // He answers a conversation's question with one of its options: the option is what he says.
    reply: (cid, n) => { const said = S.talks[cid] || W.TRANSCRIPT[cid], ask = said.find(x => x.k === 'ask'); commit('Answered.', () => { S.talks[cid] = [...said.filter(x => x !== ask), { k: 'you', text: ask.options[n][0] }]; }); },
    // A reading arrives from each machine: every meter on screen moves to it.
    tick: () => {
      P.tick();
      for (const e of app.querySelectorAll('[data-meter]')) {
        const [host, i] = e.dataset.meter.split(':'), r = P.readings(host)[i];
        e.className = `meter s${+i + 1}${r.level}`; e.querySelector('s').style.width = r.v + '%'; e.querySelector('b').firstChild.textContent = r.text; e.querySelector('polyline').setAttribute('points', r.pts);
      }
      for (const e of app.querySelectorAll('[data-red]')) { const [host, i] = e.dataset.red.split(':'), r = P.readings(host)[i]; e.hidden = r.level !== ' crit'; e.querySelector('b').textContent = r.text; }
    },
    // A beam's marker at the field's edge: the camera goes to the piece it stands for, and the beam follows.
    flyto: (kind, id) => {
      const at = kind === 'seal' ? S.m.convos.find(c => c.id === id).at : kind === 'design' ? S.m.designs.find(d => d.id === id).at : (h => F.add(h.d.at, h.p.rel))(F.partOf(S.m, id));
      const [fx, fy] = F.px(at), cam = { ...V.cam(), fx, fy, cx: S.rc.x + S.rc.w / 2, cy: S.rc.y + S.rc.h / 2 };
      V.to(cam, 520);
    },
    // Each side closes by itself.
    closeleft: () => nav('left'),
    closeright: () => (S.route.full ? DO.bptalk() : nav('right')), // over the whole window it folds to its chip
    // Out of work, back to the field, with the camera on the piece that was open.
    field: () => { const r = S.route; S.backTo = r.pid || r.did || r.cid; nav('field'); },
    // A piece named in another conversation's transcript is looked at from its chip: a card under the chip, which
    // the same chip, its cross, Esc or a press anywhere else puts away.
    card: id => { const b = S.pressed; S.card = id && !(S.card && S.card.id === id) ? { id, x: b.left, y: b.bottom, h: b.height } : null; go(); },
    // What is being built folds and opens under the project card. Beside a pane it is his to open, and folds again when he moves on.
    list: mode => { if (S.route.lpx || S.route.rw) S.peek = mode === 'off' ? null : mode; else { S.list = mode; S.fieldCam = null; } go(); },
    // The project card opens to every project. Another project's field is not drawn in this wireframe.
    projects: () => { S.projects = !S.projects; go(); },
    // Another project: its field takes this one's place. The stage draws back and the new field comes forward
    // from a little way off; the card at the corner changes to the new project. A project this wireframe has no
    // field for says so.
    project: name => {
      if (name !== 'orrery' && !(name in W.FIELDS)) { Object.assign(S, { projects: false, hud: `<b>${name}</b>not drawn in this wireframe` }); return go(); }
      Object.assign(S, { projects: false, toast: null, fx: () => {
        anim(stage, [{ opacity: 0, transform: 'scale(.9)' }, { opacity: 1, transform: 'none' }], { duration: 560 });
        anim(over.querySelector('.pcard .phead'), [{ opacity: 0, transform: 'translateY(-8px)' }, { opacity: 1, transform: 'none' }], { duration: 360, delay: 180 });
      } });
      location.hash = name === 'orrery' ? 'field' : `p:${name}/field`;
    },
    land, undo,
    cancel: () => { Object.assign(S, { confirm: null, menu: null }); go(); },
    find: () => { Object.assign(S, { find: { q: '' }, menu: null, since: false }); go(); },
    // The centre answers: each change is replayed on the plate in turn, one pulse each, and told beside it.
    since: () => {
      Object.assign(S, { since: true, fx: () => S.m.since.events.forEach((e, i) => { const hit = F.partOf(S.m, e.id), kind = S.m.convos.some(c => c.id === e.id) ? 'seal' : hit ? 'part' : 'design'; pulse(piece(e.id, kind) ? e.id : hit.d.id, piece(e.id, kind) ? kind : 'design', { delay: 300 + i * 620, cls: 'tell' }); anim(over.querySelector(`.since [data-turn="${i}"]`), [{ opacity: 0 }, { opacity: 1 }], { duration: 300, delay: 300 + i * 620 }); }) });
      if (S.route.path === hashOf({})) go(); else { S.keep = 'since'; nav('field'); }
    },
    // A real move arrives for a part: it warms, and pulses once.
    beat: (pid, holder = 'someone') => { S.ed.beats[pid] = holder; Object.assign(S, { dirty: true, fx: () => pulse(pid, 'part') }); go(); },
    // "Let's begin." Accepting a proposal starts all of it: quicksilver pours down the rods into every mould, in
    // start order. The first part is building at once; the rest stand ready behind it.
    accept: () => commit('Started.', () => { S.ed.accepted = true; }, () => {
      for (const p of S.m.designs.find(d => d.id === REPLAY[S.variant][0]).parts) { run(p.id, 'pour', { duration: 620, delay: p.tier * 420 }); keep(piece(p.id).firstElementChild, [{ opacity: 0.25 }, { opacity: 1 }], { duration: 360, delay: 360 + p.tier * 420 }); pulse(p.id, 'part', { delay: 520 + p.tier * 420 }); }
    }),
    // ---- in the blueprints
    // A station, a track's end or its name opens that track in place, at that column; Esc, or "Fold it back",
    // folds it. The key of a column may hold a colon, so it is joined again here.
    // With an epic opened, a station in another epic's column folds that epic as it opens the track.
    bpcell: (id, ...at) => { const was = rowsNow(), opened = S.bp.open, key = at.join(':'); Object.assign(S.bp, { sheet: id, at: key, open: true, pin: null, note: null }); S.fx = () => { if (!opened || was[id] !== left.querySelector(`.btr[data-sheet="${id}"]`).offsetHeight) regrow(was); arrive(); }; leave(key); },
    // The design's epics and blueprints take the whole window, or give it back to the layout he came from.
    bpfull: () => { Object.assign(S.bp, { full: !S.bp.full, talk: false, pan: null }); go(); },
    // In the whole window the design's conversation opens over the slate's right edge, with its header folded and the cursor in its composer, and folds back to its chip.
    bptalk: () => { S.bp.talk = !S.bp.talk; if (S.bp.talk) { S.headFold = true; S.focus = '.composer input'; } go(); },
    // A change outside the contract, where it stands as its label alone, opens and closes.
    // The field's lenses (machines, spend, detail on every piece) are buttons in its corner, pressed on and pressed off.
    lens: which => { if (which === 'detail') S.detail = !S.detail; else S.lens = S.lens === which ? null : which; go(); },
    bpban: () => { S.bp.ban = !S.bp.ban; go(); },
    // The contract, in words, over the window.
    bpcon: () => { S.bp.con = !S.bp.con; S.retitle = null; go(); },
    bpclose: () => { const was = rowsNow(); Object.assign(S.bp, { open: false, pin: null, note: null, checking: false }); S.fx = () => regrow(was); go(); },
    bpzoom: () => { S.bp.zoom = !S.bp.zoom; go(); },
    bplooks: () => { S.bp.looks = !S.bp.looks; go(); },
    // The drafter's own pictures and the judge's notes on a sheet; and the sheet as a full-size picture.
    bpcheck: () => { S.bp.checking = !S.bp.checking; go(); },
    bppic: () => { S.bp.pic = !S.bp.pic; go(); },
    bprev: n => { Object.assign(S.bp, { rev: +n, fresh: null }); go(); },
    // A column he presses, or a step to the column beside it (the arrow keys, while the timeline has the focus).
    // The column he arrives at shows what its epics add.
    // Choosing another column while an epic is opened folds the epic.
    bpat: (...k) => { S.bp.at = k.join(':'); S.fx = arrive; leave(S.bp.at); },
    // A bubble at an edge of the window scrolls the road that way, by most of a window.
    bppan: by => { const slate = left.querySelector('.bov'), { l, r } = road(slate); slate.scrollLeft = +by > 0 ? panTo(slate, slate.scrollLeft + (r - l) * 0.8) : Math.max(0, ...steps(slate).map(c => c.offsetLeft - l).filter(x => x <= slate.scrollLeft - (r - l) * 0.8), 0); },
    // A folded group of landings, or of the plan's later layers, opens into its columns, and folds again.
    bpunfold: (...k) => { const key = k.join(':'), on = S.bp.unfold.includes(key); S.bp.unfold = on ? S.bp.unfold.filter(x => x !== key) : [...S.bp.unfold, key]; S.bp.pan = null; S.fx = () => reveal(left.querySelector(`.bch[data-group="${key}"]`)); go(); },
    bpstep: by => { const cols = B.columns(S.m.designs.find(x => x.id === S.bpOf)), i = cols.indexOf(B.colOf(cols, S.bp.at, S.route.pid)); DO.bpat(cols[Math.max(0, Math.min(cols.length - 1, i + +by))].key); },
    // A pin he picks takes what he says about it. With its conversation open, the pin goes into what he is
    // writing there; otherwise a note opens on the pin.
    bppin: n => {
      const on = S.bp.pin === +n;
      Object.assign(S.bp, { pin: on ? null : +n, note: on || S.route.cid ? null : { pin: +n, text: '' } });
      if (!on && S.route.cid) S.about = { cid: S.route.cid, id: S.bpOf, pin: +n };
      S.focus = on ? null : S.route.cid ? '.composer input' : '.pnotebox textarea';
      go();
    },
    bpnote: () => { Object.assign(S.bp, { note: null, pin: null }); go(); },
    // What he said is sent. Before acceptance it is written into the contract as his words and its conversation
    // revises the drawing; after, the planner is told, naming the pin.
    bpsay: (text = S.bp.note.text) => {
      const d = S.m.designs.find(x => x.id === S.bpOf), pin = B.of(d).pins.find(p => p.n === S.bp.pin), offer = d.parts.some(q => q.st === 'mould'), sh = B.of(d).sheets.find(x => x.id === pin.sheet), no = B.pinNo(d, pin.n, offer ? Math.min(S.bp.rev, S.ed.bp.made) : 9);
      if (!offer) return commit(`Sent to the planner, about pin ${no}.`, () => { Object.assign(S.bp, { note: null, pin: null }); });
      commit('', () => {
        S.talks[d.conv] = [...(S.talks[d.conv] || W.TRANSCRIPT[d.conv] || []), { k: 'you', t: 'now', text, pin: `pin ${no} · ${sh.nm}`, inv: true }, { k: 'reply', t: 'now', md: sh.revs[1], inv: true }, { k: 'art', design: d.id, sheet: sh.id, rev: 2 }];
        S.ed.bp.made = 2; Object.assign(S.bp, { note: null, pin: null, rev: 2, sheet: sh.id, open: true, fresh: sh.id, at: null }); S.about = null; S.draft[d.conv] = '';
      }, redraft);
    },
    // An artifact in the conversation opens at the left, at that revision.
    bpopen: (did, sheet, rev) => { nav('design:' + did); Object.assign(S.bp, { sheet, rev: +rev, open: true }); S.bpOf = did; go(); },
    // What he rules on a change outside the contract: the planner undoes it, or it becomes a blueprint of its own.
    bpstray: (k, what) => commit(what === 'fix' ? 'Handed to the planner to put back.' : 'Kept. It’s a side-effect blueprint now.', () => { S.ed.bp.strays[k] = what; if (what === 'keep') Object.assign(S.bp, { sheet: k, open: true, fresh: k }); }),
    // The model's offer for a goal with nothing to show: he takes it, or drops the goal.
    bpoffer: i => { const d = S.m.designs.find(x => x.id === S.bpOf), to = B.of(d).sheets.find(x => x.kind === 'none').to; commit(+i ? 'Goal dropped.' : `Added to “${B.of(d).sheets.find(x => x.id === to).nm}”.`, () => { Object.assign(S.ed.bp, { made: 2, dropped: !!+i }); Object.assign(S.bp, { rev: 2, sheet: to, open: !+i, fresh: +i ? null : to, at: null }); }, +i ? null : redraft); },
    // Work arrives. A batch passes: its changes pour into the blueprints. A part lands: its colour sets.
    bppour: pid => { S.ed.batch.push(pid); Object.assign(S, { dirty: true, fx: () => pour(pid) }); S.bp.at = null; go(); },
    bpland: pid => { S.ed.landed.push(pid); Object.assign(S, { dirty: true, fx: () => lands(pid) }); S.bp.at = null; go(); },
    // A choice is carried out: the peach drains, the part pulses once, the band is gone, and the work goes on.
    choose: (pid, i) => {
      const { d, p } = F.partOf(S.m, pid), ch = F.askOf(p).choices[i], said = S.talks[d.conv] || W.NEEDS.talk;
      commit(ch.done, () => { S.ed.answered[pid] = +i; S.talks[d.conv] = [...said, { who: 'you', text: ch.act }, { who: 'it', text: ch.done, inv: true }]; }, () => {
        keep(piece(pid).querySelector('.pl'), [{ fill: '#fab387', stroke: '#ffd3b4' }, {}], { duration: 620, fill: 'backwards' });
        pulse(pid, 'part');
      });
    },
    // A title he writes is his. An empty one hands the title back to the model.
    retitle: id => { S.retitle = id; go(); },
    titled: (id, text = over.parentElement.querySelector('.retitle .inp').value.trim()) => { S.retitle = null; commit(text ? 'Renamed.' : 'Handed back.', () => { if (text) S.ed.titles[id] = text; else delete S.ed.titles[id]; }); },
    // The menu: everything a drag does, without dragging.
    open: (kind, id) => { S.menu = null; nav((kind === 'seal' ? 'conv:' : kind === 'part' ? 'epic:' : 'design:') + id); },
    tieto: id => { S.menu = { kind: 'design', id, tying: true }; go(); },
    tieask: askTie,
    tieyes: () => { const { did, cid } = S.confirm, d = S.m.designs.find(x => x.id === did), to = codeOf(S.m.convos.find(c => c.id === cid)); commit(`“${d.nm}” tied to ${to.name}.`, () => { S.ed.conv[did] = cid; }, () => tieFx(did)); },
    untie,
    // A cluster's name is his to change, and its colour. With no name given, the naming goes back to the model.
    cname: (key, name = over.querySelector('.cmenu .inp').value) => { const k = S.m.clusters.find(c => c.key === key), u = k.units[0].id; commit(name ? `Renamed “${name}”.` : 'Handed back.', () => { S.ed.cname[u] = { ...S.ed.cname[u], name: name || undefined }; }); },
    chue: (key, hue) => { const u = S.m.clusters.find(c => c.key === key).units[0].id; commit('Recoloured.', () => { S.ed.cname[u] = { ...S.ed.cname[u], hue }; }); S.cmenu = { key }; go(); },
    // A cluster moved without a pointer: one step each press, everything in it together, with Undo.
    cmove: (key, dq, dr) => { const drop = F.settle(S.m, Object.fromEntries(carriedBy('cluster', key).map(x => [x.id, F.add(x.at, [+dq, +dr])]))); settle('cluster', key, drop); S.cmenu = { key: (S.m.clusters.find(c => c.has.has(Object.keys(drop)[0])) || { key }).key }; go(); },
    cpick: key => { S.cmenu = { key, adding: true }; go(); },
    // Filing by hand: a conversation, alone, or an unattached design, is set down inside the cluster.
    cadd: (key, id) => {
      const k = S.m.clusters.find(c => c.key === key), c = S.m.convos.find(x => x.id === id), who = [c || S.m.designs.find(d => d.id === id)], drop = F.join(S.m, k, who);
      commit(`${c ? codeOf(c).name : who[0].nm} put in ${k.name.replace(/<.*$/, '')}.`, () => Object.assign(S.ed.at, drop));
    },
    // Reorganize: a model proposes; he accepts all of it, some of it, or none. Each acceptance is one undoable move.
    // Reorganize takes the left side: a part or design open there closes first.
    reorg: () => { S.toast = null; if (S.route.pid || S.route.did) { S.keep = 'reorg'; return nav('left'); } S.reorg = { done: [] }; go(); },
    raccept: id => { const p = W.REORG.find(x => x.id === id), drop = F.settle(S.m, p.moves); S.reorg.done.push(id); remember(); S.undo[S.undo.length - 1] = JSON.stringify({ ...JSON.parse(S.undo[S.undo.length - 1]), reorg: id }); Object.assign(S.ed.at, drop); Object.assign(S, { dirty: true, toast: `Moved into ${p.name}.` }); go(); },
    rskip: id => { S.reorg.done.push(id); go(); },
    rnone: () => { S.reorg = null; go(); },
  };
  app.addEventListener('click', e => {
    const t = e.target.closest('[data-go], [data-do]');
    if (S.card && !e.target.closest('.peekc, .pchip.look')) { S.card = null; if (!t) go(); } // and the card of a piece he was looking at
    if (t) S.pressed = t.getBoundingClientRect();
    if (!t || t.closest('.stage') || (t.matches('.bcon') && e.target.closest('.bconc'))) return; // a press inside the contract leaves it open
    if (t.dataset.go) nav(t.dataset.go); else { const [name, ...args] = t.dataset.do.split(':'); DO[name](...args); }
  });
  app.addEventListener('input', e => {
    if (e.target.matches('.pop .inp')) { // the button wakes when what it needs is there
      const o = S.pop, t = e.target;
      o[t.matches('.ask') ? 'text' : t.matches('.ti') ? 'title' : 'desc'] = t.value;
      t.classList.toggle('need', !t.matches('.ask') && !t.value.trim());
      const b = over.querySelector('.pop .primary'); b.disabled = o.step === 'draft' ? !(o.title.trim() && o.desc.trim()) : !o.text.trim();
    }
    if (e.target.matches('.pnotebox textarea')) { S.bp.note.text = e.target.value; left.querySelector('.pnotebox .primary').disabled = !e.target.value.trim(); }
    if (e.target.matches('.composer input')) { S.draft[S.route.tcid] = e.target.value; fold(true); } // he starts to type: the header folds
    if (e.target.matches('.find .inp')) { S.find.q = e.target.value; over.querySelector('.find .res').innerHTML = P.found(S.m, S.find.q); }
  });

  // ------------------------------------------------------------------ keys
  // Three keys, and no others. Esc closes what was opened last, or steps back, everywhere. The left and right arrows
  // step the timeline, and only while the timeline itself has the focus (he pressed on it, or tabbed to it).
  // Ctrl+Z undoes his last change, and never while a text field has the focus: there it is the field's own undo.
  // Nothing else is bound, so nothing fires while he types. Inside a text field Enter sends or saves that field,
  // as a field does; on a focused piece or row Enter presses it, as it presses a button.
  window.addEventListener('keydown', e => {
    const field = e.target.matches('input, textarea'), pc = e.target.closest && e.target.closest('.pc');
    if (field) {
      if (e.key === 'Enter' && e.target.matches('.pop input') && !over.querySelector('.pop .primary').disabled) DO[S.pop.step === 'draft' ? 'create' : 'draft']();
      if (e.key === 'Escape' && e.target.closest('.pop')) nav('here');
      if (e.key === 'Enter' && e.target.closest('.retitle')) DO.titled(S.retitle);
      if (e.key === 'Escape' && e.target.closest('.retitle')) { S.retitle = null; go(); }
      if (e.key === 'Enter' && e.target.closest('.cmenu')) DO.cname(S.cmenu.key);
      if (e.key === 'Enter' && e.target.closest('.find')) { const first = over.querySelector('.find .fr[data-go]'); if (first) nav(first.dataset.go); }
      if (e.key === 'Escape' && e.target.matches('.composer input')) e.target.blur();
      if (e.key === 'Escape' && e.target.matches('.pnotebox textarea')) DO.bpnote();
      if (e.key === 'Enter' && e.target.matches('.composer input') && S.about && S.about.pin && e.target.value.trim()) { S.bp.pin = S.about.pin; DO.bpsay(e.target.value.trim()); }
      if (e.key === 'Enter' && !e.shiftKey && e.target.matches('.pnotebox textarea') && e.target.value.trim()) { e.preventDefault(); DO.bpsay(); }
      if (e.key !== 'Escape') return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key === 'z') { e.preventDefault(); return undo(); }
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === 'Enter' && pc) { e.preventDefault(); if (pc.dataset.kind === 'centre') DO.since(); else DO.open(pc.dataset.kind, pc.dataset.id); return; }
    if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && e.target.closest && e.target.closest('.left .bov')) { e.preventDefault(); return DO.bpstep(e.key === 'ArrowLeft' ? -1 : 1); }
    if (e.key !== 'Escape') return;
    if (S.bp.pic) return DO.bppic();
    if (S.bp.con) return DO.bpcon();
    if (S.route.full && S.bp.talk) return DO.bptalk();
    if (S.bp.open && (S.route.pid || S.route.did) && !S.bp.note) return DO.bpclose();
    if (S.help) return DO.help();
    if (S.card) return DO.card();
    if (S.projects) return DO.projects();
    if (S.headMore) return DO.more();
    if (S.menu || S.confirm || S.find || S.since || S.hud || S.toast || S.cmenu || S.reorg || S.lens || S.detail) { Object.assign(S, { menu: null, confirm: null, find: null, since: false, hud: null, toast: null, cmenu: null, reorg: null, lens: null, detail: false }); return go(); }
    // out of a popover; then the left side closes, then the right; and in the field itself, back to the whole of it
    const r = S.route;
    if (r.pid && !r.pop) return nav('design:' + S.bpOf); // an opened epic folds back into its design
    if (S.bp.full) return DO.bpfull(); // the whole window goes back to the layout he came from
    if (r.view === 'field' && !r.pop) { S.fieldCam = null; return go(); }
    if (r.work) return DO.field(); // out of work, back to the field
    nav(r.pop ? 'here' : r.pid || r.did ? 'left' : 'right');
  });
  // The divider between a piece and its conversation is dragged; a double press puts it
  // back at 60 / 40. Each side keeps what it needs to be read: the piece 42% of the window, the conversation 480 px.
  const resize = x => { S.split = Math.max(0.42, Math.min(0.7, 1 - 480 / G.w, x / G.w)); S.resize = true; go(); S.resize = false; };
  divider.addEventListener('pointerdown', e => { e.preventDefault(); divider.setPointerCapture(e.pointerId); divider.classList.add('held'); });
  divider.addEventListener('pointermove', e => { if (divider.hasPointerCapture(e.pointerId)) resize(e.clientX); });
  divider.addEventListener('pointerup', e => { divider.releasePointerCapture(e.pointerId); divider.classList.remove('held'); });
  divider.addEventListener('dblclick', () => resize(0.6 * G.w));
  window.addEventListener('hashchange', go);
  window.addEventListener('resize', () => { S.fieldCam = null; go(); });
  // The page is live: readings arrive, and what is working shows it. ?still holds it, for a picture.
  if (!location.search.includes('still') && !V.calm) { app.dataset.live = '1'; app.classList.add('live'); setInterval(DO.tick, 2600); }
  else { window.TICK = DO.tick; window.MODEL = () => S.m; } // held still, a picture asks for one reading, and the suite reads the model to check the drawings against it
  document.fonts.ready.then(go);
})();
