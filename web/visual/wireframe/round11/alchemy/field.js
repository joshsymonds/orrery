// Round 11, concept "alchemy": the field's model, its placement rule, and what each piece looks like. Places are in
// field units with the centre at 0,0. Height is never a place: it is worked out from a piece's stage and from what
// is open, and is only ever a slight lift over a shadow. view.js places the items made here; app.js owns routes
// and gestures.
(() => {
  const { A, W, REAL, REAL_MORE } = window;
  const F = (window.F = {});
  const R = W.R, HW = R * Math.sqrt(3);
  const CARD = 10, LIFT = 30, CARRY = 22; // heights: a part not yet landed, an opened lineage, a piece in his hand
  const dag = '<sup class="dag">†</sup>';
  const f1 = n => n.toFixed(1);
  const add = (a, b) => [a[0] + b[0], a[1] + b[1]];
  const key = c => c[0] + ',' + c[1];
  const px = ([q, r]) => [HW * (q + r / 2), 1.5 * R * r];
  // A point as a (fractional) cell, and the whole cell nearest to one.
  const cellsOf = ([x, y]) => [x / HW - y / (3 * R), y / (1.5 * R)];
  const snap = ([fq, fr]) => {
    let q = Math.round(fq), r = Math.round(fr);
    const s = Math.round(-fq - fr), dq = Math.abs(q - fq), dr = Math.abs(r - fr), ds = Math.abs(s + fq + fr);
    if (dq > dr && dq > ds) q = -r - s; else if (dr > ds) r = -q - s;
    return [q, r];
  };
  const LUGS = [[0, 0], [1, 0], [1, -1], [0, -1], [-1, 0], [-1, 1], [0, 1]]; // a design's seven cells
  // Every piece keeps room for its words. Under a design: two rows, five cells wide, for its title on two lines,
  // its state and its sentence. Above a seal: two rows for its title on two lines and its code, and (OVER) the two
  // cells its title's top reaches at the widest view, where no piece may stand. Under a part: two rows for its
  // title on three lines.
  const NAME = [[-3, 2], [-2, 2], [-1, 2], [0, 2], [1, 2], [-3, 3], [-2, 3], [-1, 3], [0, 3]];
  const SEAL = [[0, 0], [-1, 0], [1, 0], [-2, -1], [-1, -1], [0, -1], [1, -1], [2, -1], [3, -1], [-1, -2], [0, -2], [1, -2], [2, -2], [3, -2]], OVER = [[1, -3], [2, -3]];
  const PART = [[0, 0], [-1, 0], [1, 0], [-2, 1], [-1, 1], [0, 1], [1, 1], [-2, 2], [-1, 2], [0, 2]]; // a part, a cell each side of it, and its title
  const hex = (x, y, r) => 'M' + [0, 1, 2, 3, 4, 5].map(i => { const a = (Math.PI / 180) * (60 * i - 90); return f1(x + r * Math.cos(a)) + ' ' + f1(y + r * Math.sin(a)); }).join('L') + 'Z';
  Object.assign(F, { R, px, add, cellsOf, snap, hex, LUGS });

  // ------------------------------------------------------------------ the model
  const real = Object.fromEntries(REAL.map(d => [d.id, d]));
  // Every order of a short list, for trying each arrangement of a tier.
  const orders = list => (list.length < 2 ? [list] : list.flatMap((x, i) => orders([...list.slice(0, i), ...list.slice(i + 1)]).map(rest => [x, ...rest])));
  const PLATE = { rel: [0, 0], i: 0 }; // what a part that starts after nothing is rodded to
  // A design's parts stand round its plate, by start order.
  //  - A part that starts after nothing stands beside the plate: such parts are arrayed round it, to its right
  //    and its left by turns, spread over each side, clear of the design's title under the plate and of the cord
  //    that comes down to it.
  //  - A part that starts after others stands further out, in the direction of what it starts after: its tier is
  //    one step further from the plate than the furthest of them.
  //  - Within a tier the order is the one that crosses the fewest rods (every order is tried while there are
  //    few), and parts keep a title's width apart.
  //  - Each stands on a cell, with two rows under it for its title, and moves out a cell at a time until its
  //    cells are clear of the plate, the design's title and the parts placed before it. A rod runs straight
  //    from each part it starts directly after, or from the plate.
  function grow(parts) {
    const by = Object.fromEntries(parts.map(p => [p.id, p]));
    for (const p of parts) p.all = p.after.filter(a => by[a]).map(a => by[a]);
    // a rod is drawn only to the parts it starts directly after: one already implied by another is left out
    const under = (a, p) => p.all.some(u => u === a || under(a, u));
    for (const p of parts) p.ups = p.all.filter(u => !p.all.some(v => v !== u && under(u, v)));
    const depth = p => (p.tier ??= p.ups.length ? 1 + Math.max(...p.ups.map(depth)) : 0);
    parts.forEach(depth);
    const tiers = [];
    for (const p of parts) (tiers[p.tier] ||= []).push(p);
    const rods = parts.flatMap(p => p.ups.map(u => [u, p]));
    const crossings = () => { tiers.forEach(tier => tier.forEach((p, i) => { p.i = i; })); let n = 0; for (let a = 0; a < rods.length; a++) for (let b = a + 1; b < rods.length; b++) if (rods[a][0].tier === rods[b][0].tier && rods[a][1].tier === rods[b][1].tier && (rods[a][0].i - rods[b][0].i) * (rods[a][1].i - rods[b][1].i) < 0) n++; return n; };
    let room = 40000;
    const choices = tiers.map(tier => { const n = [1, 1, 2, 6, 24, 120][tier.length]; if (!n || n > room) return [tier]; room = Math.floor(room / n); return orders(tier); });
    let best = [...tiers], least = Infinity;
    const search = t => { if (t === tiers.length) { const n = crossings(); if (n < least) { least = n; best = [...tiers]; } } else for (const o of choices[t]) { tiers[t] = o; search(t + 1); } };
    search(0);
    best.forEach((tier, t) => { tiers[t] = tier; tier.forEach((p, i) => { p.i = i; }); });
    const from = p => (p.ups.length ? p.ups : [PLATE]), DEG = Math.PI / 180, R0 = 5 * HW, STEP = 4 * HW, APART = 3.8 * HW;
    const roots = tiers[0] || [], sides = [roots.filter((_, i) => !(i % 2)), roots.filter((_, i) => i % 2)];
    sides.forEach((side, s) => side.forEach((p, k) => { const reach = Math.min(50, 25 * (side.length - 1)), off = side.length > 1 ? -reach + (2 * reach * k) / (side.length - 1) : 0; p.ang = (s ? 180 - off : off) * DEG; p.rad = R0; }));
    const taken = new Set([...LUGS, ...NAME, [0, -2], [1, -2], [-1, -1], [1, -1], [0, -3], [1, -3]].map(key)); // the plate, its title, and the way the cord comes down
    tiers.forEach((tier, t) => {
      if (t) {
        for (const p of tier) { const x = p.ups.reduce((n, u) => n + Math.cos(u.ang), 0), y = p.ups.reduce((n, u) => n + Math.sin(u.ang), 0); p.ang = Math.atan2(y, x); if (p.ang < -Math.PI / 2) p.ang += 2 * Math.PI; p.rad = Math.max(...p.ups.map(u => u.rad)) + STEP; }
        // a title's width apart along the tier, each as near the direction it wants as that allows
        const turn = [...tier].sort((a, b) => a.ang - b.ang), want = turn.map(p => p.ang);
        turn.forEach((p, i) => { if (i) p.ang = Math.max(p.ang, turn[i - 1].ang + APART / p.rad); });
        const slip = turn.reduce((n, p, i) => n + want[i] - p.ang, 0) / turn.length;
        for (const p of turn) p.ang += slip;
      }
      for (const p of tier) {
        for (let out = 0; ; out++) {
          const rel = snap(cellsOf([(p.rad + out * HW) * Math.cos(p.ang), (p.rad + out * HW) * Math.sin(p.ang)])), cells = PART.map(n => key(add(rel, n)));
          if (out > 40 || !cells.some(c => taken.has(c))) { p.rel = rel; p.rad += out * HW; for (const c of cells) taken.add(c); break; }
        }
      }
    });
    for (const p of parts) { p.h = ['gold', 'mould'].includes(p.st) ? 0 : 1; p.ways = from(p).map(u => ({ from: u, pts: [px(u.rel), px(p.rel)] })); }
    return parts;
  }
  // A design and its parts, with their words. nm is the title; why is the description, which nothing is without:
  // where this drawing has written none, it is the real title, which is a sentence. real keeps the real title.
  const design = (r, o) => ({ id: r.id, conv: r.conv, real: r.title, nm: W.TITLES[r.id], sig: A.sigilFor(r.title), why: r.title, ...o,
    parts: r.parts.map(p => ({ ...p, real: p.title, nm: W.TITLES[p.id] || W.TITLES[r.id], sig: A.sigilFor(p.title), why: p.title, ...(o.parts || {})[p.id] })) });
  // A design is being shaped (no contract yet), open (some part not landed) or gold (every part landed). A gold
  // design is folded: its parts are set in its rim. If a landed part tarnishes, that part alone unfolds.
  // A design's area has a name of two or three words, for the widest views. In the product a model writes it with
  // the title; here it is the head of the title.
  const SMALL = new Set(['the', 'a', 'an', 'and', 'of', 'to', 'on', 'in', 'for', 'its', 'their', 'by', 'with', 'never', 'each', 'every', 'that', 'is', 'are', 'at']);
  F.area = d => { const w = d.nm.split(':')[0].split(' '), cut = w.length <= 3 ? w : w.slice(0, 3); while (cut.length > 1 && SMALL.has(cut[cut.length - 1].toLowerCase())) cut.pop(); return cut.join(' ').replace(/[,;.]+$/, ''); };
  F.stateOf = d => (!d.parts.length ? 'shaping' : d.parts.every(p => p.st === 'gold') ? 'gold' : 'open');
  const standing = d => { const open = d.parts.filter(p => p.st !== 'gold'); return open.every(p => p.st === 'tarnish') ? open : d.parts; };
  const orphan = p => p.st === 'quick' && !p.holder;
  F.partOf = (m, id) => { for (const d of m.designs) { const p = d.parts.find(q => q.id === id); if (p) return { d, p }; } return null; };
  F.lineage = (m, cid) => [cid, ...m.designs.filter(d => d.conv === cid).flatMap(d => [d.id, ...d.parts.map(p => p.id)])];
  // What a part asks of him: nothing, unless it needs him.
  F.askOf = p => (p.st === 'wait' ? W.WORK[p.id].ask : null);

  // A part that is being built and has no step running: stalled. Its steering conversation is told; it is not his.
  // What needs him: almost never anything. Only a part that cannot go on without his call (st 'wait').
  const needs = m => m.designs.flatMap(d => d.parts.filter(p => p.st === 'wait').map(p => ({ ...W.NEEDS, conv: d.conv, design: d.id, part: p.id })));
  // The designs that are proposed and ready for him to begin.
  F.ready = m => m.designs.filter(d => d.parts.some(p => p.st === 'mould'));
  // The parts in flight, the one that moved last first; a stalled one is among them, and is not counted as building.
  F.building = m => F.live(m).filter(x => !orphan(x.p)).length;
  // The parts in flight, the one that moved last first.
  F.live = m => m.designs.flatMap(d => d.parts.filter(p => p.st === 'quick' || p.st === 'tarnish').map(p => ({ d, p }))).sort((a, b) => a.p.age - b.p.age);
  // ------------------------------------------------------------------ clusters
  // A cluster is made by where pieces stand, and by nothing else.
  //  - A unit is a conversation with the designs it directs that stand by it, or one unattached design. A design
  //    that stands far from its conversation (further than OWN from the seal and from every design that is with
  //    it) is a unit by itself: it clusters with what it stands among, and its cord crosses the border.
  //  - Two units are near when a seal or a plate of one stands within LINK of a seal or a plate of the other.
  //    Units joined by nearness, two or more, are a cluster.
  // So a design tied to a conversation far away is not pulled into that conversation's cluster, and does not
  // stretch the cluster out to reach it. A design's own parts are always inside its cluster's border.
  // The rule, the cells and the names are the same in the phone's view (../alchemy-mobile/model.js): both draw the
  // same clusters on the same cells.
  const LINK = 290, OWN = 450;
  const STOP = new Set(['orrery', 'every', 'their', 'which', 'conversation', 'conversations', 'never', 'another', 'whose', 'while', 'there', 'where', 'other', 'first']);
  // A stand-in for the model's name, when the drawing has none: the two words these pieces share most.
  const words = g => {
    const n = {};
    for (const u of g) for (const w of new Set([u.seal ? u.seal.label : '', ...u.designs.map(d => d.real || d.nm)].join(' ').toLowerCase().match(/[a-z]{5,}/g) || [])) if (!STOP.has(w)) n[w] = (n[w] || 0) + 1;
    return Object.keys(n).sort((a, b) => n[b] - n[a]).slice(0, 2).map(w => w[0].toUpperCase() + w.slice(1)).join(' & ') + dag;
  };
  // A cluster is drawn on the grid: the cells its pieces and their words keep, with one cell more all round, and
  // the cells under each cord and each nearness that holds it together, so it is one shape.
  const ring = cells => cells.flatMap(c => [c, ...LUGS.slice(1).map(n => add(c, n))]);
  const along = (p, q) => { const n = Math.ceil(Math.hypot(q[0] - p[0], q[1] - p[1]) / 30) || 1; return Array.from({ length: n + 1 }, (_, i) => snap(cellsOf([p[0] + ((q[0] - p[0]) * i) / n, p[1] + ((q[1] - p[1]) * i) / n]))); };
  function clusters(m) {
    const gap = (a, b) => Math.hypot(px(a.at)[0] - px(b.at)[0], px(a.at)[1] - px(b.at)[1]);
    const units = m.designs.filter(d => !m.convos.some(c => c.id === d.conv)).map(d => ({ id: d.id, designs: [d] }));
    for (const c of m.convos) {
      // the designs that stand by their conversation, reached from its seal one near neighbour at a time
      const mine = m.designs.filter(d => d.conv === c.id), by = [c];
      for (let i = 0; i < by.length; i++) for (const d of mine) if (!by.includes(d) && gap(by[i], d) <= OWN) by.push(d);
      units.push({ id: c.id, seal: c, designs: by.slice(1) }, ...mine.filter(d => !by.includes(d)).map(d => ({ id: d.id, designs: [d] })));
    }
    for (const u of units) u.pts = [...(u.seal ? [px(u.seal.at)] : []), ...u.designs.map(d => px(d.at))];
    const group = new Map(units.map(u => [u, [u]])), links = [];
    for (let i = 0; i < units.length; i++) for (let j = i + 1; j < units.length; j++) {
      let best = null;
      for (const p of units[i].pts) for (const q of units[j].pts) { const l = Math.hypot(p[0] - q[0], p[1] - q[1]); if (l <= LINK && (!best || l < best[0])) best = [l, p, q]; }
      if (!best) continue;
      links.push([units[i], best[1], best[2]]);
      const a = group.get(units[i]), b = group.get(units[j]);
      if (a !== b) { a.push(...b); b.forEach(u => group.set(u, a)); }
    }
    const taken = new Set();
    // what a cluster's name must keep off, as [left, right, top, bottom]: every seal with the name above it, and
    // every plate and standing part with the name below it
    const boxes = [...m.convos.map(c => px(c.at)).flatMap(([x, y]) => [[x - 26, x + 26, y - 26, y + 26], [x - 124, x + 124, y - 106, y - 28]]),
      ...m.designs.flatMap(d => { const [x, y] = px(d.at); return [[x - 52, x + 52, y - 52, y + 52], [x - 124, x + 124, y + 58, y + 150], ...standing(d).map(p => px(add(d.at, p.rel))).map(([qx, qy]) => [qx - 72, qx + 72, qy - 26, qy + 100])]; })];
    return [...new Set(group.values())].filter(g => g.length > 1).map(g => {
      const ids = g.map(u => u.id).sort(), has = new Set(g.flatMap(u => [u.id, ...u.designs.map(d => d.id)])), mine = g.map(u => m.cname[u.id]).find(Boolean) || {};
      const known = W.CLUSTERS.filter(k => k.of.every(id => ids.includes(id))).sort((a, b) => b.of.length - a.of.length)[0];
      const about = m.groups && [...m.groups].sort((a, b) => b.of.filter(id => ids.includes(id)).length - a.of.filter(id => ids.includes(id)).length)[0].name + dag;
      const reach = [...g.flatMap(u => [...(u.seal ? ring(SEAL.map(n => add(u.seal.at, n))) : []), ...u.designs.flatMap(d => ring(foot(d))), ...(u.seal ? u.designs.flatMap(d => ring(along(px(u.seal.at), px(d.at)))) : [])]), ...links.filter(l => g.includes(l[0])).flatMap(l => ring(along(l[1], l[2])))];
      // a part that stands by itself far from its plate (a landed part that has tarnished) keeps the cells under its rod, so it is no island
      for (const u of g) for (const d of u.designs) for (const p of standing(d)) if (Math.max(Math.abs(p.rel[0]), Math.abs(p.rel[1]), Math.abs(p.rel[0] + p.rel[1])) > 5 && !p.ways.some(w => standing(d).includes(w.from))) reach.push(...ring(along(px(d.at), px(add(d.at, p.rel)))));
      const mid = g.flatMap(u => u.pts).reduce((a, p, _, all) => [a[0] + p[0] / all.length, a[1] + p[1] / all.length], [0, 0]);
      // his own name and colour win; then the model's; then, where the drawing has neither, a stand-in
      return { key: ids.join('+'), units: g, has, mid, reach, mine, name: mine.name || (known ? known.name : about || words(g)), hue: mine.hue || (known && known.hue) };
    }).sort((a, b) => Math.round(a.mid[1] / 500) - Math.round(b.mid[1] / 500) || a.mid[0] - b.mid[0]).map((k, i) => {
      // a cell two clusters reach stays with the first
      const cells = [...new Map(k.reach.map(c => [key(c), c])).values()].filter(c => !taken.has(key(c))), set = new Set(cells.map(key));
      set.forEach(c => taken.add(c));
      // its name stands on its upper border, at the place along it that is clearest of the pieces of other clusters,
      // and of those the nearest its middle
      const others = [...m.convos.filter(c => !k.has.has(c.id)).map(c => px(c.at)), ...m.designs.filter(d => !k.has.has(d.id)).map(d => px(d.at))];
      // (the upper border is the outline's: a cell under a gap inside the cluster is not on it)
      const tops = cells.filter(c => !set.has(key(add(c, [0, -1]))) && !set.has(key(add(c, [1, -1])))).map(c => { const [x, y] = px(c); return [x, y - R]; })
        .filter(([x, y]) => !cells.some(c => { const [cx, cy] = px(c); return cy < y - R && Math.abs(cx - x) < HW; }));
      const clear = ([x, y]) => Math.min(260, ...others.map(o => Math.hypot(o[0] - x, o[1] - y + 40))) - 0.25 * Math.abs(x - k.mid[0]) - 0.5 * Math.max(0, y - k.mid[1]);
      // and never where the name would lie on a piece or on a piece's own name, this cluster's included
      const half = 6.4 * k.name.replace(/<.*$/, '').length + 20, free = tops.filter(([x, y]) => !boxes.some(b => x + half > b[0] && x - half < b[1] && y + 6 > b[2] && y - 24 < b[3]));
      return { ...k, hue: k.hue || W.CLUSTER_HUES[i % W.CLUSTER_HUES.length], cells, set, label: (free.length ? free : tops).reduce((a, b) => (clear(b) > clear(a) ? b : a)) };
    });
  }
  // What the view draws for a cluster: its cells tinted, a border along the grid wherever a cell of it meets one
  // that is not, and its name on its upper border. skip: cells that are tinted already; a proposed cluster draws
  // only what it would add, and stands its name on the top of that, where it is clearest of the points in avoid.
  const SIDE = [[1, 2], [0, 1], [5, 0], [4, 5], [3, 4], [2, 3]]; // the corners of the side a cell shares with each neighbour, in LUGS order
  const corner = ([x, y], i) => { const a = (Math.PI / 180) * (60 * i - 90); return f1(x + R * Math.cos(a)) + ' ' + f1(y + R * Math.sin(a)); };
  // Where the pieces and their words are: each seal and the title over it, each design and the title under it,
  // each standing part's title. A proposed cluster's name keeps off these.
  F.wordsAt = m => [...m.convos.flatMap(c => { const [x, y] = px(c.at); return [[x, y], [x, y - 62]]; }),
    ...m.designs.flatMap(d => { const [x, y] = px(d.at); return [[x, y], [x, y + 96], ...standing(d).map(p => { const q = px(add(d.at, p.rel)); return [q[0], q[1] + 50]; })]; })];
  F.clusterItems = (k, cls = '', skip, avoid, span) => {
    const cells = skip ? k.cells.filter(c => !skip.has(key(c))) : k.cells, set = skip ? new Set(cells.map(key)) : k.set;
    const room = ([x, y]) => Math.min(...avoid.map(p => Math.hypot(Math.max(Math.abs(p[0] - x) - 260, 0), p[1] - y))); // how far the name's line is from the nearest thing's words
    // a proposed cluster's name: on the upper or lower border of its new cells, wherever is clearest of the pieces
    // and their words, and inside the field's span
    const edge = (n, dy) => cells.filter(c => n.every(d => !set.has(key(add(c, d))))).map(px).map(p => [p[0], p[1] + dy]);
    const spots = skip && [...edge([[0, -1], [1, -1]], -R), ...edge([[0, 1], [-1, 1]], R + 22)], inside = skip && spots.filter(p => p[0] > span[0] && p[0] < span[1]);
    const top = skip && (inside.length ? inside : spots).reduce((a, b) => (room([b[0], b[1] - 9]) > room([a[0], a[1] - 9]) ? b : a));
    return [{ t: 'cells', key: k.key, hue: k.hue, cls, ord: -3, fill: cells.map(c => hex(...px(c), R + 0.4)).join(''),
      edge: cells.flatMap(c => LUGS.slice(1).map((n, i) => (set.has(key(add(c, n))) ? '' : `M${corner(px(c), SIDE[i][0])}L${corner(px(c), SIDE[i][1])}`))).join('') },
    { t: 'label', cls: `cl ${cls}`, key: k.key, at: top || k.label, style: `--h:${k.hue}`, html: cls === 'pending' ? '<i>naming…</i>' : `${cls === 'proposed' ? '' : A.ui('move', 12)}<b>${k.name}</b>${cls === 'proposed' ? '<i>proposed</i>' : ''}`, ord: -1 }];
  };

  // No two pieces that stand on the plate carry the same sigil: where the drawing vocabulary gives two the same,
  // the later one takes a small mark in a corner. (In the product the drafter is shown the sigils already in use.)
  const MARKS = ['spark', 'drop', 'moon', 'delta', 'one', 'cross', 'dots3', 'key', 'pin', 'bell'], CORNERS = [[41, 41], [7, 41], [41, 7], [7, 7]];
  function finish(m) {
    const seen = new Map();
    for (const d of m.designs) {
      grow(d.parts);
      for (const x of [d, ...standing(d)]) { const n = seen.get(x.sig) || 0; seen.set(x.sig, n + 1); if (n) x.sig += ` ${MARKS[(n - 1) % 10]}@${CORNERS[Math.floor((n - 1) / 10) % 4].join(',')},12`; }
    }
    m.needs = needs(m);
    for (const c of m.convos) c.asks = m.needs.some(w => w.conv === c.id);
    m.clusters = clusters(m);
    return m;
  }

  // The field as it is (now); a moment before Engine work landed (land); with a landed part tarnished (tarnish); with
  // the contract stage replayed (many); with round 9 as it was proposed (accept); or with thirty conversations and
  // a hundred designs (scale). ed holds what he has done in this sitting: places, ties, things begun, answers given.
  F.build = (variant, ed, project = 'orrery') => {
    if (variant === 'scale') return scale();
    // The field is one project directory's. Orrery's is built from its real designs; another project's from what
    // sheets.js gives it. What he made in this sitting stands in the project he made it in.
    const field = (W.FIELDS || {})[project], here = x => (x.project || 'orrery') === project;
    const convos = [...(field ? field.convos : W.CONVOS), ...ed.convos.filter(here)].map(c => ({ ...c }));
    let designs = (field ? field.designs.map(d => ({ ...d, parts: d.parts.map(q => ({ ...q })) })) : Object.keys(W.DRAWN).map(id => design(real[id], W.DRAWN[id])))
      .concat([...(field ? field.loose : W.LOOSE), ...ed.designs.filter(here)].map(l => ({ ...l, conv: l.conv || null, parts: [] })));
    const part = id => F.partOf({ designs }, id);
    // a moment before Engine work landed: the design that began after it does not stand yet
    if (variant === 'land') { designs = designs.filter(d => d.id !== 'fleet-skew'); Object.assign(part('host-engine-work').p, { st: 'quick', batches: 2, prog: 4, of: 4, tasks: [9, 9], holder: 'release', step: 'tagging the release as v0.86.276', age: 0 }); }
    // the rare thing: a part that cannot go on without his call, until he has answered it
    // then it goes on, doing what he picked
    if (variant === 'now' && ed.need && !field) Object.assign(part(W.NEEDS.part).p, W.NEEDS.as, W.NEEDS.part in ed.answered ? { ...W.NEEDS.then[ed.answered[W.NEEDS.part]], age: 0 } : { st: 'wait' });
    if (variant === 'tarnish') Object.assign(part(W.TARNISH.part).p, { st: 'tarnish', ...W.TARNISH });
    if (variant === 'many') {
      convos.push({ ...W.ENDED[0] });
      designs.push({ ...W.STAGE, parts: W.STAGE.parts.map(p => ({ ...p, nm: W.TITLES[p.id], real: real[p.id].title, host: 'vermissian', ...(ed.beats[p.id] ? { age: 0, holder: p.holder || ed.beats[p.id], step: p.step || 'reading where it stopped to plan on' } : {}) })) });
    }
    // a moment of one design's filling: its parts stand as they did then
    const mo = (W.MOMENTS || {})[variant]; // the moments are in sheets.js; without it the field is built as it is today
    if (mo) {
      if (mo.before) designs = designs.filter(d => !mo.before.includes(d.id)); // designs that began only after this moment
      for (const [id, o] of Object.entries(mo.parts)) Object.assign(part(id).p, o);
    }
    for (const id of ed.batch || []) part(id).p.batches = (part(id).p.batches || 0) + 1; // a batch of his passing, replayed
    for (const id of ed.landed || []) Object.assign(part(id).p, { st: 'gold' });
    // a proposal: every part a mould. Accepted, all of them start, in start order.
    const offered = variant === 'accept' ? W.ACCEPT.design : mo && mo.offer ? mo.design : null;
    if (offered) for (const p of designs.find(d => d.id === offered).parts) {
      Object.assign(p, { st: 'mould', tag: '' });
      if (ed.accepted) Object.assign(p, p.after.length ? { st: 'lead' } : { st: 'quick', prog: 0, of: 6, tasks: [0, 0], holder: 'planner', step: 'reading the contract to plan its tasks', age: 0, host: 'vermissian' });
    }
    // a title he has written is his until he hands it back
    const titles = ed.titles || {};
    for (const c of convos) if (titles[c.id]) Object.assign(c, { title: titles[c.id], mine: true });
    for (const d of designs) for (const x of [d, ...d.parts]) if (titles[x.id]) Object.assign(x, { nm: titles[x.id], mine: true });
    for (const d of designs) { if (d.id in ed.conv) d.conv = ed.conv[d.id]; if (ed.at[d.id]) d.at = ed.at[d.id]; }
    for (const c of convos) if (ed.at[c.id]) c.at = ed.at[c.id];
    return finish({ convos, designs, cname: ed.cname, shelf: field ? [] : REAL.filter(r => !designs.some(d => d.id === r.id)), older: 0, proposed: (mo && mo.when) || W.ACCEPT.when, project, since: field ? field.since : W.SINCE });
  };
  // The field at scale. Twenty-seven real conversations and three invented ones; the project's 66 real designs and
  // 34 real epics from before designs existed, each standing as a design of one; nothing dismissed from these, and
  // six months of earlier work put away. A seal's place is his: here, six gatherings by subject. Each design then takes
  // the free place nearest a point just below its seal. This is the placement rule, run a hundred times; the
  // clusters are whatever nearness then makes.
  function scale() {
    const S = W.SCALE, used = new Set([...W.CONVOS, ...W.ENDED].map(c => c.code));
    const made = ['A brainstorm about epics on other machines', 'Steering the round 9 build', 'A question about the inbox'].map((label, i) => ({ id: 'x' + i, label, title: label, now: 'An invented conversation, added so the field at scale has thirty.', host: 'gnomon', inv: true }));
    const more = REAL_MORE.convos.map(c => ({ ...c, title: W.CONV_WORDS[c.id][0], now: W.CONV_WORDS[c.id][1] }));
    const convos = [...W.CONVOS, ...W.ENDED, ...more, ...made].map(c => { const code = c.code || A.nextCode(used); used.add(code); return { state: 'idle', ...c, code }; });
    const own = id => convos.some(c => c.id === id), bare = convos.filter(c => !REAL.some(r => r.conv === c.id) && !REAL_MORE.old.some(o => o.conv === c.id));
    const work = [...REAL.map(r => design(r, { ...W.DRAWN[r.id], fresh: null, at: null })), ...REAL_MORE.old.map((o, i) => design({ id: o.id, title: o.title, conv: own(o.conv) ? o.conv : bare[i % bare.length].id, parts: [{ id: o.id, title: o.title, after: [], st: 'gold', tag: '', host: 'vermissian' }] }, {}))];
    const m = { convos: [], designs: [], cname: {}, groups: S.groups, shelf: [], older: S.shelf, far: true };
    work.forEach(d => grow(d.parts));
    for (const g of S.groups) g.of.forEach((id, i) => { const [col, row] = add(g.at, S.seats[i]); m.convos.push({ ...convos.find(c => c.id === id), at: [col - (row - (row & 1)) / 2, row] }); });
    for (const c of m.convos) for (const d of work.filter(x => x.conv === c.id)) m.designs.push({ ...d, at: F.freeNear(m, d, add(c.at, [-1, 3])) });
    return finish(Object.assign(m, { project: 'orrery', since: W.SINCE }));
  }

  // ------------------------------------------------------------------ placement
  // The cells a piece keeps: a design's plate, its name, and its standing parts with their names and the run of
  // each rod into them; a seal and the code and true name above it. Nothing else keeps a cell: work that has been
  // dismissed is put away, not here.
  const foot = d => [...LUGS, ...NAME, ...standing(d).flatMap(p => PART.map(n => add(p.rel, n)))].map(c => add(d.at, c));
  const sealFoot = c => [...SEAL, ...OVER].map(n => add(c.at, n));
  // Every kept cell and what keeps it. Two pieces on one cell is a fault in the drawing, and is reported.
  F.taken = (m, report) => {
    const t = new Map();
    const put = (c, what) => { const k = key(c); if (report && t.has(k) && t.get(k) !== what) report(`cell ${k}: ${t.get(k)} and ${what}`); t.set(k, what); };
    LUGS.forEach(c => put(c, 'the centre'));
    m.convos.forEach(c => sealFoot(c).forEach(x => put(x, A.code(c.code).name)));
    m.designs.forEach(d => foot(d).forEach(x => put(x, d.id)));
    return t;
  };
  // Where pieces settle when he sets them down at these places: there, when it is clear; else the nearest clear
  // place to it. A drop is never refused. at: a place for each piece that moves, by id; the pieces keep their
  // places among themselves. suits: a further test a place must pass, when one can.
  const SPIRAL = [];
  for (let q = -14; q <= 14; q++) for (let r = -14; r <= 14; r++) SPIRAL.push([q, r]);
  SPIRAL.sort((a, b) => Math.hypot(...px(a)) - Math.hypot(...px(b)));
  F.settle = (m, at, suits) => {
    const t = F.taken({ ...m, convos: m.convos.filter(c => !at[c.id]), designs: m.designs.filter(d => !at[d.id]) });
    const clear = off => m.convos.every(c => !at[c.id] || sealFoot({ at: add(at[c.id], off) }).every(x => !t.has(key(x))))
      && m.designs.every(d => !at[d.id] || foot({ ...d, at: add(at[d.id], off) }).every(x => !t.has(key(x))));
    const shift = off => Object.fromEntries(Object.entries(at).map(([id, c]) => [id, add(c, off)]));
    return shift((suits && SPIRAL.find(off => clear(off) && suits(shift(off)))) || SPIRAL.find(clear));
  };
  // Where pieces are set down to join a cluster: the clear place nearest its middle that is near enough to its
  // pieces to belong, not jammed among them, and not so near anything else that it would pull another cluster in.
  F.join = (m, k, who) => {
    const ids = new Set(who.map(x => x.id)), own = k.units.flatMap(u => u.pts), rest = [...m.convos, ...m.designs].filter(x => !k.has.has(x.id) && !ids.has(x.id)).map(x => px(x.at));
    const gap = (a, b) => Math.min(...a.flatMap(p => b.map(q => Math.hypot(p[0] - q[0], p[1] - q[1])))), by = snap(cellsOf([k.mid[0] - px(who[0].at)[0], k.mid[1] - px(who[0].at)[1]]));
    return F.settle(m, Object.fromEntries(who.map(x => [x.id, add(x.at, by)])), at => { const set = Object.values(at).map(px); const g = gap(set, own); return g > 0.75 * LINK && g <= LINK && gap(set, rest) > LINK; });
  };
  // The clear place nearest a point, for a design he did not place himself.
  F.freeNear = (m, d, around) => F.settle({ ...m, designs: [...m.designs, { ...d, at: around }] }, { [d.id]: around })[d.id];
  // The points a camera must hold to show these pieces whole, with their names.
  F.extent = (m, ids) => {
    const pts = [], box = ([x, y], rx, up, down) => pts.push([x - rx, y - up], [x + rx, y + down]);
    for (const c of m.convos) if (!ids || ids.has(c.id)) box(px(c.at), 128, 110, 34);
    if (!ids) for (const k of m.clusters) pts.push([k.label[0], k.label[1] - 30]); // and the clusters' names, on their upper borders
    for (const d of m.designs) if (!ids || ids.has(d.id)) { box(px(d.at), 128, 72, 144); for (const p of standing(d)) if (!ids || ids.has(p.id)) box(px(add(d.at, p.rel)), 74, 30, 104); }
    return pts;
  };

  // ------------------------------------------------------------------ what a piece looks like
  // Every piece is drawn about 0,0 in its own units.
  const lugs = (cls, dy = 0) => LUGS.map(c => { const [x, y] = px(c); return `<path class="${cls}" d="${hex(x, y + dy, R - 1.2)}"/>`; }).join('');
  const arc = (r, a0, a1) => { const p = a => [r * Math.cos(a), r * Math.sin(a)].map(f1).join(' '); return `M${p(a0)}A${r} ${r} 0 ${a1 - a0 > Math.PI ? 1 : 0} 1 ${p(a1)}`; };
  // Progress is one mark everywhere, in one colour: it traces the piece's own outline, from the top, clockwise,
  // over a dim track, and never leaves the shape. A part's is the edge of its hexagon, as far as its requirements
  // are proven. A design's is the edge of its circle, as far as its parts' work adds up to. An epic's own colour
  // says which epic it is (its fill, its number) and is never the colour of progress.
  F.done = x => (x.parts ? (x.parts.length ? x.parts.reduce((n, p) => n + F.done(p), 0) / x.parts.length : 0) : x.st === 'gold' || x.st === 'tarnish' ? 1 : (x.st === 'quick' || x.st === 'wait') && x.of ? Math.max(0.05, Math.min(0.97, x.prog / x.of)) : 0);
  F.trace = (x, r) => {
    const f = F.done(x), whole = f > 0.999, shape = x.parts ? null : hex(0, 0, r);
    if (shape) return `<path class="pt" d="${shape}"/>${f > 0 ? `<path class="pa" pathLength="1"${whole ? '' : ` stroke-dasharray="${f.toFixed(3)} 1"`} d="${shape}"/>` : ''}`;
    return `<circle class="pt" r="${r}"/>${whole ? `<circle class="pa" r="${r}"/>` : f > 0 ? `<path class="pa" d="${arc(r, -Math.PI / 2, -Math.PI / 2 + f * 2 * Math.PI)}"/>` : ''}`;
  };
  // Where a part runs, or ran: its machine. One that has not started has run nowhere. The engine records the host
  // of a step, not of an epic; what a landed part ran on is invented here.
  const HOSTS = Object.keys(W.HOSTS), pick = id => [...id].reduce((n, ch) => (n * 31 + ch.charCodeAt(0)) % 997, 7);
  F.hostOf = p => (p.st === 'lead' || p.st === 'mould' ? '' : p.host || HOSTS[pick(p.id) % HOSTS.length]);
  // What a piece has cost: tokens where its project's account is a subscription, dollars where it is billed. A
  // part that has not started has cost nothing; a design's is the sum of its parts'. Every figure is invented.
  F.costOf = x => (x.parts ? x.parts.reduce((n, p) => n + F.costOf(p), 0) : x.st === 'lead' || x.st === 'mould' ? 0 : Math.round((0.6 + (pick(x.id) % 90) / 10) * (x.code ? 0.7 : Math.max(0.2, F.done(x))) * 10) / 10);
  F.costSays = (n, m) => (!n ? '' : W.BILLED.includes(m.project) ? `$${(n * 3.1).toFixed(2)}${dag}` : `${n.toFixed(1)}M tokens${dag}`);
  // A design's parts by machine: [host, how many], the busiest first.
  F.split = d => HOSTS.map(h => [h, d.parts.filter(p => F.hostOf(p) === h).length]).filter(x => x[1]).sort((a, b) => b[1] - a[1]);
  // a piece's machine, as its letter: drawn only under the Machines lens
  const hostTab = (host, x, y) => (host ? `<g class="host" transform="translate(${x} ${y})"><rect x="-7.5" y="-7.5" width="15" height="15" rx="3.5"/><text y="3.4">${W.HOSTS[host].tab}</text></g>` : '');
  const asks = d => d.parts.some(p => p.st === 'wait');
  // How warm a part being built is: 1 the moment it moves, falling steadily with the minutes since. No threshold.
  const warmth = p => Math.exp(-p.age / 16);
  // A design is a circle among raised hexes; the hexes wear its area's colour, and nothing else about them changes.
  // Under the Machines lens a ring round it is split by where its parts run.
  const plate = d => {
    let at = 0;
    const split = F.split(d), n = split.reduce((k, x) => k + x[1], 0), ms = split.map(([h, k]) => { const a0 = -Math.PI / 2 + (at / n) * 2 * Math.PI; at += k; return split.length === 1 ? `<circle class="hsp" r="48" style="--m:${W.HOSTS[h].hue}"/>` : `<path class="hsp" style="--m:${W.HOSTS[h].hue}" d="${arc(48, a0 + 0.04, -Math.PI / 2 + (at / n) * 2 * Math.PI - 0.04)}"/>`; }).join('');
    return `${asks(d) ? '<circle class="glow g-wait" r="80"/>' : ''}${lugs('side', 4)}${lugs('lug')}<circle class="bez" r="42"/>${F.trace(d, 39.5)}<circle class="well" r="34"/>${A.sigilG(d.sig, 46, 2.1)}${ms}<circle class="lin" r="47"/>`;
  };
  // A part is a hex in its own colour, with its sigil: a faint tint before it starts, a wash while it is built,
  // solid once landed. Its progress runs round its own edge. Nothing on it moves by itself: a pulse is one real event.
  function atom(p) {
    const glow = p.st === 'wait' ? '<circle class="flare f2" r="58"/><circle class="flare" r="42"/><circle class="glow g-wait" r="48"/>' : '';
    const body = p.st === 'mould' ? `<path class="pl" d="${hex(0, 0, 24)}"/><path class="pit" d="${hex(0, 2.6, 19.5)}"/>` : `${p.h ? `<path class="side" d="${hex(0, 4, 24)}"/>` : ''}<path class="pl" d="${hex(0, 0, 24)}"/>`;
    const mark = p.st === 'wait' ? '<g class="flag" transform="translate(16 -17)"><circle r="7.5"/><path d="M-2.2 -2.4a2.3 2.3 0 1 1 3.4 2c-.8.5-1.2.9-1.2 1.8M0 4.2v.2"/></g>' : '';
    return `${glow}${body}<path class="tin" d="${hex(0, 0, 19)}"/>${F.trace(p, 23)}${A.sigilG(p.sig, 28, 1.7)}${mark}${hostTab(F.hostOf(p), 20, 20)}<path class="lin" d="${hex(0, 0, 35)}"/>`;
  }
  function seal(c) {
    const under = (c.asks ? '<circle class="glow g-wait" r="50"/><circle class="ask" r="25.8"/>' : '') + (c.state === 'working' ? '<circle class="busy" r="27.5"/>' : '');
    const bad = c.state === 'failed' ? '<g class="bad" transform="translate(-17 16)"><circle r="7.5"/><path d="M-2.8 -2.8l5.6 5.6M2.8 -2.8l-5.6 5.6"/></g>' : '';
    return `${under}${A.sealG(c.code)}${bad}${hostTab(c.host, 18, 17)}<circle class="lin" r="31"/>`;
  }
  // A cord sags a little on its way from the seal to the design. It is drawn over every piece it crosses, the
  // design's own raised hexes among them, from the seal's edge to the design's circle, where its knot is. The view
  // finds both ends, since how large a seal and a circle are drawn depends on the camera.
  const cordMid = (a, b) => {
    const dx = b[0] - a[0], dy = b[1] - a[1], len = Math.hypot(dx, dy) || 1, sag = Math.min(30, len * 0.11);
    return [(a[0] + b[0]) / 2 + (dy / len) * sag * (dx < 0 ? 0.5 : -0.5), (a[1] + b[1]) / 2 + sag * 0.7];
  };
  F.cord = (a, b, o) => ({ t: 'cord', a, m: cordMid(a, b), b, ...o });

  // ------------------------------------------------------------------ words
  const ago = n => (n ? `${n} m` : 'now');
  // The one line under a design's name: how its work stands, in plain counts. Nothing once it is all landed.
  F.lineOf = d => {
    const n = d.parts.length, g = d.parts.filter(p => p.st === 'gold').length, mould = d.parts.filter(p => p.st === 'mould').length, b = d.parts.filter(p => p.st === 'quick' && !orphan(p)).length, s = d.parts.filter(orphan).length;
    const going = `${b ? `<i class="run">${b} building</i> · ` : ''}${s ? `${s} stalled${dag} · ` : ''}`;
    if (d.parts.some(p => p.st === 'wait')) return '<i class="asks">needs you</i>';
    if (mould) return `${going}${mould} proposed · ready to begin`;
    if (d.parts.some(p => p.st === 'tarnish')) return `<i class="verd">a live check failed${dag}</i>`;
    if (!d.conv) return 'no conversation';
    if (!n) return d.shaping ? `shaping · ${d.shaping}` : 'shaping';
    if (g === n) return d.fresh ? `<i class="gold">landed ${d.fresh}</i>` : '';
    return `${going}${g} of ${n} landed`;
  };
  // What the work on a part is doing now, in plain words; and who is doing it, where, and when it last moved.
  F.stepOf = p => (orphan(p) ? `stalled${dag}: no step is running` : p.step);
  F.whoOf = p => (orphan(p) ? `${ago(p.age)} since it last moved` : `${p.holder}${dag} on ${p.host} · ${ago(p.age)}`);
  // The same in a word, for the widest view: what kind of work, and when it last moved.
  const VERB = { planner: 'planning', implementer: 'writing', gate: 'checking', integrate: 'integrating', judge: 'judging', reviewer: 'reviewing', release: 'releasing' };
  F.verbOf = p => (orphan(p) ? `stalled · ${ago(p.age)}` : `${VERB[p.holder]} · ${ago(p.age)}`);
  // Under a part's name, when it is not being built: only what its look does not already say.
  F.wordOf = p => (p.st === 'wait' ? '<i class="asks">needs you</i>' : p.st === 'mould' ? 'proposed' : '');
  // What Alt writes on every piece in place of its usual line: how far along, who holds it, under which tag.
  const detail = p => (p.st === 'gold' ? p.tag || 'landed' : p.st === 'quick' || p.st === 'tarnish' ? `${p.prog}/${p.of} · ${p.holder || 'no one'}` : p.queued ? `queued, ${p.queued} ahead${dag}` : p.st === 'mould' ? 'proposed' : p.st === 'wait' ? 'needs you' : '');

  // ------------------------------------------------------------------ the items the view places
  // o.up: ids of the open lineage, which lifts; o.carried: ids in his hand;
  // o.settled: the keys of the clusters as they stood before he picked something up (a cluster whose
  // gathering has changed since says "naming…" until he lets go and a model has named it); o.over: more items, drawn above the
  // rest. Items are painted in order: what is up is painted last.
  F.items = (m, o = {}) => {
    const up = o.up || new Set(), carried = o.carried || new Set(), by = Object.fromEntries(m.convos.map(c => [c.id, c])), out = [];
    const lk = (...ids) => ids.join(' '), put = (top, rank, it) => out.push({ ...it, ord: (top ? 10 : 0) + rank });
    const lens = host => (host ? `--m:${W.HOSTS[host].hue}` : ''), hostSays = p => { const h = F.hostOf(p); return h ? `${p.st === 'quick' || p.st === 'wait' ? 'on' : 'ran on'} ${h}${p.host ? '' : dag}` : 'not started'; };
    for (const d of m.designs) {
      // its area: the cells it and its parts keep, with one more all round, in the colour of the cluster it stands in
      const clu = m.clusters.find(k => k.has.has(d.id)), pop = clu ? clu.hue : '#8d8a7c', cells = [...new Map(ring(foot(d)).map(q => [key(q), q])).values()], set = new Set(cells.map(key));
      out.push({ t: 'cells', key: 'area:' + d.id, hue: pop, cls: 'area', ord: -2, fill: cells.map(q => hex(...px(q), R + 0.4)).join(''), edge: cells.flatMap(q => LUGS.slice(1).map((n, i) => (set.has(key(add(q, n))) ? '' : `M${corner(px(q), SIDE[i][0])}L${corner(px(q), SIDE[i][1])}`))).join('') });
      const c = d.conv && by[d.conv], lin = c ? `--lh:${A.code(c.code).hue};` : '', top = up.has(d.id), zd = (top ? LIFT : 0) + (carried.has(d.id) ? CARRY : 0), P = px(d.at), dk = 'design:' + d.id, st = F.stateOf(d), line = F.lineOf(d);
      if (c) {
        const hue = A.code(c.code).hue, cord = F.cord(px(c.at), P, { cls: A.code(c.code).jet ? 'jet' : '', hue, lk: lk(c.id, d.id), id: d.id });
        put(top, 5.5, cord);
        put(top, 5.6, { t: 'piece', kind: 'knot', id: d.id, cls: 'knot', at: P, on: cord, z: zd, zkey: 'knot:' + d.id, lk: lk(c.id, d.id), style: `--h:${hue}`, html: '<circle r="5"/>' });
      }
      put(top, 2, { t: 'piece', kind: 'design', id: d.id, cls: `des st-${st}${d.conv ? '' : ' loose'}${carried.has(d.id) ? ' carried' : ''}`, at: P, z: zd, zkey: dk, flat: true, shade: 60, lk: d.id, style: `${lin}--pop:${pop}`, html: plate(d), say: `${d.nm}, a design. ${d.why}`.trim() });
      put(top, 6, { t: 'label', cls: `dn st-${st}${d.conv ? '' : ' loose'}${carried.has(d.id) ? ' carried' : ''}`, at: [P[0], P[1] + 62], lk: d.id, area: d.id, rank: st === 'open' ? 0 : st === 'shaping' ? 1 : 2, style: `--pop:${pop}`, html: `<b>${d.nm}${d.inv ? dag : ''}</b><i class="an">${F.area(d)}${d.inv ? dag : ''}</i>${line ? `<span>${line}</span>` : ''}${d.why ? `<span class="ds">${d.why}</span>` : ''}<span class="dt">${d.parts.length ? `${d.parts.filter(p => p.st === 'gold').length}/${d.parts.length} landed` : 'no contract'}</span><span class="mc">${F.split(d).map(([h, n]) => `<i style="--m:${W.HOSTS[h].hue}"></i>${h} ${n}`).join(' · ') || 'nothing has run'}${F.split(d).length ? dag : ''}</span><span class="sp">${F.costSays(F.costOf(d), m) || 'nothing spent'}</span>` });
      for (const p of standing(d)) {
        const Q = px(add(d.at, p.rel)), pk = 'part:' + p.id, zp = zd + p.h * CARD, w = F.wordOf(p), run = p.st === 'quick', live = run || p.st === 'tarnish';
        // a rod runs from the plate, or from each part it starts after that is standing; with none standing, from the plate
        const ways = p.ways.filter(way => way.from === PLATE || standing(d).includes(way.from));
        for (const way of ways.length ? ways : [{ pts: [[0, 0], px(p.rel)] }]) put(top, 1, { t: 'rod', cls: `s-${p.st}`, rod: p.id, from: way.from && way.from !== PLATE ? way.from.id : '', lk: p.id, pts: way.pts.map(q => add(P, q)) });
        put(top, 4, { t: 'piece', kind: 'part', id: p.id, cls: `atom st-${p.st}${orphan(p) ? ' stalled' : ''}${F.hostOf(p) ? ' ran' : ''}`, at: Q, z: zp, zkey: pk, flat: true, shade: p.h ? 23 : 0, lk: p.id, style: `--warm:${run ? warmth(p).toFixed(3) : 1};--t:${window.B.tint(d, p.id).hue};${lin}${lens(F.hostOf(p))}`, html: atom(p), say: `${p.nm}, part of ${d.nm}. ${live ? F.stepOf(p).replace(/<[^>]*>/g, '') : p.why}`.trim() });
        put(top, 6, { t: 'label', cls: `pn st-${p.st}${orphan(p) ? ' stalled' : ''}${carried.has(d.id) ? ' carried' : ''}`, at: [Q[0], Q[1] + 26], lk: p.id, style: `--warm:${run ? warmth(p).toFixed(3) : 1}`,
          html: `<b>${p.nm}${p.inv ? dag : ''}</b>${live ? `<span class="lv">${F.verbOf(p)}</span><span class="live">${F.stepOf(p)}</span><span class="who">${F.whoOf(p)}</span>` : w ? `<span class="st">${w}</span>` : ''}${p.why ? `<span class="ds">${p.why}</span>` : ''}<span class="dt${p.queued ? ' q' : ''}">${detail(p)}</span><span class="mc">${hostSays(p)}</span><span class="sp">${F.costSays(F.costOf(p), m) || 'nothing yet'}</span>` });
      }
    }
    for (const c of m.convos) {
      const top = up.has(c.id), k = A.code(c.code), P = px(c.at), say = c.state === 'failed' ? 'could not start' : c.state;
      put(top, 5, { t: 'piece', kind: 'seal', id: c.id, cls: `cv st-${c.state}${carried.has(c.id) ? ' carried' : ''}`, at: P, z: (top ? LIFT : 0) + (carried.has(c.id) ? CARRY : 0), zkey: 'seal:' + c.id, shade: 20, lk: c.id, style: `--h:${k.hue};${lens(c.host)}`, html: seal(c), say: `${k.name}: ${c.title}. ${say}` });
      put(top, 6, { t: 'label', cls: `cn${m.clusters.some(k => k.has.has(c.id)) ? ' inc' : ''}${carried.has(c.id) ? ' carried' : ''}`, at: P, rise: 29, lk: c.id, style: `--h:${k.hue}`, html: `<span class="ds">${c.now}</span><b>${c.title}${c.inv ? dag : ''}</b><i class="cd">${k.name}</i><span class="dt">${say} · ${c.host}</span><span class="mc">on ${c.host}</span><span class="sp">${F.costSays(F.costOf(c), m)}</span>` });
    }
    for (const k of m.clusters) {
      const its = F.clusterItems(k, o.settled && !o.settled.has(k.key) ? 'pending' : '');
      if ([...k.has].every(id => carried.has(id))) for (const it of its) it.cls += ' lifted'; // all of it is in his hand
      out.push(...its);
    }
    put(false, 2, { t: 'piece', kind: 'centre', id: 'orrery', cls: 'centre', at: [0, 0], z: 0, zkey: 'centre', flat: true, html: A.markG(36), say: 'Orrery. What changed since you last looked' });
    return out.sort((a, b) => a.ord - b.ord).concat(o.over || []);
  };
  // The surface: an edgeless grid of cells in three near shades, so it reads as cut stone. The shades repeat every
  // five cells across and ten rows down, so one tile of that size, repeated, draws the whole of it.
  F.tile = () => {
    const shade = ['', '', ''];
    for (let r = -1; r <= 10; r++) for (let q = -2 - Math.ceil(r / 2); q <= 6 - Math.floor(r / 2); q++) { const [x, y] = px([q, r]); shade[(((q * 7 + r * 13) % 5) + 5) % 3] += hex(x, y, R - 1.3); }
    return { w: 5 * HW, h: 15 * R, cells: shade.map((d, i) => `<path class="cell c${i}" d="${d}"/>`).join(''), centre: `<g class="centre">${lugs('clug')}<circle class="cbez" r="43"/></g>` };
  };
})();
