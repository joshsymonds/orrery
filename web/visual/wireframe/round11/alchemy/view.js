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
      else if (it.t === 'rod') svg.push(`<g class="rod ${it.cls}" data-rod="${it.rod}" data-lk="${it.lk}"><path class="r0"/><path class="r1"/></g>`);
      else if (it.t === 'cord') svg.push(`<g class="cord ${it.cls || ''}" data-cord="${it.id || ''}" data-lk="${it.lk || ''}" style="--h:${it.hue}"><path class="c0"/><path class="c1" pathLength="1"/></g>`);
      else {
        svg.push(`<g class="pc ${it.cls}" data-id="${it.id}" data-kind="${it.kind}" data-lk="${it.lk || ''}"${it.say ? ` tabindex="0" role="button" aria-label="${esc(it.say)}"` : ''} style="${it.style || ''}"><g class="mv">${it.html}</g></g>`);
        if (it.shade) shades.push(`<ellipse class="shade" rx="${it.shade}" ry="${it.shade}"/>`);
      }
    }
    el.pieces.innerHTML = `<defs><clipPath id="atomclip"><path d="${F.hex(0, 0, 22.6)}"/></clipPath></defs>` + svg.join('');
    el.names.innerHTML = words.join('');
    el.shades.innerHTML = shades.join('');
    el.clus.innerHTML = clus.join('');
    el.marks.innerHTML = marks || '';
    const g = [...el.pieces.children].slice(1), w = [...el.names.children], sh = [...el.shades.children];
    bound = items.filter(it => it.t !== 'cells').map(it => ({ it, el: it.t === 'label' ? w.shift() : g.shift(), shade: it.t === 'piece' && it.shade ? sh.shift() : null }));
    drop(zTrack);
    const moves = [];
    for (const it of items) if (it.t === 'piece') { const from = Z.has(it.zkey) ? Z.get(it.zkey) : it.z; if (from !== it.z && ms) moves.push([it.zkey, from, it.z]); else Z.set(it.zkey, it.z); }
    zTrack = moves.length ? V.track({ duration: ms }, p => { for (const [k, a, b] of moves) Z.set(k, mix(a, b, p)); }) : null;
    V.frame();
  };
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
    el.stage.classList.toggle('far', cam.s < 0.55);
    el.stage.classList.toggle('vfar', cam.s < 0.36);
    for (const b of bound) {
      const it = b.it;
      if (it.t === 'piece') {
        // height in the flat: a raised piece is a little larger, over a shadow that falls further from it
        const z = Z.get(it.zkey) || 0, [x, y] = V.project(it.at);
        b.el.setAttribute('transform', `translate(${f2(x)} ${f2(y)}) scale(${(cam.s * (1 + z / 1000)).toFixed(4)})`);
        if (b.shade) { b.shade.setAttribute('cx', f2(it.at[0] + z * 0.2 + 2)); b.shade.setAttribute('cy', f2(it.at[1] + z * 0.42 + 3)); b.shade.style.opacity = it.flat && z < 0.5 ? 0 : Math.min(0.6, 0.3 + z / 100); }
      } else if (it.t === 'rod') for (const p of b.el.children) p.setAttribute('d', path(it.pts.map(q => V.project(q))));
      else if (it.t === 'cord') { const [a, m, e] = [it.a, it.m, it.b].map(q => V.project(q)); for (const p of b.el.children) p.setAttribute('d', `M${f2(a[0])} ${f2(a[1])}Q${f2(m[0])} ${f2(m[1])} ${f2(e[0])} ${f2(e[1])}`); }
      else { const [x, y] = V.project(it.at); b.el.style.transform = `translate(${Math.round(x)}px, ${Math.round(y - (it.rise || 0) * cam.s)}px)`; }
    }
    if (V.onFrame) V.onFrame(); // whatever is placed by the camera outside this view follows it
  };
  // Where a piece will be on the screen once the camera is at c.
  V.box = (kind, id, c) => {
    const it = bound.find(b => b.it.t === 'piece' && b.it.kind === kind && b.it.id === id).it, [x, y] = V.project(it.at, c), r = (kind === 'seal' ? 23 : 25) * c.s;
    return { left: x - r, top: y - r, width: 2 * r, height: 2 * r };
  };
})();
