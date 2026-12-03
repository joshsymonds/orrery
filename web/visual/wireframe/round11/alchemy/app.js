// Round 11, concept "alchemy": routes, panels, gestures, keys and motion. Routes are the hash:
//   #field   and any of these joined by +:   epic:<part> or design:<id> (open at the left)   conv:<id> (open at
//   the right)   new:<q>,<r> (a place pressed)
//   #needs  #accept  #land  #many  #tarnish  #scale   (scenes; what is opened inside one follows a slash)
// Keys: ? opens help for what is on screen; 1 to 0 jump between scenes; Esc closes what was opened last; / finds;
// Space flies to the next part being built; l folds and unfolds Building now; a code's first letters fly to it; Alt,
// h and $ are held for detail, machines and spend; Ctrl+Z undoes.
// This file draws the desk only: the phone is its own view, in ../alchemy-mobile/.
(() => {
  // sigils.js sets A, world.js sets W, field.js sets F, view.js sets V and panels.js sets P; index.html loads them first.
  const { A, W, F, V, P } = window;
  const app = document.getElementById('app');
  const SPRING = 'cubic-bezier(.3,1.5,.5,1)', GOLD = '#d6ba74';
  const SCENES = ['field', 'epic:fleet-skew-engine', 'epic:fleet-skew-engine+conv:d8cfd49a', 'design:hosts-push', 'needs', 'accept', 'land', 'many', 'tarnish', 'scale'];
  const REPLAY = { accept: ['accounts-round9', `a replay · round 9 as proposed on ${W.ACCEPT.when} · 4 contracts, accepted 82 seconds after the link`], land: ['hosts-push', ''], tarnish: ['host-capacity', 'what a failed live check would look like · invented'],
    many: [W.STAGE.id, 'a replay · the contract stage on Nov 23, after v0.86.176 · 12 contracts in start order'] };
  const blank = () => ({ at: {}, conv: {}, convos: [], designs: [], cname: {}, titles: {}, answered: {}, accepted: false, beats: {}, need: false });
  // What he has done in this sitting (ed), and what is open over the field just now.
  const S = { ed: blank(), talks: {}, pop: null, made: 0, undo: [], typed: '', list: 'now', unfold: {}, showall: {}, draft: {} };
  const G = {};
  const el = html => { const t = document.createElement('template'); t.innerHTML = html.trim(); return t.content.firstElementChild; };
  // Motion is absent on request: with reduced motion every change is a cut.
  const anim = (node, frames, o) => node.animate(frames, { fill: 'backwards', easing: V.EASE, ...o, duration: V.calm ? 1 : o.duration, delay: V.calm ? 0 : o.delay || 0 });

  app.innerHTML = A.defs() + '<div class="stage"></div><svg class="trails"></svg><aside class="left"></aside><aside class="right"></aside><div class="over"></div>';
  const [stage, trails, left, right, over] = ['.stage', '.trails', '.left', '.right', '.over'].map(s => app.querySelector(s));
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
    // matched panes are bridged through the field: the cord and rods between the two open pieces become a channel
    const b = S.bridge || { rods: new Set() };
    stage.style.setProperty('--bh', b.hue || 'transparent');
    for (const e of stage.querySelectorAll('.cord')) e.classList.toggle('bridge', e.dataset.cord === b.cord);
    for (const e of stage.querySelectorAll('.rod')) e.classList.toggle('bridge', b.rods.has(e.dataset.rod));
  }
  // Hovering a piece or a row lights it, its lineage and its row. ids: what to light, or null.
  function heat(ids) {
    stage.classList.toggle('hotting', !!ids);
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
    Object.assign(S, { dirty: true, toast: text, fx, menu: null, confirm: null, move: null, cmenu: null });
    go();
  }
  function undo() {
    if (!S.undo.length) return;
    const back = JSON.parse(S.undo.pop());
    if (back.reorg && S.reorg) S.reorg.done = S.reorg.done.filter(id => id !== back.reorg);
    Object.assign(S, { ed: back.ed, talks: back.talks, dirty: true, toast: null, menu: null, confirm: null, cmenu: null });
    go();
  }

  // ------------------------------------------------------------------ routes
  // The left side and the right side are opened and closed apart: a part or a design at the left, a conversation
  // at the right, joined by +. A scene keeps its name in front of what is opened inside it: #many/epic:<part>.
  // #needs is the everyday field with the one thing that needs him standing in it.
  function parse() {
    const raw = location.hash.slice(1) || 'field', [pre, path] = raw.includes('/') ? raw.split('/') : [null, raw], segs = path.split('+').map(x => x.split(':')), scene = pre || (segs[0][0] in REPLAY || ['scale', 'needs'].includes(segs[0][0]) ? segs[0][0] : '');
    const r = { path: raw, scene, need: scene === 'needs', variant: scene && scene !== 'needs' ? scene : 'now' };
    for (const [v, a] of segs) { if (v === 'conv') r.cid = a; if (v === 'epic') r.pid = a; if (v === 'design') r.did = a; if (v === 'new') r.pop = a.split(',').map(Number); }
    r.view = r.pid ? 'epic' : r.did ? 'design' : r.cid ? 'conv' : 'field';
    return r;
  }
  // Places a pane in its side, beside the one it replaces; go() then starts every motion at once.
  function place(host, html, key, width) {
    for (const gone of host.querySelectorAll(':scope > .out')) gone.remove();
    const old = host.firstElementChild;
    if ((old ? old.dataset.key : '') === key) {
      if (!old) return {};
      const neo = el(html), top = old.scrollTop;
      neo.dataset.key = key; neo.style.width = width + 'px';
      old.replaceWith(neo); neo.scrollTop = top;
      return {};
    }
    const neo = html ? el(html) : null;
    if (neo) { neo.dataset.key = key; neo.style.width = width + 'px'; host.append(neo); }
    return { neo, old };
  }
  function enter({ neo, old }, from) {
    if (neo) anim(neo, [{ opacity: 0, transform: `translateX(${from}px)` }, { opacity: 1, transform: 'none' }], { duration: 360, delay: 160 });
    if (old) { old.classList.add('out'); anim(old, [{ opacity: 1 }, { opacity: 0 }], { duration: 200, fill: 'forwards' }).finished.then(() => old.remove()); }
  }
  // A piece's emblem travels between the plate and the head of its pane, so the eye follows what was opened.
  function fly(html, from, to) {
    const ghost = el(`<div class="fly" style="left:${to.left}px;top:${to.top}px;width:${to.width}px;height:${to.height}px">${html}</div>`);
    over.append(ghost);
    anim(ghost, [{ transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width})`, opacity: 0.9 }, { transform: 'none', opacity: 1 }], { duration: 520 }).finished.then(() => ghost.remove());
  }
  // Going somewhere changes one side and leaves the other: epic: and design: open at the left, conv: at the right,
  // new: presses a place; left and right close a side, field closes both, and here drops only a pressed place.
  const hashOf = o => { const segs = [o.pid ? 'epic:' + o.pid : o.did ? 'design:' + o.did : '', o.cid ? 'conv:' + o.cid : '', o.pop ? 'new:' + o.pop.join(',') : ''].filter(Boolean).join('+'), sc = S.route.scene; return sc ? (segs ? `${sc}/${segs}` : sc) : segs || 'field'; };
  const nav = path => {
    const r = S.route, [v, a] = path.split(':'), o = { pid: r.pid, did: r.did, cid: r.cid };
    if (v === 'field') Object.assign(o, { pid: null, did: null, cid: null });
    if (v === 'epic') Object.assign(o, { pid: a, did: null });
    if (v === 'design' || v === 'left') Object.assign(o, { pid: null, did: v === 'design' ? a : null });
    if (v === 'conv' || v === 'right') o.cid = v === 'conv' ? a : null;
    if (v === 'new') o.pop = a.split(',').map(Number);
    location.hash = hashOf(o);
  };
  const kindOf = id => (S.m.convos.some(c => c.id === id) ? 'seal' : S.m.designs.some(d => d.id === id) ? 'design' : 'part');

  function go() {
    const r = parse(), prev = S.route || {}, first = !S.route;
    Object.assign(G, { w: innerWidth, h: innerHeight });
    app.className = `app v-${r.view}${r.variant in REPLAY ? ' replay' : ''}${S.detail ? ' detail' : ''}${S.lens ? ' lens-' + S.lens : ''}${app.dataset.live ? ' live' : ''}`;
    if (G.w < 760) { over.innerHTML = '<div class="narrow card"><b>The phone has its own view.</b><p>It is drawn in <a href="../alchemy-mobile/">alchemy-mobile</a>. This page is the desk.</p></div>'; return; }
    const jump = first || r.scene !== prev.scene, was = S.dirty && !jump && clustersNow();
    S.ed.need = r.need;
    // a view of the whole field stays a view of the whole field when a piece is added or moved
    const all = S.dirty && !jump && S.fieldCam && (w => Math.abs(w.s - S.fieldCam.s) < 1e-4 && Math.abs(w.fx - S.fieldCam.fx) < 0.5 && Math.abs(w.fy - S.fieldCam.fy) < 0.5)(V.fit(F.extent(S.m), S.rc, 1, 20));
    if (jump || S.dirty) S.m = F.build(r.variant, S.ed);
    if (all) S.fieldCam = null;
    const m = S.m;
    // something that was open is no longer there (its making was undone): that side closes
    const there = { pid: r.pid && F.partOf(m, r.pid) ? r.pid : null, did: r.did && m.designs.some(d => d.id === r.did) ? r.did : null, cid: r.cid && m.convos.some(c => c.id === r.cid) ? r.cid : null };
    if (['pid', 'did', 'cid'].some(k => (r[k] || null) !== there[k])) { Object.assign(S, { route: r, variant: r.variant, dirty: true }); location.hash = hashOf(there); return; }
    if (r.pop && !S.pop) popAt(r.pop);
    if (!r.cid || (S.about && S.about.cid !== r.cid)) S.about = null; // what he asked about goes with the conversation he asked
    if (r.cid !== prev.cid) S.headFold = false; // a conversation opens with its whole header
    if (prev.path !== r.path) Object.assign(S, { retitle: null, help: false, headMore: false, projects: false, peek: null, since: S.keep === 'since', find: null, menu: null, confirm: null, cmenu: null, reorg: S.keep === 'reorg' ? { done: [] } : null, hud: S.keep === 'hud' ? S.hud : null, keep: null });
    Object.assign(S, { variant: r.variant, dirty: false, route: r });
    const conv = r.cid && m.convos.find(c => c.id === r.cid), lopen = !!(r.pid || r.did), open = lopen || !!conv, focus = REPLAY[r.variant];

    // what is lit, what is up, what is selected
    const mine = lopen ? kin(m, r.pid || r.did) : conv ? new Set(F.lineage(m, r.cid)) : null;
    // what is open lights everything connected to it; the rest recedes
    S.lit = mine ? new Set([...(lopen ? line(m, r.pid || r.did) : []), ...(conv ? F.lineage(m, r.cid) : [])]) : (S.since ? new Set(W.SINCE.events.flatMap(e => [...kin(m, e.id)])) : focus ? kin(m, focus[0]) : null);
    S.up = mine || (r.variant === 'many' ? S.lit : new Set());
    S.sel = r.pid || r.did || null;
    // The two panes match when what is open at the left is steered by the conversation open at the right.
    const hit = r.pid && F.partOf(m, r.pid), ld = hit ? hit.d : r.did && m.designs.find(d => d.id === r.did), match = !!(ld && conv && ld.conv === r.cid);
    const chain = q => (q ? [q.id, ...chain(q.ups[0])] : []);
    S.bridge = match ? { hue: codeOf(conv).hue, cord: ld.id, rods: new Set(hit ? chain(hit.p) : []) } : null;

    // The two sides. At the left: an opened part or design, or what Reorganize proposes. At the right: a
    // conversation. One pane open takes two thirds of the window and leaves the field a third; both open take a
    // third each, with the field between them. There is no bar: the panes and the field run the window's height.
    const third = Math.round(G.w / 3), wide = G.w - third, lpx = lopen ? (conv ? third : wide) : S.reorg ? 348 : 0, rw = conv ? (lopen ? third : wide) : 0;
    // The project card stands at the field's top left. With no pane open, what is being built folds out under it
    // as he left it, and the field keeps clear of it; beside a pane it is folded unless he opens it.
    const list = lpx || rw ? S.peek || 'off' : S.list, CARD = 340, lw = lpx || (list === 'off' ? 0 : CARD);
    const lhtml = r.pid ? P.work(m, r.pid, S.retitle, conv && r.cid) : r.did ? P.design(m, r.did, S.retitle, conv && r.cid) : S.reorg ? P.reorg(m, pending()) : '';
    const typing = document.activeElement && document.activeElement.matches('.composer input');
    const rhtml = conv ? P.talk(m, r.cid, { about: S.about && S.about.id, turns: S.talks[r.cid], edit: S.retitle, narrow: lopen, left: ld && { did: ld.id, part: !!hit }, fold: S.headFold, more: S.headMore, open: S.unfold, all: S.showall, draft: S.draft[r.cid] }) : '';
    // what was said keeps its place when its pane is drawn again, and a conversation just opened is at its newest
    const said = right.querySelector('.pane:not(.out) .turns'), saidAt = said && said.scrollTop;
    const lp = place(left, lhtml, r.pid ? 'work:' + r.pid : r.did ? 'design:' + r.did : S.reorg ? 'reorg' : '', lpx);
    const rp = place(right, rhtml, rhtml && 'talk:' + r.cid, rw);
    const now = right.querySelector('.pane:not(.out) .turns');
    // where it was put, so a scroll of his own can be told from this one
    if (now) { now.scrollTop = rp.neo ? now.scrollHeight : saidAt; now.dataset.at = now.scrollTop; }
    if (typing && now) { const box = right.querySelector('.pane:not(.out) .composer input'); box.focus({ preventScroll: true }); box.setSelectionRange(box.value.length, box.value.length); }
    left.style.width = (lpx || prev.lpx || third) + 'px'; right.style.width = (rw || prev.rw || third) + 'px';
    left.classList.toggle('shut', !lpx); right.classList.toggle('shut', !rw);

    // The camera: everything; or what is open, in the room the two sides leave, nearer. The room stops under the
    // band that says something needs him, when it shows, and under the project card where the card is in it. The
    // band steps aside only while the part it is about is the one open at the left: its Ask is there.
    const band = m.needs.length && r.pid !== m.needs[0].part ? 56 : 0, top = (lw === CARD && !lpx ? 8 : 128) + band, rc = { x: lw, y: top, w: G.w - lw - rw, h: G.h - top - 8 }, old = V.cam();
    const whole = () => V.fit(F.extent(m), rc, 1, 20);
    // What is open is shown with everything it belongs to, if that fits the field's room at a size where titles
    // are drawn. If it does not, the view holds the pieces that have panes, the part or design and the seal; and
    // if those two stand too far apart for the room, the one at the left.
    const box = ([x, y], rx, up, down) => [[x - rx, y - up], [x + rx, y + down]], SMALL = 0.56;
    const held = () => {
      const hit = r.pid && F.partOf(m, r.pid), d = r.did && m.designs.find(x => x.id === r.did);
      const a = hit ? box(F.px(F.add(hit.d.at, hit.p.rel)), 84, 44, 112) : d ? box(F.px(d.at), 130, 80, 150) : [], b = conv ? box(F.px(conv.at), 130, 112, 40) : [];
      const both = V.fit([...a, ...b], rc, 0.9, 16);
      return both.s >= SMALL || !a.length || !b.length ? both : V.fit(a, rc, 0.9, 16);
    };
    // A conversation by itself: as much of what it steers as the room shows at that size, with its seal in view.
    const steered = fit => { const [sx] = F.px(conv.at), half = (rc.w / 2 - 70) / SMALL; return { ...fit, s: SMALL, fx: Math.max(sx - half, Math.min(sx + half, fit.fx)) }; };
    const lineage = mine && V.fit(F.extent(m, mine), rc, r.view === 'epic' ? 1.5 : 1.3, 16);
    const cam = old && r.pop ? old : mine ? (lineage.s >= SMALL ? lineage : lopen ? held() : steered(lineage))
      : focus ? V.fit(F.extent(m, r.variant === 'land' ? new Set(F.lineage(m, 'd8cfd49a')) : kin(m, focus[0])), rc, 1.25, 44)
      : r.variant === 'now' && S.fieldCam ? { ...S.fieldCam, cx: rc.x + rc.w / 2, cy: rc.y + rc.h / 2 } : whole();
    S.rc = rc;
    // the field keeps the view he last had of it: a change to the field moves the camera only to keep the whole field whole
    if (r.variant === 'now' && r.view === 'field' && !r.pop) S.fieldCam = cam;
    drawWorld(m, { ms: jump ? 0 : 520, ...extras(m, r) });
    F.taken(m, s => console.warn(s));
    if (was) regroup(was);
    const flights = [];
    if (!jump) {
      for (const p of [lp, rp]) for (const t of p.neo ? p.neo.querySelectorAll('[data-fly]') : []) if (piece(t.dataset.fly)) flights.push([t.outerHTML, piece(t.dataset.fly).getBoundingClientRect(), t.getBoundingClientRect()]);
      if (!open) for (const p of [lp, rp]) for (const t of p.old ? p.old.querySelectorAll('[data-fly]') : []) if (piece(t.dataset.fly)) flights.push([t.outerHTML, t.getBoundingClientRect(), V.box(kindOf(t.dataset.fly), t.dataset.fly, cam)]);
    }

    // every motion of this change starts together
    V.to(cam, jump ? 0 : 560);
    if (!jump) {
      if (!prev.lpx !== !lpx) anim(left, [{ transform: `translateX(${lpx ? -100 : 0}%)` }, { transform: `translateX(${lpx ? 0 : -100}%)` }], { duration: 460 });
      else if (prev.lpx !== lpx) anim(left, [{ width: prev.lpx + 'px' }, { width: lpx + 'px' }], { duration: 460 });
      if (!prev.rw !== !rw) anim(right, [{ transform: `translateX(${rw ? 100 : 0}%)` }, { transform: `translateX(${rw ? 0 : 100}%)` }], { duration: 460 });
      else if (prev.rw !== rw) anim(right, [{ width: prev.rw + 'px' }, { width: rw + 'px' }], { duration: 460 });
    }
    enter(lp, -28); enter(rp, 28);
    Object.assign(r, { lw, lpx, rw, match, band, list });
    aim(m, r, cam, jump);
    // the panes fall into a match: both marked rows answer at once, and the mark lands on each
    if (match && !prev.match && !jump) for (const e of app.querySelectorAll('.link.match')) {
      anim(e, [{ filter: 'brightness(2.2)', transform: 'scale(1.025)' }, { filter: 'none', transform: 'none' }], { duration: 640, delay: 380 });
      anim(e.querySelector('.mk'), [{ transform: 'scale(0)', opacity: 0 }, { transform: 'scale(1.2)', opacity: 1, offset: 0.7 }, { transform: 'none', opacity: 1 }], { duration: 420, delay: 520, easing: SPRING });
    }
    float(m, r, cam, rc, prev);
    for (const f of flights) fly(...f);
    heat(null); tip(null);
    app.scrollTo(0, 0); // focusing something near an edge must never drag the page with it
    if (S.fx) { const fx = S.fx; S.fx = null; fx(); }
  }
  // ------------------------------------------------------------------ trails
  // A translucent channel joins each open pane to its piece on the field: the part or design to the left pane, the
  // conversation to the right one. It reaches out from the pane's edge to the piece when the pane opens, and draws
  // back when it closes. It is one soft wedge and two thin lines, in the piece's own colour, and it never moves
  // by itself.
  // The channel runs level from the pane's edge to the piece: wide at the pane, closing round the piece.
  const REACH = 44;
  const channel = (side, b, x, hue) => {
    const cx = b.left + b.width / 2, cy = b.top + b.height / 2, rad = b.width / 2 + 7, sweep = side === 'left' ? 1 : 0, y0 = Math.max(6, cy - REACH), y1 = Math.min(G.h - 6, cy + REACH);
    const d = `M${x} ${y0}L${cx} ${cy - rad}A${rad} ${rad} 0 0 ${sweep} ${cx} ${cy + rad}L${x} ${y1}`;
    return `<defs><linearGradient id="tg-${side}" gradientUnits="userSpaceOnUse" x1="${x}" x2="${cx}" y1="0" y2="0"><stop offset="0" stop-color="${hue}" stop-opacity=".2"/><stop offset="1" stop-color="${hue}" stop-opacity=".06"/></linearGradient></defs>
      <path fill="url(#tg-${side})" d="${d}Z"/><path class="te" style="--h:${hue}" d="${d}"/><path class="tb" style="--h:${hue}" d="M${x} ${y0}V${y1}"/>`;
  };
  // What is joined, for a camera. A beam never disappears: when its piece lies outside the field's room, the beam
  // runs to the room's edge, where the piece's icon stands with an arrow toward where it lies.
  const joined = (m, r, cam) => {
    const out = {}, x0 = r.lw, x1 = G.w - r.rw, pad = 34, top = S.rc.y - 8;
    const one = (side, kind, id, x, hue, icon, name) => {
      const b = V.box(kind, id, cam), cx = b.left + b.width / 2, cy = b.top + b.height / 2, off = cx < x0 + 10 || cx > x1 - 10 || cy < top + 10 || cy > G.h - 10;
      const ex = Math.max(x0 + pad, Math.min(x1 - pad, cx)), ey = Math.max(top + pad, Math.min(G.h - pad, cy));
      out[side] = { key: id, html: channel(side, off ? { left: ex - 18, top: ey - 18, width: 36, height: 36 } : b, x, hue), x, y: off ? ey : cy, mark: off && { x: ex, y: ey, a: Math.atan2(cy - ey, cx - ex), kind, id, hue, icon, name } };
    };
    if (r.pid || r.did) { const x = r.pid ? F.partOf(m, r.pid).p : m.designs.find(d => d.id === r.did); one('left', r.pid ? 'part' : 'design', x.id, x0, S.bridge ? S.bridge.hue : '#dfe6ff', A.sigilSVG(x.sig, 20), x.nm); } // matched, both beams are the conversation's colour
    if (r.cid && r.rw) { const c = m.convos.find(k => k.id === r.cid); one('right', 'seal', c.id, x1, codeOf(c).hue, A.sealSVG(c.code, 30), c.title); }
    return out;
  };
  const marks = (m, cam) => Object.values(joined(m, S.route, cam)).filter(w => w.mark).map(({ mark: k }) => `<button class="edge beam" data-do="flyto:${k.kind}:${k.id}" style="left:${k.x}px;top:${k.y}px;--h:${k.hue}" aria-label="${k.name}">${k.icon}<i style="rotate:${k.a.toFixed(2)}rad"></i></button>`).join('');
  function aim(m, r, cam, cutTo) {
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
      if (!cutTo) anim(g, [{ transform: 'scaleX(0)', opacity: 0.4 }, { transform: 'none', opacity: 1 }], { duration: 460, delay: 300, easing: 'cubic-bezier(.3, 0, .2, 1)' }); // it reaches out once the pane has arrived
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
      else { marks = cells(plateCells(r.pop)); over.push(F.cord(F.px(c.at), [x, y], { cls: 'ghost', hue: codeOf(c).hue })); }
    }
    if (S.confirm) { const c = m.convos.find(k => k.id === S.confirm.cid), d = m.designs.find(x => x.id === S.confirm.did); marks += ring(c, 'sure'); over.push(F.cord(F.px(c.at), F.px(d.at), { cls: 'ghost', hue: codeOf(c).hue })); }
    const open = S.reorg ? pending() : [];
    if (open.length) {
      const moves = Object.assign({}, ...open.map(p => F.settle(m, p.moves))), then = F.build('now', { ...S.ed, at: { ...S.ed.at, ...moves } }), keys = new Set(m.clusters.map(k => k.key));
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
  const clustersNow = () => new Map([...stage.querySelectorAll('.clu:not(.proposed)')].map(b => { const n = stage.querySelector(`.nm.cl[data-key="${b.dataset.key}"]`); return [b.dataset.key + '|' + n.textContent, { cells: b.outerHTML, name: n.outerHTML }]; }));
  // The field has regrouped. Quietly, once: a cluster's old cells fade out as its new ones fade in, and its old
  // name is gone before the new one arrives.
  function regroup(was) {
    const now = new Set();
    for (const b of stage.querySelectorAll('.clu:not(.proposed)')) {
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
  // What needs him and is out of sight is its conversation's seal at the edge, with an arrow toward it. Drawn again
  // whenever the camera moves.
  function edges(m, cam) {
    const r = S.route, rc = S.rc, note = r.variant in REPLAY && REPLAY[r.variant][1];
    if (!r.band) return marks(m, cam); // the seal at the edge goes with the band; the beams' markers stay
    // a tab keeps off Orrery's mark, the seals and plates in view, their titles (and sentences, when he is near), and
    // the other tabs: each is a box [x, y, half width, half height]
    const near = cam.s >= 0.85, wide = 96 * Math.min(1.25, Math.max(1, cam.s)) + 22, held = (p, dy, rx, ry) => { const [x, y] = V.project([p[0], p[1] + dy], cam); return [x, y, rx, ry]; };
    const seats = [held([0, 0], 0, 30 + 66 * cam.s, 30 + 66 * cam.s), ...m.convos.flatMap(c => [held(F.px(c.at), 0, 52, 52), held(F.px(c.at), -62, wide, 34)]), ...m.designs.flatMap(d => [held(F.px(d.at), 0, 30 + 56 * cam.s, 30 + 56 * cam.s), held(F.px(d.at), near ? 108 : 86, wide, near ? 62 : 36)])];
    const top = rc.y + (note ? 112 : 30); // under a scene's note and its button
    if (r.variant === 'now' && !S.reorg) seats.push([G.w - r.rw - 70, rc.y + 18, 86, 40]); // and off "Reorganize…"
    return m.needs.map(w => {
      const b = V.box('part', w.part, cam), x = b.left + b.width / 2, y = b.top + b.height / 2, ex = Math.max(rc.x + 30, Math.min(rc.x + rc.w - 30, x)), ey = Math.max(top, Math.min(rc.y + rc.h - 30, y)); // the room already stops above the legend
      if (ex === x && ey === y) return '';
      // it walks along its edge, toward the middle first and then the other way, to the first clear seat in the room
      const along = ey === y || (ex !== x && Math.abs(x - ex) > Math.abs(y - ey)) ? 1 : 0, lo = along ? top : rc.x + 30, hi = along ? rc.y + rc.h - 30 : rc.x + rc.w - 30;
      const clear = s => seats.every(o => Math.abs(o[0] - s[0]) >= o[2] || Math.abs(o[1] - s[1]) >= o[3]), from = along ? ey : ex, step = from > (lo + hi) / 2 ? -22 : 22, tries = [];
      for (let v = from; v >= lo && v <= hi; v += step) tries.push(v);
      for (let v = from - step; v >= lo && v <= hi; v -= step) tries.push(v);
      const seat = tries.map(v => (along ? [ex, v] : [v, ey])).find(clear) || [ex, ey];
      seats.push([...seat, 44, 44]);
      return `<button class="edge" data-go="epic:${w.part}" style="left:${seat[0]}px;top:${seat[1]}px" title="${w.q}">${A.sealSVG(m.convos.find(c => c.id === w.conv).code, 26)}<i style="rotate:${Math.atan2(y - seat[1], x - seat[0]).toFixed(2)}rad"></i></button>`;
    }).join('') + marks(m, cam);
  }
  const retab = () => { const e = over.querySelector('.edges'); if (e) e.innerHTML = edges(S.m, V.cam()); };
  V.onFrame = () => { if (S.route && S.route.lw !== undefined && S.rc) { retrail(); retab(); } };
  // What floats over the field, placed for the camera it is coming to rest at.
  function float(m, r, cam, rc, prev) {
    const open = r.view !== 'field', at = (kind, id) => V.box(kind, id, cam), note = r.variant in REPLAY && REPLAY[r.variant][1];
    const band = r.band ? P.needs(m, G.w - r.lpx - r.rw > 820) : '', scene = r.variant !== 'now';
    const pop = r.pop ? P.create(m, { ...S.pop, codes: A.CODES.filter(k => !usedCodes(m).has(k)).slice(0, 6) }) : '';
    const help = S.help ? P.help(r.pid ? ['part', ...(r.cid ? ['conv'] : [])] : r.did ? ['design', ...(r.cid ? ['conv'] : [])] : r.cid ? ['conv'] : S.reorg ? ['reorg'] : ['field']) : '';
    const k = S.cmenu && m.clusters.find(c => c.key === S.cmenu.key);
    over.innerHTML = `<div class="edges">${edges(m, cam)}</div>` + band + P.project(m, { list: r.list, open: S.projects }) + P.corners(!scene && !S.reorg && !r.pop && !(S.projects && G.w - r.lpx - r.rw < 620)) + pop
      + (S.hud || S.find ? '' : note && !open ? `<div class="chip top">${note}</div>` : r.variant === 'scale' ? `<div class="chip top">${m.convos.length} conversations · ${m.designs.length} designs standing · ${m.clusters.length} clusters · ${m.older.toLocaleString('en')} landed and put away${'<sup class="dag">†</sup>'}</div>` : '')
      + (r.variant === 'land' ? `<button class="chip act" data-do="land">${A.ui('play', 14)}Land the last part<span>a replay of Dec 1</span></button>` : '')
      + (r.variant === 'many' && !open ? `<button class="chip act" data-do="beat:retire-gambit-orrery">${A.ui('play', 14)}A reviewer finishes its turn<span>on “${S.m.designs.flatMap(d => d.parts).find(p => p.id === 'retire-gambit-orrery').nm}” · one move, one pulse</span></button>` : '')
      + (r.variant === 'accept' && !open && !S.ed.accepted ? `<button class="chip act begin" data-do="accept">Let’s begin<span>starts all ${m.designs.flatMap(d => d.parts).filter(p => p.st === 'mould').length}</span></button>` : '')
      + (S.since ? P.since(m) : '') + (S.find ? P.find(m, S.find.q) : '')
      + (k ? P.cmenu(m, k, S.cmenu.adding) : '')
      + (S.menu ? P.menu(m, S.menu.kind, S.menu.id, S.menu.tying) : '') + (S.confirm ? P.confirm(m, S.confirm.did, S.confirm.cid) : '')
      + (S.lens ? P.lens(m, S.lens) : '') + (S.hud ? P.hud(S.hud, !!S.move) : '') + (S.toast ? P.toast(S.toast) : '') + help;
    over.style.setProperty('--lw', r.lw + 'px');
    over.style.setProperty('--pl', r.lpx + 'px');
    over.style.setProperty('--top', 10 + r.band + 'px');
    over.style.setProperty('--rw', r.rw + 'px');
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
  right.addEventListener('scroll', e => { if (e.target.matches && e.target.matches('.turns') && Math.abs(e.target.scrollTop - +e.target.dataset.at) > 2) fold(true); }, true);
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
  app.addEventListener('focusin', e => { const row = e.target.closest('.lr'); if (row) { heat(line(S.m, row.dataset.row)); tip(row.matches('.ds') ? row : null, 'design'); } });
  app.addEventListener('keydown', e => { const row = e.target.closest('.lr'); if (row && e.key === 'Enter') { e.stopPropagation(); nav(row.dataset.go); } });
  app.addEventListener('mouseover', e => {
    if (S.drag || S.move) return;
    const pc = e.target.closest('.pc[data-id]'), row = e.target.closest('[data-row]'), host = e.target.closest('[data-host]');
    if (pc) { tip(pc); heat(pc.dataset.kind === 'centre' ? null : line(S.m, pc.dataset.id)); }
    else if (row) { heat(line(S.m, row.dataset.row)); tip(row.matches('.lr.ds') ? row : null, 'design'); }
    else if (host) heat(new Set([...S.m.convos.filter(c => c.host === host.dataset.host).map(c => c.id), ...S.m.designs.flatMap(d => d.parts.filter(p => p.st === 'quick' && p.host === host.dataset.host).map(p => p.id))]));
    else if (e.target.closest('.stage, .left, .right')) { tip(null); heat(null); }
  });

  // ------------------------------------------------------------------ moving, tying and untying
  // One description of a move serves the drag, the arrow keys and the menu. by: how far, in cells (a fraction while
  // it is in his hand). It gives where the pieces are drawn now, and where they would settle: the place he chose,
  // or the clear place nearest it. A drop is never refused.
  const family = id => S.m.designs.filter(d => d.conv === id);
  function carry(kind, id, by, tie) {
    const who = kind === 'seal' ? [S.m.convos.find(c => c.id === id), ...family(id)] : [S.m.designs.find(d => d.id === id)];
    const shift = s => Object.fromEntries(who.map(x => [x.id, F.add(x.at, s)])), drop = tie ? null : F.settle(S.m, shift(F.snap(by)));
    // held over a seal, a design will be tied and spring back: nothing regroups, so the clusters stay as they are
    const held = F.build(S.variant, { ...S.ed, at: { ...S.ed.at, ...shift(by) } });
    if (tie) held.clusters = S.m.clusters;
    drawWorld(held, {
      carried: new Set(who.map(x => x.id)), settled: new Set(S.m.clusters.map(k => k.key)), aiming: !!tie,
      marks: tie ? ring(tie, 'aim', 66) : who.map(x => cells(S.m.convos.includes(x) ? [drop[x.id]] : plateCells(drop[x.id]))).join(''),
      over: tie ? [F.cord(F.px(tie.at), F.px(F.add(who[0].at, by)), { cls: 'ghost', hue: codeOf(tie).hue })] : [],
    });
    return drop;
  }
  const settle = (kind, id, drop) => commit(`${kind === 'seal' ? codeOf(S.m.convos.find(c => c.id === id)).name + ' and its work' : `“${S.m.designs.find(d => d.id === id).nm}”`} moved.`, () => Object.assign(S.ed.at, drop),
    () => { for (const k of Object.keys(drop)) for (const p of [piece(k), ...(S.m.designs.find(d => d.id === k) || { parts: [] }).parts.map(q => piece(q.id))]) if (p) anim(p.firstElementChild, [{ transform: 'translateY(-7px) scale(1.07)' }, { transform: 'none' }], { duration: 300, easing: SPRING }); });
  // Tying is asked before it is done: the question says what moves.
  const askTie = (did, cid) => { Object.assign(S, { confirm: { did, cid }, menu: null }); go(); };
  const untie = did => {
    drawWorld(S.m); // the cord as it lies, whether or not its knot was in his hand
    const d = S.m.designs.find(x => x.id === did), c = S.m.convos.find(k => k.id === d.conv), was = stage.querySelector(`.cord[data-cord="${did}"] .c1`).getAttribute('d');
    commit(`“${d.nm}” untied from ${codeOf(c).name}.`, () => { S.ed.conv[did] = null; }, () => {
      const ghost = el(`<svg><g class="cord" style="--h:${codeOf(c).hue}"><path class="c1" pathLength="1" d="${was}"/></g></svg>`).firstElementChild;
      stage.querySelector('.pieces').prepend(ghost);
      anim(ghost.firstElementChild, [{ strokeDasharray: '1 1' }, { strokeDasharray: '0 1' }], { duration: 420, fill: 'forwards', easing: 'ease-in' }).finished.then(() => ghost.remove());
    });
  };

  // ------------------------------------------------------------------ gestures on the plate
  // A press on a piece opens it. A drag moves it: a seal carries its whole lineage; a design carries its parts, and
  // let go on a seal's ring asks whether to tie it there; a knot pulled off its plate unties it. A drag on the
  // stone pans, and a press on it begins something there. A part does not move: its place is its start order.
  const sealAt = (pt, not) => S.m.convos.find(c => c.id !== not && Math.hypot(F.px(c.at)[0] - pt[0], F.px(c.at)[1] - pt[1]) < 34);
  stage.addEventListener('pointerdown', e => {
    if (e.button) return;
    const pc = e.target.closest('.pc');
    // pieces are moved in the field as it is; a replay or the field at scale only pans
    const name = e.target.closest('.nm.cl');
    S.press = { x: e.clientX, y: e.clientY, kind: pc ? pc.dataset.kind : name ? 'cluster' : 'stone', id: pc ? pc.dataset.id : name && name.dataset.key, cam: V.cam(), from: V.unproject(e.clientX, e.clientY), moves: S.variant === 'now' && !S.route.pop && !S.confirm };
    stage.setPointerCapture(e.pointerId);
  });
  stage.addEventListener('pointermove', e => {
    const p = S.press;
    if (!p || (!S.drag && Math.hypot(e.clientX - p.x, e.clientY - p.y) < 5)) return;
    const here = V.unproject(e.clientX, e.clientY, p.cam), by = F.cellsOf([here[0] - p.from[0], here[1] - p.from[1]]);
    S.drag = true; tip(null); heat(null);
    if (p.moves && p.kind === 'seal') p.drop = { at: carry('seal', p.id, by) };
    else if (p.moves && p.kind === 'design') { const d = S.m.designs.find(x => x.id === p.id), to = sealAt(here, d.conv); p.drop = to ? { tie: to.id } : { at: carry('design', p.id, by) }; if (to) carry('design', p.id, by, to); }
    else if (p.moves && p.kind === 'knot') {
      const d = S.m.designs.find(x => x.id === p.id), c = S.m.convos.find(k => k.id === d.conv), to = sealAt(here, null), home = F.px(d.at), off = Math.hypot(here[0] - home[0], here[1] - home[1]) > 64, hue = codeOf(to || c).hue;
      p.drop = to ? (to.id === d.conv ? null : { tie: to.id }) : off ? { untie: true } : null;
      drawWorld(S.m, { cut: d.id, marks: to && to.id !== d.conv ? ring(to, 'aim') : '', over: [F.cord(here, home, { cls: 'ghost', hue }), { t: 'piece', kind: 'knot', id: d.id, cls: 'knot held', at: here, z: 0, zkey: 'held', style: `--h:${hue}`, html: '<circle r="7"/>' }] });
    } else if (p.kind !== 'part' && p.kind !== 'cluster') {
      const c = V.cam();
      V.to({ ...c, fx: c.fx + p.from[0] - V.unproject(e.clientX, e.clientY)[0], fy: c.fy + p.from[1] - V.unproject(e.clientX, e.clientY)[1] }, 0);
      if (S.route.view === 'field' && S.variant === 'now') S.fieldCam = V.cam();
    }
  });
  stage.addEventListener('pointerup', e => {
    const p = S.press, r = S.route;
    S.press = null;
    if (!p) return;
    if (!S.drag) { // a press
      if (S.menu || S.confirm || S.since || S.find || S.cmenu) { Object.assign(S, { menu: null, confirm: null, since: false, find: null, cmenu: null }); go(); }
      else if (r.pop) nav('here');
      else if (p.kind === 'cluster' && S.variant === 'now') { S.cmenu = { key: p.id }; go(); }
      else if (p.kind === 'centre') DO.since();
      else if (['seal', 'design', 'part'].includes(p.kind)) DO.open(p.kind, p.id); // one press opens
      else if (p.kind === 'stone' && r.variant === 'now' && !S.reorg) DO.place(F.snap(F.cellsOf(p.from)));
      return;
    }
    S.drag = false;
    const drop = p.drop;
    if (!drop) { if (p.moves && p.kind !== 'stone') drawWorld(S.m, extras(S.m, S.route)); return; }
    if (drop.at) settle(p.kind, p.id, drop.at);
    else if (drop.tie) askTie(p.id, drop.tie);
    else untie(p.id);
  });
  stage.addEventListener('contextmenu', e => {
    const pc = e.target.closest('.pc[tabindex]');
    e.preventDefault();
    if (pc && pc.dataset.kind !== 'centre' && S.variant === 'now') { Object.assign(S, { menu: { kind: pc.dataset.kind, id: pc.dataset.id } }); go(); }
  });
  stage.addEventListener('wheel', e => {
    e.preventDefault();
    const c = V.cam(), s = Math.max(0.2, Math.min(2.2, c.s * Math.exp(-e.deltaY * 0.0015))), at = V.unproject(e.clientX, e.clientY), next = { ...c, s }, now = V.unproject(e.clientX, e.clientY, next);
    V.to({ ...next, fx: next.fx + at[0] - now[0], fy: next.fy + at[1] - now[1] }, 0);
    if (S.variant === 'now' && S.route.view === 'field') S.fieldCam = V.cam();
  }, { passive: false });
  // Bring these pieces to the middle of the field, nearer.
  function flyTo(ids, hud) {
    S.hud = hud;
    if (S.route.view !== 'field') { Object.assign(S, { fly: ids, keep: 'hud' }); nav('field'); return; }
    const cam = V.fit(F.extent(S.m, ids), { ...S.rc, y: S.rc.y + 48, h: S.rc.h - 48 }, 1.15, 90); // under the line that says where he has flown
    if (S.variant === 'now') S.fieldCam = cam;
    go();
    V.to(cam, 620);
    heat(ids);
  }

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

  // An epic lands. Its vessel fills and turns gold, and it settles flush, its shadow gone; a pulse runs back along the rods
  // it grew from, into the design; its segment of the rim closes. It was the last, so every part folds into the
  // rim and the design turns gold.
  function land() {
    const { d, p } = F.partOf(S.m, 'host-engine-work'), cell = piece(p.id), home = F.px(d.at), at = q => F.px(F.add(d.at, q.rel));
    keep(cell.querySelector('.liq'), [{ transform: 'none' }, { transform: 'translateY(-12px)' }], { duration: 380 });
    keep(cell.querySelector('.pl'), [{ stroke: GOLD, fill: '#1d1a15' }], { duration: 340, delay: 380 });
    keep(cell.querySelector('.side'), [{ opacity: 0 }], { duration: 300, delay: 420 });
    keep(cell.firstElementChild, [{ color: GOLD }], { duration: 340, delay: 380 });
    keep(cell.querySelector('.glow'), [{ opacity: 0.5 }, { opacity: 1, offset: 0.4 }, { opacity: 0 }], { duration: 900, delay: 100 });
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
    keep(plate.querySelector(`[data-seg="${p.id}"]`), [{ stroke: '#fff0c2' }, { stroke: GOLD }], { duration: 420, delay: 1700 });
    pulse(d.id, 'design', { cls: 'gold', delay: 1720 });
    d.parts.forEach(q => {
      const c = at(q), t = 2350 + (3 - q.tier) * 90;
      keep(piece(q.id).firstElementChild, [{ transform: 'none', opacity: 1 }, { transform: `translate(${(home[0] - c[0]) * 0.86}px, ${(home[1] - c[1]) * 0.86}px) scale(.3)`, opacity: 0 }], { duration: 520, delay: t, easing: 'cubic-bezier(.5,0,.9,.4)' });
      keep(nameOf(q.id), [{ opacity: 0 }], { duration: 200, delay: t });
      for (const rod of stage.querySelectorAll(`.rod[data-rod="${q.id}"]`)) keep(rod, [{ opacity: 0 }], { duration: 300, delay: t + 200 });
    });
    for (const lug of plate.querySelectorAll('.lug')) keep(lug, [{ stroke: '#a48b52', fill: '#1f1c1a' }], { duration: 420, delay: 2900 });
    keep(plate.querySelector('.bez'), [{ stroke: GOLD }], { duration: 420, delay: 2900 });
    keep(plate.firstElementChild, [{ color: GOLD }], { duration: 420, delay: 2900 });
    keep(nameOf(d.id), [{ color: GOLD }], { duration: 420, delay: 2900 }).finished.then(() => { S.fieldCam = V.cam(); location.hash = 'field'; }); // the replay is over: back to the field as it is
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
        commit(`“${title}” created.`, () => { S.ed.designs.push(d); S.talks[o.cid] = [...before, { who: 'you', text: o.text, inv: true }, { who: 'tool', text: `design_create · ${title}` }]; }, () => born(did, 200));
        S.pop = null;
        return void (location.hash = hashOf({ did, cid: S.route.cid === c.id ? c.id : null }));
      }
      const id = 'n' + n, c = { id, code: sealOf(m, o), label: title, title, now: desc, state: 'working', host: 'ultraviolet', inv: true };
      c.at = F.settle({ ...m, convos: [...m.convos, { ...c, at }] }, { [id]: at })[id];
      commit(`${codeOf(c).name} started.`, () => { S.ed.convos.push(c); if (o.about) S.ed.conv[o.about] = id; S.talks[id] = o.text ? [{ who: 'you', text: o.text, inv: true }] : []; }, () => { appear(id); if (o.about) tieFx(o.about, 500); });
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
    closeright: () => nav('right'),
    // What is being built folds and opens under the project card. Beside a pane it is his to open, and folds again when he moves on.
    list: mode => { if (S.route.lpx || S.route.rw) S.peek = mode === 'off' ? null : mode; else { S.list = mode; S.fieldCam = null; } go(); },
    // The project card opens to every project. Another project's field is not drawn in this wireframe.
    projects: () => { S.projects = !S.projects; go(); },
    project: name => { Object.assign(S, { projects: false, hud: `<b>${name}</b>not drawn in this wireframe` }); go(); },
    land, undo,
    cancel: () => { Object.assign(S, { confirm: null, menu: null }); go(); },
    find: () => { Object.assign(S, { find: { q: '' }, menu: null, since: false }); go(); },
    // The centre answers: each change is replayed on the plate in turn, one pulse each, and told beside it.
    since: () => {
      Object.assign(S, { since: true, fx: () => W.SINCE.events.forEach((e, i) => { const hit = F.partOf(S.m, e.id), kind = S.m.convos.some(c => c.id === e.id) ? 'seal' : hit ? 'part' : 'design'; pulse(piece(e.id, kind) ? e.id : hit.d.id, piece(e.id, kind) ? kind : 'design', { delay: 300 + i * 620, cls: 'tell' }); anim(over.querySelector(`.since [data-turn="${i}"]`), [{ opacity: 0 }, { opacity: 1 }], { duration: 300, delay: 300 + i * 620 }); }) });
      if (S.route.path === 'field') go(); else { S.keep = 'since'; nav('field'); }
    },
    // Space: fly to the next part in flight, the one that moved last first, a stalled one last.
    stepwork: () => { const now = F.live(S.m); if (!now.length) return; const k = ((S.step ?? -1) + 1) % now.length, { d, p } = now[k], one = new Set([p.id, d.id]); S.step = k; flyTo(kin(S.m, p.id), `<b>${k + 1} of ${now.length}</b>${p.nm} · ${F.stepOf(p).replace(/<[^>]*>/g, '')}<a data-go="epic:${p.id}">Open<kbd>Enter</kbd></a>`); S.lit = one; light(); heat(one); },
    // A real move arrives for a part: it warms, and pulses once.
    beat: (pid, holder = 'someone') => { S.ed.beats[pid] = holder; Object.assign(S, { dirty: true, fx: () => pulse(pid, 'part') }); go(); },
    // "Let's begin." Accepting a proposal starts all of it: quicksilver pours down the rods into every mould, in
    // start order. The first part is building at once; the rest stand ready behind it.
    accept: () => commit('Started.', () => { S.ed.accepted = true; }, () => {
      for (const p of F.partOf(S.m, 'accounts-pins').d.parts) { run(p.id, 'pour', { duration: 620, delay: p.tier * 420 }); keep(piece(p.id).firstElementChild, [{ opacity: 0.25 }, { opacity: 1 }], { duration: 360, delay: 360 + p.tier * 420 }); pulse(p.id, 'part', { delay: 520 + p.tier * 420 }); }
    }),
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
    move: (kind, id) => { Object.assign(S, { menu: null, move: { kind, id, by: [0, 0] }, hud: '<b>Moving</b><kbd>← ↑ → ↓</kbd><kbd>Enter</kbd><kbd>Esc</kbd>' }); go(); S.move.drop = carry(kind, id, [0, 0]); },
    tieto: id => { S.menu = { kind: 'design', id, tying: true }; go(); },
    tieask: askTie,
    tieyes: () => { const { did, cid } = S.confirm, d = S.m.designs.find(x => x.id === did), to = codeOf(S.m.convos.find(c => c.id === cid)); commit(`“${d.nm}” tied to ${to.name}.`, () => { S.ed.conv[did] = cid; }, () => tieFx(did)); },
    untie,
    // A cluster's name is his to change, and its colour. With no name given, the naming goes back to the model.
    cname: (key, name = over.querySelector('.cmenu .inp').value) => { const k = S.m.clusters.find(c => c.key === key), u = k.units[0].id; commit(name ? `Renamed “${name}”.` : 'Handed back.', () => { S.ed.cname[u] = { ...S.ed.cname[u], name: name || undefined }; }); },
    chue: (key, hue) => { const u = S.m.clusters.find(c => c.key === key).units[0].id; commit('Recoloured.', () => { S.ed.cname[u] = { ...S.ed.cname[u], hue }; }); S.cmenu = { key }; go(); },
    cpick: key => { S.cmenu = { key, adding: true }; go(); },
    // Filing by hand: a conversation with its work, or an unattached design, is set down inside the cluster.
    cadd: (key, id) => {
      const k = S.m.clusters.find(c => c.key === key), c = S.m.convos.find(x => x.id === id), who = c ? [c, ...family(id)] : [S.m.designs.find(d => d.id === id)], drop = F.join(S.m, k, who);
      commit(`${c ? codeOf(c).name + ' and its work' : who[0].nm} put in ${k.name.replace(/<.*$/, '')}.`, () => Object.assign(S.ed.at, drop));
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
    if (!t || t.closest('.stage')) return;
    if (t.dataset.go) nav(t.dataset.go); else { const [name, ...args] = t.dataset.do.split(':'); DO[name](...args); }
  });
  app.addEventListener('input', e => {
    if (e.target.matches('.pop .inp')) { // the button wakes when what it needs is there
      const o = S.pop, t = e.target;
      o[t.matches('.ask') ? 'text' : t.matches('.ti') ? 'title' : 'desc'] = t.value;
      t.classList.toggle('need', !t.matches('.ask') && !t.value.trim());
      const b = over.querySelector('.pop .primary'); b.disabled = o.step === 'draft' ? !(o.title.trim() && o.desc.trim()) : !o.text.trim();
    }
    if (e.target.matches('.composer input')) { S.draft[S.route.cid] = e.target.value; fold(true); } // he starts to type: the header folds
    if (e.target.matches('.find .inp')) { S.find.q = e.target.value; over.querySelector('.find .res').innerHTML = P.found(S.m, S.find.q); }
  });

  // ------------------------------------------------------------------ keys
  const ARROW = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
  const held = (e, on) => {
    const lens = e.key === 'h' ? 'machines' : e.key === '$' ? 'spend' : null;
    if (e.key === 'Alt') { e.preventDefault(); S.detail = on; } else if (lens) S.lens = on ? lens : null; else return false;
    app.classList.toggle('detail', !!S.detail);
    app.className = app.className.replace(/ lens-\w+/, '') + (S.lens ? ' lens-' + S.lens : '');
    for (const b of over.querySelectorAll('.lensbar')) b.remove();
    if (S.lens) over.insertAdjacentHTML('beforeend', P.lens(S.m, S.lens));
    return true;
  };
  // Typing a code's first letters flies to it. The letters gather for a moment, then are forgotten.
  function summon(ch) {
    clearTimeout(S.forget);
    S.typed += ch;
    S.forget = setTimeout(() => { S.typed = ''; }, 1400);
    const hits = S.m.convos.filter(c => codeOf(c).name.toLowerCase().startsWith(S.typed));
    if (S.typed.length > 1 && hits.length === 1) { const c = hits[0]; S.typed = ''; flyTo(new Set(F.lineage(S.m, c.id)), `<b>${codeOf(c).name}</b>${c.title}<a data-go="conv:${c.id}">Open<kbd>Enter</kbd></a>`); }
  }
  window.addEventListener('keydown', e => {
    const input = e.target.matches('input'), pc = e.target.closest && e.target.closest('.pc');
    if ((e.ctrlKey || e.metaKey) && e.key === 'z') { e.preventDefault(); return undo(); }
    if (input) {
      if (e.key === 'Enter' && e.target.matches('.pop input') && !over.querySelector('.pop .primary').disabled) DO[S.pop.step === 'draft' ? 'create' : 'draft']();
      if (e.key === 'Escape' && e.target.closest('.pop')) nav('here');
      if (e.key === 'Enter' && e.target.closest('.retitle')) DO.titled(S.retitle);
      if (e.key === 'Escape' && e.target.closest('.retitle')) { S.retitle = null; go(); }
      if (e.key === 'Enter' && e.target.closest('.cmenu')) DO.cname(S.cmenu.key);
      if (e.key === 'Enter' && e.target.closest('.find')) { const first = over.querySelector('.find .fr[data-go]'); if (first) nav(first.dataset.go); }
      if (e.key === 'Escape' && e.target.matches('.composer input')) e.target.blur();
      if (e.key !== 'Escape') return;
    }
    if (e.ctrlKey || e.metaKey) return;
    if (S.move) { // a piece is being moved by the keys
      if (ARROW[e.key]) { e.preventDefault(); S.move.by = F.add(S.move.by, ARROW[e.key][1] ? [ARROW[e.key][1] > 0 ? -0.5 : 0.5, ARROW[e.key][1]] : ARROW[e.key]); S.move.drop = carry(S.move.kind, S.move.id, S.move.by); }
      if (e.key === 'Enter') { const mv = S.move; S.hud = null; settle(mv.kind, mv.id, mv.drop); }
      if (e.key === 'Escape') { Object.assign(S, { move: null, hud: null }); go(); }
      return;
    }
    if (held(e, true) && e.key !== 'h') return; // h is also a letter: Hour is summoned with "ho"
    if (e.key === '?') return DO.help();
    if (e.key === 'M' && S.route.cid) return DO.foldhead();
    if (e.key === 'Escape') {
      if (S.help) return DO.help();
      if (S.projects) return DO.projects();
      if (S.headMore) return DO.more();
      if (S.menu || S.confirm || S.find || S.since || S.hud || S.toast || S.cmenu || S.reorg) { Object.assign(S, { menu: null, confirm: null, find: null, since: false, hud: null, toast: null, cmenu: null, reorg: null }); return go(); }
      // out of a popover; then the left side closes, then the right; and in the field itself, back to the whole of it
      const r = S.route;
      if (r.view === 'field' && !r.pop) { S.fieldCam = null; return go(); }
      nav(r.pop ? 'here' : r.pid || r.did ? 'left' : 'right');
    } else if (e.key === '/') { e.preventDefault(); DO.find(); }
    else if (e.key === ' ') { e.preventDefault(); if (S.m.needs.length) nav('epic:' + S.m.needs[0].part); else DO.stepwork(); }
    else if (e.key === 'l' && !S.typed && !e.altKey) DO.list(S.route.list === 'off' ? 'now' : 'off');
    else if (e.key === 'Enter' && pc && e.shiftKey && S.variant === 'now') { e.preventDefault(); S.menu = { kind: pc.dataset.kind, id: pc.dataset.id }; go(); }
    else if (e.key === 'Enter' && pc) { e.preventDefault(); if (pc.dataset.kind === 'centre') DO.since(); else DO.open(pc.dataset.kind, pc.dataset.id); }
    else if (e.key === 'Enter' && S.hud && over.querySelector('.hud [data-go]')) nav(over.querySelector('.hud [data-go]').dataset.go);
    else if (/^[a-z]$/.test(e.key) && !e.altKey) summon(e.key);
    else if ('1234567890'.includes(e.key)) location.hash = SCENES['1234567890'.indexOf(e.key)];
  });
  window.addEventListener('keyup', e => held(e, false));
  window.addEventListener('hashchange', () => {
    go();
    if (S.fly && S.route.view === 'field') { const ids = S.fly, hud = S.hud; S.fly = null; flyTo(ids, hud); }
  });
  window.addEventListener('resize', () => { S.fieldCam = null; go(); });
  // The page is live: readings arrive, and what is working shows it. ?still holds it, for a picture.
  if (!location.search.includes('still') && !V.calm) { app.dataset.live = '1'; app.classList.add('live'); setInterval(DO.tick, 2600); }
  else window.TICK = DO.tick; // held still, a picture asks for one reading
  document.fonts.ready.then(go);
})();
