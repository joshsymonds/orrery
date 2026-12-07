// Round 11, concept "alchemy": the flat field. The surface is an edgeless grid that fills the view; nothing on it
// skews, curves or recedes. Every piece, rod, cord and word is placed from one camera, which pans and zooms.
// Height is only ever shown in the flat: a raised piece is drawn a few percent larger over a deeper shadow.
(() => {
  const { F } = window;
  const V = (window.V = {});
  V.calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
  V.EASE = 'cubic-bezier(.2,.8,.2,1)';
  let cam = null, bound = [], tracks = [], raf = 0, el = null, camTrack = null, zTrack = null;
  const Z = new Map(); // the height each piece stands at now, by key
  const esc = s => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
  const f2 = n => n.toFixed(2);

  // ------------------------------------------------------------------ the camera
  // A camera looks at the field point (fx, fy), which falls on the screen at (cx, cy), at scale s.
  V.project = ([x, y], c = cam) => [c.cx + c.s * (x - c.fx), c.cy + c.s * (y - c.fy)];
  V.unproject = (X, Y, c = cam) => [c.fx + (X - c.cx) / c.s, c.fy + (Y - c.cy) / c.s];
  // The camera that shows these points whole inside a rectangle of the screen.
  V.fit = (pts, rc, max, pad) => {
    const xs = pts.map(p => p[0]), ys = pts.map(p => p[1]), x0 = Math.min(...xs), x1 = Math.max(...xs), y0 = Math.min(...ys), y1 = Math.max(...ys);
    return { fx: (x0 + x1) / 2, fy: (y0 + y1) / 2, cx: rc.x + rc.w / 2, cy: rc.y + rc.h / 2, s: Math.min(max, (rc.w - 2 * pad) / (x1 - x0), (rc.h - 2 * pad) / (y1 - y0)) };
  };
  V.cam = () => cam;

  // ------------------------------------------------------------------ the clock
  // Everything the camera moves (itself, heights, a pulse along a rod) is driven by a Web Animation on a hidden
  // element, read once a frame. So it eases, pauses, finishes and respects reduced motion like any other.
  const tick = () => {
    raf = 0;
    tracks = tracks.filter(t => { t.apply(t.anim.effect.getComputedTiming().progress ?? (t.anim.playState === 'finished' ? 1 : 0)); return t.anim.playState !== 'finished'; });
    V.frame();
    if (tracks.length) raf = requestAnimationFrame(tick);
  };
  V.track = (o, apply) => {
    const t = { anim: el.clock.animate([{ opacity: 0 }, { opacity: 1 }], { fill: 'both', easing: V.EASE, ...o, duration: V.calm ? 1 : o.duration, delay: V.calm ? 0 : o.delay || 0 }), apply };
    tracks.push(t);
    if (!raf) raf = requestAnimationFrame(tick);
    return t;
  };
  const drop = t => { if (t) { t.anim.cancel(); tracks = tracks.filter(x => x !== t); } };
  const mix = (a, b, p) => a + (b - a) * p;
  // Move the camera there, over ms; at once when ms is 0 or it is there already.
  V.to = (c, ms) => {
    const from = cam;
    drop(camTrack);
    if (!from || !ms || Object.keys(c).every(k => from[k] === c[k])) { cam = c; V.frame(); return; }
    camTrack = V.track({ duration: ms }, p => { cam = Object.fromEntries(Object.keys(c).map(k => [k, mix(from[k], c[k], p)])); });
  };
  // Raise or lower one piece over ms, apart from the rest.
  V.raise = (key, z, o) => { const from = Z.get(key) || 0; return V.track(o, p => Z.set(key, mix(from, z, p))); };

  // ------------------------------------------------------------------ the surface and what stands on it
  V.init = (stage, tile) => {
    stage.innerHTML = `<svg class="floor"><defs><pattern id="hexes" patternUnits="userSpaceOnUse" width="${tile.w}" height="${tile.h}">${tile.cells}</pattern></defs><rect width="100%" height="100%" fill="url(#hexes)"/><g class="ground"><g class="clus"></g>${tile.centre}<g class="shades"></g><g class="marks"></g></g></svg><svg class="pieces"></svg><div class="names"></div><i class="clock"></i>`;
    el = Object.fromEntries(['ground', 'clus', 'shades', 'marks', 'pieces', 'names', 'clock'].map(k => [k, stage.querySelector('.' + k)]));
    el.stage = stage;
    el.hexes = stage.querySelector('#hexes');
  };
  // Stand these items on the field. Heights that changed since the last time ease to their new value over ms.
  // marks: drawing laid on the surface itself, in field units (the cells a carried piece would settle on).
  V.mount = (items, marks, ms) => {
    const svg = [], words = [], shades = [], clus = [];
    for (const it of items) {
      // a cluster lies on the surface itself: its cells tinted, its border along the grid
      if (it.t === 'cells') clus.push(`<g class="clu ${it.cls}" data-key="${it.key}" style="--h:${it.hue}"><path class="cf" d="${it.fill}"/><path class="cb" d="${it.edge}"/></g>`);
      else if (it.t === 'label') words.push(`<div class="nm ${it.cls}" data-lk="${it.lk || ''}"${it.key ? ` data-key="${it.key}"` : ''} style="${it.style || ''}">${it.html}</div>`);
      else if (it.t === 'rod') svg.push(`<g class="rod ${it.cls}" data-rod="${it.rod}" data-from="${it.from || ''}" data-lk="${it.lk}"><path class="r0"/><path class="r1"/></g>`);
      else if (it.t === 'cord') svg.push(`<g class="cord ${it.cls || ''}" data-cord="${it.id || ''}" data-lk="${it.lk || ''}" style="--h:${it.hue}"><path class="c0"/><path class="c1" pathLength="1"/></g>`);
      else {
        svg.push(`<g class="pc ${it.cls}" data-id="${it.id}" data-kind="${it.kind}" data-lk="${it.lk || ''}"${it.say ? ` tabindex="0" role="button" aria-label="${esc(it.say)}"` : ''} style="${it.style || ''}"><g class="mv">${it.html}</g></g>`);
        if (it.shade) shades.push(`<ellipse class="shade" rx="${it.shade}" ry="${it.shade}"/>`);
      }
    }
    el.pieces.innerHTML = svg.join('');
    el.names.innerHTML = words.join('');
    el.shades.innerHTML = shades.join('');
    el.clus.innerHTML = clus.join('');
    el.marks.innerHTML = marks || '';
    const g = [...el.pieces.children], w = [...el.names.children], sh = [...el.shades.children];
    bound = items.filter(it => it.t !== 'cells').map(it => ({ it, el: it.t === 'label' ? w.shift() : g.shift(), shade: it.t === 'piece' && it.shade ? sh.shift() : null }));
    drop(zTrack);
    const moves = [];
    for (const it of items) if (it.t === 'piece') { const from = Z.has(it.zkey) ? Z.get(it.zkey) : it.z; if (from !== it.z && ms) moves.push([it.zkey, from, it.z]); else Z.set(it.zkey, it.z); }
    zTrack = moves.length ? V.track({ duration: ms }, p => { for (const [k, a, b] of moves) Z.set(k, mix(a, b, p)); }) : null;
    V.frame();
  };
  // A piece is never drawn too small to tell: from far off a part, a design and a seal keep a least size on the
  // screen, larger than the field around them, so its symbol and its colour can still be made out.
  const FAR = 0.55, LEAST = { part: 0.5, design: 0.4, seal: 0.5, knot: 0.5 }, RIM = 42, sized = (kind, s) => Math.max(s, LEAST[kind] || 0);
  // A cord is drawn from the edge of its seal to its design's circle, as those are drawn now, and its knot is at
  // the circle. Each end is the point of the curve that far, on the screen, from the curve's own end; the
  // distance from an end only grows along the curve, so each is found by halving. What is drawn is that part of
  // the curve, which is a curve of the same kind.
  const SEAL = 25;
  function span(cord, z = 0) {
    const [a, m, b] = [cord.a, cord.m, cord.b].map(q => V.project(q)), at = t => [0, 1].map(i => (1 - t) * (1 - t) * a[i] + 2 * (1 - t) * t * m[i] + t * t * b[i]), far = (t, e) => { const q = at(t); return Math.hypot(q[0] - e[0], q[1] - e[1]); };
    const cut = (e, r, lo, hi) => { for (let i = 0; i < 20; i++) { const mid = (lo + hi) / 2; if (far(mid, e) > r === (e === b)) lo = mid; else hi = mid; } return e === b ? lo : hi; };
    const rim = RIM * sized('design', cam.s) * (1 + z / 1000), edge = SEAL * sized('seal', cam.s);
    if (far(0, b) <= rim + edge) return { from: a, mid: a, to: a }; // the seal stands on the design: there is no cord to draw
    const t0 = cut(a, edge, 0, 1), t1 = cut(b, rim, 0, 1), lerp = (p, q, t) => [p[0] + (q[0] - p[0]) * t, p[1] + (q[1] - p[1]) * t];
    // the part of a quadratic curve between t0 and t1: its ends, and the control point between them
    const p0 = at(t0), p2 = at(t1), c0 = lerp(a, m, t0), c1 = lerp(m, b, t0), mid = lerp(c0, c1, (t1 - t0) / (1 - t0));
    return { from: p0, mid, to: p2 };
  }
  const path = pts => pts.map((p, i) => (i ? 'L' : 'M') + f2(p[0]) + ' ' + f2(p[1])).join('');
  // Place everything for the camera and the heights as they are this instant.
  V.frame = () => {
    if (!cam) return;
    const at = `translate(${f2(cam.cx - cam.s * cam.fx)} ${f2(cam.cy - cam.s * cam.fy)}) scale(${cam.s.toFixed(4)})`;
    el.hexes.setAttribute('patternTransform', at);
    el.ground.setAttribute('transform', at);
    el.stage.style.setProperty('--k', f2(cam.s));
    // how much each piece says depends on how near he is: descriptions when near; titles down to the whole field;
    // beyond that conversations' codes, and from furthest off only the clusters' names
    el.stage.classList.toggle('near', cam.s >= 0.85);
    el.stage.classList.toggle('close', cam.s >= 1.2);
    el.stage.classList.toggle('closer', cam.s >= 1.45);
    el.stage.classList.toggle('closest', cam.s >= 1.9);
    el.stage.classList.toggle('far', cam.s < FAR);
    el.stage.classList.toggle('vfar', cam.s < 0.36);
    for (const b of bound) {
      const it = b.it;
      if (it.t === 'piece') {
        // height in the flat: a raised piece is a little larger, over a shadow that falls further from it
        const z = Z.get(it.zkey) || 0, [x, y] = it.on ? span(it.on, z).to : V.project(it.at);
        b.el.setAttribute('transform', `translate(${f2(x)} ${f2(y)}) scale(${(sized(it.kind, cam.s) * (1 + z / 1000)).toFixed(4)})`);
        if (b.shade) { b.shade.setAttribute('cx', f2(it.at[0] + z * 0.2 + 2)); b.shade.setAttribute('cy', f2(it.at[1] + z * 0.42 + 3)); b.shade.style.opacity = it.flat && z < 0.5 ? 0 : Math.min(0.6, 0.3 + z / 100); }
      } else if (it.t === 'rod') for (const p of b.el.children) p.setAttribute('d', path(it.pts.map(q => V.project(q))));
      else if (it.t === 'cord') { const { from: a, mid: m, to: e } = it.loose ? { from: V.project(it.a), mid: V.project(it.m), to: V.project(it.b) } : span(it); for (const p of b.el.children) p.setAttribute('d', `M${f2(a[0])} ${f2(a[1])}Q${f2(m[0])} ${f2(m[1])} ${f2(e[0])} ${f2(e[1])}`); }
      else { const [x, y] = V.project(it.at); b.el.style.transform = `translate(${Math.round(x)}px, ${Math.round(y - (it.rise || 0) * cam.s)}px)`; }
    }
    if (cam.s < FAR) names();
    if (V.onFrame) V.onFrame(); // whatever is placed by the camera outside this view follows it
  };
  // From far off a design's area is named by its two or three words, under its plate. Where a hundred designs are
  // seen at once there is not room for every name, so each is written only where it lies clear of every piece,
  // every cluster's name and the names already written: what is being built first, then what is being shaped,
  // then what has landed. A name left out comes back as he moves nearer.
  function names() {
    const hits = (r, q) => r[0] < q[2] && r[2] > q[0] && r[1] < q[3] && r[3] > q[1], kept = [];
    for (const b of bound) {
      const it = b.it;
      if (it.t !== 'piece' && it.t !== 'label') continue;
      const [x, y] = V.project(it.at);
      if (it.t === 'piece' && it.kind !== 'knot' && it.kind !== 'centre') { const r = (it.kind === 'design' ? 60 : 27) * sized(it.kind, cam.s); kept.push([x - r, y - r, x + r, y + r, it.kind === 'design' ? it.id : '']); }
      else if (it.t === 'label' && it.cls.startsWith('cl')) { b.w = b.w || b.el.offsetWidth; b.h = b.h || b.el.offsetHeight; kept.push([x - b.w / 2, y - 0.88 * b.h, x + b.w / 2, y + 0.12 * b.h, '']); }
    }
    for (const b of bound.filter(q => q.it.area).sort((p, q) => p.it.rank - q.it.rank)) {
      b.w = b.w || b.el.querySelector('.an').offsetWidth;
      const [x, y] = V.project(b.it.at), top = y + Math.max(0, (LEAST.design - cam.s) * 62) - 3, r = [x - b.w / 2 - 4, top, x + b.w / 2 + 4, top + 14], crowded = !b.w || kept.some(q => q[4] !== b.it.area && hits(r, q));
      b.el.classList.toggle('crowded', crowded);
      if (!crowded) kept.push([...r, '']);
    }
  }
  // Where a piece will be on the screen once the camera is at c.
  const boxOf = (it, c) => { const [x, y] = V.project(it.at, c), r = (it.kind === 'seal' ? 23 : 25) * sized(it.kind, c.s); return { left: x - r, top: y - r, width: 2 * r, height: 2 * r }; };
  V.box = (kind, id, c) => boxOf(bound.find(b => b.it.t === 'piece' && b.it.kind === kind && b.it.id === id).it, c);
  // The same, for every piece standing on the field, with its kind.
  V.boxes = c => bound.filter(b => b.it.t === 'piece').map(b => ({ ...boxOf(b.it, c), kind: b.it.kind }));
})();
