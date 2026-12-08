// Round 11, the alchemical field on a phone: the field's model, its placement rule and its drawing. The model, the
// places and the look of every piece are the desk's (../alchemy/field.js), so a piece is the same piece on both.
// The phone draws the plate flat, from straight above: a tilt would squeeze the rows a finger has to tell apart.
// Everything here is in field units, with the centre at 0,0; app.js owns the camera, the sheet and the touches.
(() => {
  const { A, W, REAL, REAL_MORE } = window;
  const F = (window.F = {});
  const R = W.R, HW = R * Math.sqrt(3);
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
  // Every piece keeps room for its words, and the room is the desk's (../alchemy/field.js). Under a design: two
  // rows, five cells wide, for its title on two lines, its state and its sentence. Above a seal: two rows for its
  // title on two lines and its code, and (OVER) the two cells its title's top reaches, where no piece may stand.
  // Under a part: two rows for its title on three lines.
  const NAME = [[-3, 2], [-2, 2], [-1, 2], [0, 2], [1, 2], [-3, 3], [-2, 3], [-1, 3], [0, 3]];
  const SEAL = [[0, 0], [-1, 0], [1, 0], [-2, -1], [-1, -1], [0, -1], [1, -1], [2, -1], [3, -1], [-1, -2], [0, -2], [1, -2], [2, -2], [3, -2]], OVER = [[1, -3], [2, -3]];
  const PART = [[0, 0], [-1, 0], [-2, 0], [-2, 1], [-1, 1], [0, 1], [1, 1], [-2, 2], [-1, 2], [0, 2]]; // a part, the run of its rod into it, and its title
  const hex = (x, y, r) => 'M' + [0, 1, 2, 3, 4, 5].map(i => { const a = (Math.PI / 180) * (60 * i - 90); return f1(x + r * Math.cos(a)) + ' ' + f1(y + r * Math.sin(a)); }).join('L') + 'Z';
  Object.assign(F, { px, add, cellsOf, snap, hex, LUGS });

  // ------------------------------------------------------------------ the model
  const real = Object.fromEntries(REAL.map(d => [d.id, d]));
  // Every order of a short list, for trying each arrangement of a tier.
  const orders = list => (list.length < 2 ? [list] : list.flatMap((x, i) => orders([...list.slice(0, i), ...list.slice(i + 1)]).map(rest => [x, ...rest])));
  const PLATE = { rel: [0, 0], i: 0 }; // what a part that starts after nothing is rodded to
  // A design's parts stand as a tree, and the tree is the desk's (../alchemy/field.js), so a part stands on the same
  // cell in both views. One tier per step of the start order, growing to the right. Within a tier the parts are
  // ordered so that rods cross as little as they can (every order is tried while there are few enough), and stand
  // three rows apart, so each has room for its title, level with what each starts after where that is free. A rod
  // that changes row bends in the lane before its tier, on a track of its own.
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
    // rows: three apart, so each part's title has two rows under it; level with what each part starts after where that is free
    const from = p => (p.ups.length ? p.ups : [PLATE]), even = n => Math.round(n / 3) * 3;
    let col = 0;
    for (const tier of tiers) {
      const want = tier.map(p => even(from(p).reduce((n, u) => n + u.rel[1], 0) / from(p).length)), rows = [];
      tier.forEach((_, i) => rows.push(i ? Math.max(want[i], rows[i - 1] + 3) : want[0]));
      const slip = even(rows.reduce((n, r, i) => n + want[i] - r, 0) / rows.length);
      col += col ? 4 : 5; // a design's first parts stand clear of its title; after that a title's width apart, which leaves a lane
      tier.forEach((p, i) => { const r = rows[i] + slip; p.rel = [col - Math.floor(r / 2), r]; });
    }
    // each rod's way, from the cell it leaves: level out to its own track in the lane, along the track, level in
    for (const tier of tiers) {
      const bent = tier.flatMap(p => from(p).filter(u => u.rel[1] !== p.rel[1]).map(u => [u, p])).sort((a, b) => a[0].i - b[0].i || a[1].i - b[1].i);
      for (const p of tier) p.ways = from(p).map(u => {
        const a = px(u.rel), b = px(p.rel), k = bent.findIndex(r => r[0] === u && r[1] === p), x = b[0] - (2.1 + (p.rel[1] & 1) / 2) * HW + (k - (bent.length - 1) / 2) * 11; // the lane: left of this tier's titles, right of the last tier's
        return { from: u, pts: k < 0 ? [a, b] : [a, [x, a[1]], [x, b[1]], b] };
      });
    }
  }
  // A design and its parts, with their words. nm is the title; why is the description, which nothing is without:
  // where this drawing has written none, it is the real title, which is a sentence. real keeps the real title.
  const design = (r, o) => ({ id: r.id, conv: r.conv, real: r.title, nm: W.TITLES[r.id], sig: A.sigilFor(r.title), why: r.title, ...o,
    parts: r.parts.map(p => ({ ...p, real: p.title, nm: W.TITLES[p.id] || W.TITLES[r.id], sig: A.sigilFor(p.title), why: p.title, ...(o.parts || {})[p.id] })) });
  // A design is being shaped (no contract yet), open (some part not landed) or gold (every part landed). A gold
  // design is folded: its parts are set in its rim.
  F.stateOf = d => (!d.parts.length ? 'shaping' : d.parts.every(p => p.st === 'gold') ? 'gold' : 'open');
  const standing = d => (F.stateOf(d) === 'gold' ? [] : d.parts);
  F.standing = standing;
  // A part that is being built and has no step running: stalled. Its steering conversation is told; it is not his.
  const orphan = p => p.st === 'quick' && !p.holder;
  F.orphan = orphan;
  // The parts in flight, the one that moved last first; a stalled one is among them, and is not counted as building.
  F.building = m => F.live(m).filter(x => !orphan(x.p)).length;
  F.live = m => m.designs.flatMap(d => d.parts.filter(p => p.st === 'quick').map(p => ({ d, p }))).sort((a, b) => a.p.age - b.p.age);
  // The title a piece is known by, five to seven words: a conversation's title, a design's or a part's nm. (A
  // part's own "title" is its real one, kept as real. A description, a sentence or two, is a conversation's now
  // and a design's or a part's why.)
  F.title = x => (x.code ? x.title : x.nm);
  F.partOf = (m, id) => { for (const d of m.designs) { const p = d.parts.find(q => q.id === id); if (p) return { d, p }; } return null; };
  // Any piece by its id: a conversation (c), a design (d and the conversation that directs it), or a part.
  F.find = (m, id) => {
    const c = m.convos.find(x => x.id === id);
    if (c) return { kind: 'seal', c };
    const d = m.designs.find(x => x.id === id), hit = d ? { kind: 'design', d } : { kind: 'part', ...F.partOf(m, id) };
    return { ...hit, c: m.convos.find(x => x.id === hit.d.conv) };
  };
  F.lineage = (m, cid) => [cid, ...m.designs.filter(d => d.conv === cid).flatMap(d => [d.id, ...d.parts.map(p => p.id)])];
  // The pieces a piece belongs with: a conversation's whole lineage; a design with its parts and its conversation.
  F.kin = (m, id) => { const hit = F.find(m, id); return new Set(hit.kind === 'seal' ? F.lineage(m, id) : [hit.d.id, hit.d.conv, ...hit.d.parts.map(p => p.id)]); };

  // What needs him: almost never anything. Only a part that cannot go on without his call (the desk's W.NEEDS, in
  // the scene that stands one up). m.asked holds it whether or not he has answered, so the sheet that says what
  // happened can still be reached. key: what its Ask is found by.
  function needs(m, ed) {
    m.asked = m.need ? [{ ...W.NEEDS, key: W.NEEDS.part, conv: F.partOf(m, W.NEEDS.part).d.conv }] : [];
    return m.asked.filter(a => !(a.key in ed.answered));
  }
  // The designs that are proposed and ready for him to begin. One is not a need: it is shown calmly, where he looks.
  F.ready = m => m.designs.filter(d => d.parts.some(p => p.st === 'mould'));
  // No two pieces that stand on the plate carry the same sigil: where the drawing vocabulary gives two the same,
  // the later one takes a small mark in a corner. (In the product the drafter is shown the sigils already in use.)
  const MARKS = ['spark', 'drop', 'moon', 'delta', 'one', 'cross', 'dots3', 'key', 'pin', 'bell'], CORNERS = [[41, 41], [7, 41], [41, 7], [7, 7]];
  function finish(m, ed) {
    const seen = new Map();
    for (const d of m.designs) {
      grow(d.parts);
      for (const x of [d, ...standing(d)]) { const n = seen.get(x.sig) || 0; seen.set(x.sig, n + 1); if (n) x.sig += ` ${MARKS[(n - 1) % 10]}@${CORNERS[Math.floor((n - 1) / 10) % 4].join(',')},12`; }
    }
    m.needs = needs(m, ed);
    for (const c of m.convos) c.asks = m.needs.some(w => w.conv === c.id);
    m.clusters = clusters(m, ed);
    return m;
  }

  // ------------------------------------------------------------------ clusters
  // The rule and the names are the desk's (../alchemy/field.js, world.js), so both views show the same clusters.
  //  - A unit is a conversation with the designs it directs that stand by it, or one unattached design. A design
  //    that stands far from its conversation (further than OWN from the seal and from every design that is with
  //    it) is a unit by itself: it clusters with what it stands among, or stands alone, and its cord crosses the
  //    border. A cluster is never stretched into a corridor to reach it.
  //  - Two units are near when a seal or a plate of one stands within LINK of a seal or a plate of the other.
  //    Units joined by nearness, two or more, are a cluster: a tint, a border and a name.
  //  - His own name and tint win; then the model's (Haiku's: W.CLUSTERS, or the gathering's at scale); then, where
  //    the drawing has neither, a stand-in: the two words the pieces share most.
  const LINK = 290, OWN = 450;
  const STOP = new Set(['orrery', 'every', 'their', 'which', 'conversation', 'conversations', 'never', 'another', 'whose', 'while', 'there', 'where', 'other', 'first']);
  const words = g => {
    const n = {};
    for (const u of g) for (const w of new Set([u.seal ? u.seal.label : '', ...u.designs.map(d => d.real || d.nm)].join(' ').toLowerCase().match(/[a-z]{5,}/g) || [])) if (!STOP.has(w)) n[w] = (n[w] || 0) + 1;
    return Object.keys(n).sort((a, b) => n[b] - n[a]).slice(0, 2).map(w => w[0].toUpperCase() + w.slice(1)).join(' & ');
  };
  // A cluster is drawn on the grid: the cells its pieces and their words keep, with one cell more all round, and
  // the cells under each cord within a unit and each nearness that holds it together, so it is one shape.
  const ring = cells => cells.flatMap(c => [c, ...LUGS.slice(1).map(n => add(c, n))]);
  const along = (p, q) => { const n = Math.ceil(Math.hypot(q[0] - p[0], q[1] - p[1]) / 30) || 1; return Array.from({ length: n + 1 }, (_, i) => snap(cellsOf([p[0] + ((q[0] - p[0]) * i) / n, p[1] + ((q[1] - p[1]) * i) / n]))); };
  function clusters(m, ed) {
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
      const ids = g.map(u => u.id).sort(), has = new Set(g.flatMap(u => [u.id, ...u.designs.map(d => d.id)])), mine = g.map(u => ed.names[u.id]).find(Boolean) || {};
      const known = W.CLUSTERS.filter(k => k.of.every(id => ids.includes(id))).sort((a, b) => b.of.length - a.of.length)[0];
      const about = m.groups && [...m.groups].sort((a, b) => b.of.filter(id => ids.includes(id)).length - a.of.filter(id => ids.includes(id)).length)[0].name;
      const reach = [...g.flatMap(u => [...(u.seal ? ring(SEAL.map(n => add(u.seal.at, n))) : []), ...u.designs.flatMap(d => ring(foot(d))), ...(u.seal ? u.designs.flatMap(d => ring(along(px(u.seal.at), px(d.at)))) : [])]), ...links.filter(l => g.includes(l[0])).flatMap(l => ring(along(l[1], l[2])))];
      // a part that stands far from its plate with no standing part before it keeps the cells under its rod, so it is no island
      for (const u of g) for (const d of u.designs) for (const p of standing(d)) if (Math.max(Math.abs(p.rel[0]), Math.abs(p.rel[1]), Math.abs(p.rel[0] + p.rel[1])) > 5 && !p.ways.some(w => standing(d).includes(w.from))) reach.push(...ring(along(px(d.at), px(add(d.at, p.rel)))));
      const mid = g.flatMap(u => u.pts).reduce((a, p, _, all) => [a[0] + p[0] / all.length, a[1] + p[1] / all.length], [0, 0]);
      return { key: ids[0], ids, has, mid, reach, own: g.flatMap(u => u.pts), mine: !!mine.name, name: mine.name || (known ? known.name : about || words(g)), hue: mine.hue || (known && known.hue), needs: m.needs.filter(w => has.has(w.design || w.conv)).length };
    }).sort((a, b) => Math.round(a.mid[1] / 500) - Math.round(b.mid[1] / 500) || a.mid[0] - b.mid[0]).map((cl, i) => {
      // a cell two clusters reach stays with the first
      const cells = [...new Map(cl.reach.map(c => [key(c), c])).values()].filter(c => !taken.has(key(c))), set = new Set(cells.map(key));
      set.forEach(k => taken.add(k));
      // its name stands on its upper border, at the place along it that is clearest of the pieces of other clusters,
      // and of those the nearest its middle. The upper border is the outline's: a cell under a gap inside the
      // cluster is not on it
      const others = [...m.convos.filter(c => !cl.has.has(c.id)).map(c => px(c.at)), ...m.designs.filter(d => !cl.has.has(d.id)).map(d => px(d.at))];
      const tops = cells.filter(c => !set.has(key(add(c, [0, -1]))) && !set.has(key(add(c, [1, -1])))).map(c => { const [x, y] = px(c); return [x, y - R]; })
        .filter(([x, y]) => !cells.some(c => { const [cx, cy] = px(c); return cy < y - R && Math.abs(cx - x) < HW; }));
      const clear = ([x, y]) => Math.min(260, ...others.map(o => Math.hypot(o[0] - x, o[1] - y + 40))) - 0.25 * Math.abs(x - cl.mid[0]) - 0.5 * Math.max(0, y - cl.mid[1]);
      // and never where the name would lie on a piece or on a piece's own name, this cluster's included
      const half = 6.4 * cl.name.length + 20, free = tops.filter(([x, y]) => !boxes.some(b => x + half > b[0] && x - half < b[1] && y + 6 > b[2] && y - 24 < b[3]));
      return { ...cl, hue: cl.hue || W.CLUSTER_HUES[i % W.CLUSTER_HUES.length], cells, set, label: (free.length ? free : tops).reduce((a, b) => (clear(b) > clear(a) ? b : a)) };
    });
  }
  // A reorganization is a model's suggestion (W.REORG): a concept, why, and the pieces it would move to stand
  // together. Nothing here moves anything. At scale the drawing has none to make.
  F.suggest = m => (m.far ? [] : W.REORG.map(p => ({ ...p, hue: (W.CLUSTERS.find(k => k.name === p.name) || { hue: W.CLUSTER_HUES[0] }).hue })));
  // Where the pieces and their words are: each seal and the title over it, each design and the title under it,
  // each standing part's title. A proposed cluster's name keeps off these.
  const wordsAt = m => [...m.convos.flatMap(c => { const [x, y] = px(c.at); return [[x, y], [x, y - 62]]; }),
    ...m.designs.flatMap(d => { const [x, y] = px(d.at); return [[x, y], [x, y + 96], ...standing(d).map(p => { const q = px(add(d.at, p.rel)); return [q[0], q[1] + 50]; })]; })];
  // What accepting these suggestions would do, worked out before anything is done: where each piece would stand
  // (the place meant for it, or the nearest clear place, with everything that is not moving left where it is),
  // and the clusters that would then exist around the pieces that moved. Each such cluster is given as the desk
  // draws a proposed one: only the cells it would add, and its name on the upper or lower border of those,
  // wherever is clearest of the pieces and their words, now and then, and inside the field's span.
  F.plan = (variant, ed, m, picks) => {
    const at = {};
    for (const p of picks) Object.assign(at, F.settle({ ...m, convos: m.convos.map(c => (at[c.id] ? { ...c, at: at[c.id] } : c)), designs: m.designs.map(d => (at[d.id] ? { ...d, at: at[d.id] } : d)) }, p.moves));
    const then = F.build(variant, { ...ed, at: { ...ed.at, ...at } }), tinted = new Set(m.clusters.flatMap(cl => [...cl.set])), avoid = [...wordsAt(m), ...wordsAt(then)], xs = F.extent(m).map(q => q[0]), span = [Math.min(...xs) + 170, Math.max(...xs) - 170];
    const room = ([x, y]) => Math.min(...avoid.map(q => Math.hypot(Math.max(Math.abs(q[0] - x) - 260, 0), q[1] - y)));
    return { at, clusters: then.clusters.filter(cl => Object.keys(at).some(id => cl.has.has(id))).map(cl => {
      const cells = cl.cells.filter(c => !tinted.has(key(c))), set = new Set(cells.map(key)), edge = (n, dy) => cells.filter(c => n.every(d => !set.has(key(add(c, d))))).map(px).map(q => [q[0], q[1] + dy]);
      const spots = [...edge([[0, -1], [1, -1]], -R), ...edge([[0, 1], [-1, 1]], R + 22)], inside = spots.filter(q => q[0] > span[0] && q[0] < span[1]);
      return { ...cl, cells, label: (inside.length ? inside : spots).reduce((u, v) => (room([v[0], v[1] - 9]) > room([u[0], u[1] - 9]) ? v : u)) };
    }) };
  };

  // The field as it is (now); on the rare day a part cannot go on without him (needs); with the contract stage as
  // it stood on Nov 23 (many: a replay); with round 9 as it was proposed on Nov 26 (accept: a replay); with
  // thirty conversations and a hundred designs (scale); or at a moment of one design's filling (the scenes of
  // W.MOMENTS). ed holds what he has done in this sitting: places he moved
  // things to, ties he changed, what he began, how he answered, stalled parts he handed on, and whether the landing
  // he missed is being replayed.
  F.build = (variant, ed) => {
    if (variant === 'scale') return scale(ed);
    const convos = [...W.CONVOS, ...ed.convos].map(c => ({ ...c }));
    let designs = Object.keys(W.DRAWN).map(id => design(real[id], W.DRAWN[id])).concat([...W.LOOSE, ...ed.designs].map(l => ({ ...l, conv: l.conv || null, parts: [] })));
    const part = id => F.partOf({ designs }, id);
    // the replay of what landed while he was away starts a moment before Engine work lands
    if (ed.land) Object.assign(part('host-engine-work').p, { st: 'quick', prog: 4, of: 4, tasks: [9, 9], holder: 'release', step: 'tagging the release as v0.86.276', age: 0 });
    // the rare thing: a part that cannot go on without his call, until he has answered it; then it goes on, doing
    // what he picked
    if (variant === 'needs') Object.assign(part(W.NEEDS.part).p, W.NEEDS.as, W.NEEDS.part in ed.answered ? { ...W.NEEDS.then[ed.answered[W.NEEDS.part]], age: 0 } : { st: 'wait' });
    // the contract stage as it stood on Nov 23: several parts being built at once, and one of them stalled until
    // it is handed to someone
    if (variant === 'many') {
      convos.push({ ...W.ENDED[0] });
      designs.push({ ...W.STAGE, parts: W.STAGE.parts.map(p => ({ ...p, nm: W.TITLES[p.id], real: real[p.id].title, host: 'vermissian', ...(ed.beats[p.id] ? { age: 0, holder: ed.beats[p.id], step: 'reading where it stopped to plan on' } : {}) })) });
    }
    // a moment of one design's filling (the desk's scenes): a design that is not everyday work stands only then,
    // and its parts stand as they did. A building part says how many of its batches have passed
    const mo = W.MOMENTS[variant];
    if (mo) {
      const more = W.BP_DESIGNS[mo.design];
      if (more) { designs.push({ ...more, parts: more.parts.map(p => ({ ...p })) }); if (more.conv) convos.push({ ...W.BP_CONVO }); }
      if (mo.before) designs = designs.filter(d => d.id !== mo.before); // a design that began only after this moment
      for (const [id, o] of Object.entries(mo.parts)) Object.assign(part(id).p, o);
    }
    // a proposal: every part a mould. Accepted, all of them start, in start order
    const offered = variant === 'accept' ? W.ACCEPT.design : variant === 'scenario' ? mo.design : null;
    if (offered) for (const p of designs.find(d => d.id === offered).parts) {
      Object.assign(p, { st: 'mould', tag: '' });
      if (ed.accepted) Object.assign(p, p.after.length ? { st: 'lead' } : { st: 'quick', prog: 0, of: 6, tasks: [0, 0], holder: 'planner', step: 'reading the contract to plan its tasks', age: 0, host: 'vermissian' });
    }
    for (const d of designs) { if (d.id in ed.conv) d.conv = ed.conv[d.id]; if (ed.at[d.id]) d.at = ed.at[d.id]; }
    for (const c of convos) if (ed.at[c.id]) c.at = ed.at[c.id];
    return finish({ convos, designs, shelf: REAL.filter(r => !designs.some(d => d.id === r.id)), older: 0, need: variant === 'needs', answered: ed.answered, looked: ed.looked }, ed);
  };
  // The field at scale, as the desk builds it. Twenty-seven real conversations and three invented ones; the
  // project's 66 real designs and 34 real epics from before designs existed, each standing as a design of one;
  // six months of earlier work put away. A seal's place is his: here, six gatherings by subject. Each design then
  // takes the clear place nearest a point just below its seal; the clusters are whatever nearness then makes.
  function scale(ed) {
    const S = W.SCALE, used = new Set([...W.CONVOS, ...W.ENDED, ...ed.convos].map(c => c.code.split('@')[0])); // (a code may carry a hue he chose: "vitriol@3")
    const made = ['A brainstorm about epics on other machines', 'Steering the round 9 build', 'A question about the inbox'].map((label, i) => ({ id: 'x' + i, label, title: label, now: 'An invented conversation, added so the field at scale has thirty.', host: 'gnomon', inv: true }));
    const more = REAL_MORE.convos.map(c => ({ ...c, title: W.CONV_WORDS[c.id][0], now: W.CONV_WORDS[c.id][1] }));
    const convos = [...W.CONVOS, ...W.ENDED, ...more, ...made].map(c => { const code = c.code || A.nextCode(used); used.add(code); return { state: 'idle', ...c, code }; });
    const own = id => convos.some(c => c.id === id), bare = convos.filter(c => !REAL.some(r => r.conv === c.id) && !REAL_MORE.old.some(o => o.conv === c.id));
    const work = [...REAL.map(r => design(r, { ...W.DRAWN[r.id], fresh: null, at: null })), ...REAL_MORE.old.map((o, i) => design({ id: o.id, title: o.title, conv: own(o.conv) ? o.conv : bare[i % bare.length].id, parts: [{ id: o.id, title: o.title, after: [], st: 'gold', tag: '', host: 'vermissian' }] }, {}))];
    const m = { convos: [], designs: [], groups: S.groups, shelf: [], older: S.shelf, far: true, answered: ed.answered };
    work.forEach(d => grow(d.parts));
    for (const g of S.groups) g.of.forEach((id, i) => { const [col, row] = add(g.at, S.seats[i]); m.convos.push({ ...convos.find(c => c.id === id), at: [col - (row - (row & 1)) / 2, row] }); });
    for (const c of m.convos) for (const d of work.filter(x => x.conv === c.id)) m.designs.push({ ...d, at: F.freeNear(m, d, add(c.at, [-1, 3])) });
    // what he has made in this sitting stands where he put it
    m.convos.push(...ed.convos.map(c => ({ ...c })));
    m.designs.push(...ed.designs.map(l => ({ ...l, parts: [] })));
    for (const x of [...m.convos, ...m.designs]) if (ed.at[x.id]) x.at = ed.at[x.id];
    return finish(m, ed);
  }

  // ------------------------------------------------------------------ placement
  // The cells a piece keeps: a design's plate, its words, and its standing parts with their words and the run of
  // each rod into them; a seal and the code and title above it. Nothing else keeps a cell: work that has been dismissed is on the shelf, not here.
  const foot = d => [...LUGS, ...NAME, ...standing(d).flatMap(p => PART.map(n => add(p.rel, n)))].map(c => add(d.at, c));
  const sealFoot = c => [...SEAL, ...OVER].map(n => add(c.at, n));
  const taken = m => {
    const t = new Set(LUGS.map(key));
    m.convos.forEach(c => sealFoot(c).forEach(x => t.add(key(x))));
    m.designs.forEach(d => foot(d).forEach(x => t.add(key(x))));
    return t;
  };
  // Where pieces settle when he sets them down at these places: there, when it is clear; else the nearest clear
  // place to it. A place is never refused. at: a place for each piece that moves, by id; the pieces keep their
  // places among themselves. suits: a further test a place must pass, when one can.
  const SPIRAL = [];
  for (let q = -14; q <= 14; q++) for (let r = -14; r <= 14; r++) SPIRAL.push([q, r]);
  SPIRAL.sort((a, b) => Math.hypot(...px(a)) - Math.hypot(...px(b)));
  F.settle = (m, at, suits) => {
    const t = taken({ ...m, convos: m.convos.filter(c => !at[c.id]), designs: m.designs.filter(d => !at[d.id]) });
    const clear = off => m.convos.every(c => !at[c.id] || sealFoot({ at: add(at[c.id], off) }).every(x => !t.has(key(x))))
      && m.designs.every(d => !at[d.id] || foot({ ...d, at: add(at[d.id], off) }).every(x => !t.has(key(x))));
    const shift = off => Object.fromEntries(Object.entries(at).map(([id, c]) => [id, add(c, off)]));
    return shift((suits && SPIRAL.find(off => clear(off) && suits(shift(off)))) || SPIRAL.find(clear));
  };
  // Where pieces are set down to join a cluster: the clear place nearest its middle that is near enough to its
  // pieces to belong, not jammed among them, and not so near anything else that it would pull another cluster in.
  // who: the pieces that come, a conversation first with its designs, or one unattached design.
  F.join = (m, cl, who) => {
    const ids = new Set(who.map(x => x.id)), rest = [...m.convos, ...m.designs].filter(x => !cl.has.has(x.id) && !ids.has(x.id)).map(x => px(x.at));
    const gap = (a, b) => Math.min(...a.flatMap(p => b.map(q => Math.hypot(p[0] - q[0], p[1] - q[1])))), by = snap(cellsOf([cl.mid[0] - px(who[0].at)[0], cl.mid[1] - px(who[0].at)[1]]));
    return F.settle(m, Object.fromEntries(who.map(x => [x.id, add(x.at, by)])), at => { const set = Object.values(at).map(px), g = gap(set, cl.own); return g > 0.75 * LINK && g <= LINK && gap(set, rest) > LINK; });
  };
  // The clear place nearest a point, for a design he did not place himself, and for a conversation not yet made.
  F.freeNear = (m, d, around) => F.settle({ ...m, designs: [...m.designs, { ...d, at: around }] }, { [d.id]: around })[d.id];
  F.freeSeal = (m, around) => F.settle({ ...m, convos: [...m.convos, { id: 'new', at: around }] }, { new: around }).new;
  // Where a moved piece and what moves with it would be set down: a seal's designs come with it.
  F.movedTo = (m, id, to) => {
    const hit = F.find(m, id);
    if (hit.kind !== 'seal') return { [id]: to };
    const step = [to[0] - hit.c.at[0], to[1] - hit.c.at[1]];
    return Object.fromEntries([[id, to], ...m.designs.filter(d => d.conv === id).map(d => [d.id, add(d.at, step)])]);
  };
  // The points a camera must hold to show these pieces whole, with their words; and, for the whole field, the
  // clusters' names on their upper borders.
  F.extent = (m, ids) => {
    const pts = [], box = ([x, y], rx, up, down) => pts.push([x - rx, y - up], [x + rx, y + down]);
    for (const c of m.convos) if (!ids || ids.has(c.id)) box(px(c.at), 128, 110, 34);
    if (!ids) for (const cl of m.clusters) pts.push([cl.label[0], cl.label[1] - 30]);
    for (const d of m.designs) if (!ids || ids.has(d.id)) { box(px(d.at), 128, 72, 144); for (const p of standing(d)) if (!ids || ids.has(p.id)) box(px(add(d.at, p.rel)), 74, 30, 104); }
    return pts;
  };
  // Everything a finger can land on: where it is and how big, in field units.
  F.spots = m => [
    { id: 'orrery', kind: 'centre', at: [0, 0], r: 43 },
    ...m.convos.map(c => ({ id: c.id, kind: 'seal', at: px(c.at), r: 23 })),
    ...m.designs.flatMap(d => [{ id: d.id, kind: 'design', at: px(d.at), r: 42 }, ...standing(d).map(p => ({ id: p.id, kind: 'part', at: px(add(d.at, p.rel)), r: 24 }))]),
    ...m.clusters.map(cl => ({ id: cl.key, kind: 'cluster', at: cl.label, r: 0, wide: cl.name.length })),
  ];
  F.placeOf = (m, id) => F.spots(m).find(s => s.id === id).at;

  // ------------------------------------------------------------------ drawing
  const lk = (...ids) => `data-lk="${ids.join(' ')}"`; // lit when every id named here is
  const tr = ([x, y]) => `transform="translate(${f1(x)} ${f1(y)})"`;
  const lugs = cls => LUGS.map(c => { const [x, y] = px(c); return `<path class="${cls}" d="${hex(x, y, R - 1.2)}"/>`; }).join('');
  const arc = (r, a0, a1) => { const p = a => [r * Math.cos(a), r * Math.sin(a)].map(f1).join(' '); return `M${p(a0)}A${r} ${r} 0 ${a1 - a0 > Math.PI ? 1 : 0} 1 ${p(a1)}`; };
  // How warm a part being built is: 1 the moment it moves, falling steadily with the minutes since. No threshold.
  F.warmth = p => (p.st === 'quick' ? Math.exp(-p.age / 16).toFixed(3) : 1);
  // A design's rim: one segment for each part, in the part's metal.
  F.rim = (d, r, gap) => {
    const n = d.parts.length, seg = p => `class="seg s-${p.st}" data-seg="${p.id}" style="--warm:${F.warmth(p)}"`;
    if (!n) return `<circle class="seg s-shape" r="${r}"/>`;
    return d.parts.map((p, i) => { const g = n > 1 ? gap : 0, a0 = -Math.PI / 2 + (i / n) * 2 * Math.PI + g / 2, a1 = -Math.PI / 2 + ((i + 1) / n) * 2 * Math.PI - g / 2; return n === 1 ? `<circle ${seg(p)} r="${r}"/>` : `<path ${seg(p)} d="${arc(r, a0, a1)}"/>`; }).join('');
  };
  const hostTab = (host, x, y) => `<g class="host" transform="translate(${x} ${y})"><rect x="-7" y="-7" width="14" height="14" rx="3.5"/><text y="3.3">${W.HOSTS[host].tab}</text></g>`;
  const asks = d => d.parts.some(p => p.st === 'wait');
  // Every piece carries a ring that is drawn only while its lineage is picked out, in the colour of the conversation
  // that steers it (lh; the desk's rule), so which conversation steers which design reads at once.
  const plate = (d, lh) => `<g class="pc des st-${F.stateOf(d)}${d.conv ? '' : ' loose'}" data-id="${d.id}" ${lk(d.id)} ${tr(px(d.at))} style="${lh}"><g class="mv">${asks(d) ? '<circle class="glow g-wait" r="80"/>' : ''}${lugs('lug')}${window.B.lugs(d, LUGS.slice(1).map(px))}<circle class="bez" r="42"/><circle class="well" r="32.5"/>${F.rim(d, 37, 0.13)}${A.sigilG(d.sig, 46, 2.1)}<circle class="kin" r="47"/></g></g>`;
  // A part: one cell. Proposed, it is an empty mould sunk in the stone. Then lead, quicksilver that cools to pewter
  // while nothing moves, and gold. What is being built wears a bright ring; the rare part that needs him flares.
  function atom(d, p, lh) {
    const glow = p.st === 'wait' ? '<circle class="flare f2" r="58"/><circle class="flare" r="42"/><circle class="glow g-wait" r="48"/>' : p.st === 'quick' && !orphan(p) ? `<circle class="glow g-quick" r="44"/><path class="corona" d="${hex(0, 0, 29.5)}"/>` : '';
    const body = `<path class="pl" d="${hex(0, 0, 24)}"/>${p.st === 'mould' ? `<path class="pit" d="${hex(0, 2.6, 19.5)}"/>` : ''}`;
    const fill = p.st === 'quick' ? `<g clip-path="url(#atomclip)"><rect class="liq" x="-25" y="${f1(23 - 46 * Math.max(0.16, p.prog / p.of))}" width="50" height="50"/></g>` : '';
    const mark = p.st === 'wait' ? '<g class="flag" transform="translate(16 -17)"><circle r="7.5"/><path d="M-2.2 -2.4a2.3 2.3 0 1 1 3.4 2c-.8.5-1.2.9-1.2 1.8M0 4.2v.2"/></g>' : '';
    return `<g class="pc atom st-${p.st}${orphan(p) ? ' stalled' : ''}" data-id="${p.id}" ${lk(p.id)} ${tr(px(add(d.at, p.rel)))} style="--warm:${F.warmth(p)};--t:${window.B.tint(d, p.id).hue};${lh}"><g class="mv">${glow}${body}${fill}<path class="tin" d="${hex(0, 0, 19.5)}"/>${A.sigilG(p.sig, 28, 1.7)}${mark}${p.st === 'quick' ? hostTab(p.host, 18, 17) : ''}<path class="kin" d="${hex(0, 0, 33)}"/></g></g>`;
  }
  // A rod joins a part to each part it starts after, or to its plate when it starts after nothing, along the way
  // grow gave it. With a part folded away it runs from each that is standing; with none standing, from the plate.
  const rods = d => standing(d).map(p => {
    const ways = p.ways.filter(way => way.from === PLATE || standing(d).includes(way.from));
    return (ways.length ? ways : [{ pts: [[0, 0], px(p.rel)] }]).map(way => { const l = 'M' + way.pts.map(q => add(px(d.at), q)).map(q => f1(q[0]) + ' ' + f1(q[1])).join('L'); return `<g class="rod s-${p.st}" data-rod="${p.id}" ${lk(p.id)}><path class="r0" d="${l}"/><path class="r1" d="${l}"/></g>`; }).join('');
  }).join('');
  // A cord ties a design to the conversation that directs it. It sags a little, and ends in a knot at the design.
  const cordPath = (a, b) => {
    const dx = b[0] - a[0], dy = b[1] - a[1], len = Math.hypot(dx, dy) || 1, sag = Math.min(30, len * 0.11);
    const mx = (a[0] + b[0]) / 2 + (dy / len) * sag * (dx < 0 ? 0.5 : -0.5), my = (a[1] + b[1]) / 2 + sag * 0.7;
    return { d: `M${f1(a[0])} ${f1(a[1])}Q${f1(mx)} ${f1(my)} ${f1(b[0])} ${f1(b[1])}`, knot: [b[0] - ((b[0] - mx) / Math.hypot(b[0] - mx, b[1] - my)) * 44, b[1] - ((b[1] - my) / Math.hypot(b[0] - mx, b[1] - my)) * 44] };
  };
  function cord(c, d) {
    const p = cordPath(px(c.at), px(d.at)), hue = A.code(c.code).hue;
    return { line: `<g class="cord" data-cord="${d.id}" ${lk(c.id, d.id)} style="--h:${hue}"><path class="c0" d="${p.d}"/><path class="c1" pathLength="1" d="${p.d}"/></g>`,
      knot: `<circle class="knot" data-knot="${d.id}" ${lk(c.id, d.id)} style="--h:${hue}" cx="${f1(p.knot[0])}" cy="${f1(p.knot[1])}" r="5"/>` };
  }
  function seal(c) {
    const under = (c.asks ? '<circle class="glow g-wait" r="50"/><circle class="ask" r="25.8"/>' : '') + (c.state === 'working' ? '<circle class="busy" r="27.5"/>' : '');
    const bad = c.state === 'failed' ? '<g class="bad" transform="translate(-17 16)"><circle r="7.5"/><path d="M-2.8 -2.8l5.6 5.6M2.8 -2.8l-5.6 5.6"/></g>' : '';
    return `<g class="pc cv st-${c.state}" data-id="${c.id}" ${lk(c.id)} style="--h:${A.code(c.code).hue}" ${tr(px(c.at))}><g class="mv"><g class="sz">${under}${A.sealG(c.code)}${bad}${hostTab(c.host, 18, 17)}<circle class="kin" r="31"/></g></g></g>`;
  }

  // The words here are the desk's (../alchemy/field.js), so a piece says the same thing on both.
  const ago = n => (n ? `${n} m` : 'now');
  // The one line under a design's name: how its work stands, in plain counts. Nothing once it is all landed.
  F.lineOf = d => {
    const n = d.parts.length, g = d.parts.filter(p => p.st === 'gold').length, mould = d.parts.filter(p => p.st === 'mould').length, b = d.parts.filter(p => p.st === 'quick' && !orphan(p)).length, s = d.parts.filter(orphan).length;
    const going = `${b ? `<i class="run">${b} building</i> · ` : ''}${s ? `${s} stalled${dag} · ` : ''}`;
    if (d.parts.some(p => p.st === 'wait')) return '<i class="asks">needs you</i>';
    if (mould) return `${going}${mould} proposed · ready to begin`;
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
  // How far along: tasks done of those planned, and requirements proven of those the contract has.
  F.progOf = p => `${p.tasks[1] ? `${p.tasks[0]} of ${p.tasks[1]} tasks · ` : ''}${p.prog} of ${p.of} proven`;
  // Under a part's name, when it is not being built.
  const wordOf = p => (p.st === 'wait' ? '<i class="asks">needs you</i>' : p.st === 'mould' ? 'proposed' : '');

  // A cluster on the stone: its cells tinted, and a border along the grid wherever a cell of it meets one that is not.
  const SIDE = [[1, 2], [0, 1], [5, 0], [4, 5], [3, 4], [2, 3]]; // the corners of the side a cell shares with each neighbour, in LUGS order
  const corner = ([x, y], i) => { const a = (Math.PI / 180) * (60 * i - 90); return f1(x + R * Math.cos(a)) + ' ' + f1(y + R * Math.sin(a)); };
  const clusterG = (cl, cls) => {
    const set = new Set(cl.cells.map(key)), fill = cl.cells.map(c => hex(...px(c), R + 0.4)).join('');
    const edge = cl.cells.flatMap(c => LUGS.slice(1).map((n, k) => (set.has(key(add(c, n))) ? '' : `M${corner(px(c), SIDE[k][0])}L${corner(px(c), SIDE[k][1])}`))).join('');
    return `<g class="cl${cls}" ${lk(...cl.has)} style="--c:${cl.hue}"><path class="cf" d="${fill}"/><path class="cb" d="${edge}"/></g>`;
  };
  const clusterName = (cl, cls) => `<div class="nm cl${cls}" data-cl="${cl.key}" ${lk(...cl.has)} style="left:${f1(cl.label[0])}px;top:${f1(cl.label[1])}px;--c:${cl.hue}">${cl.needs ? '<u></u>' : ''}${cl.name}</div>`;

  // The pieces (SVG) and their names (words, in the same field units). o.ghost: the cells a moved piece would
  // settle on; o.over: anything drawn above the pieces; o.sel: the selected piece; o.plan: a suggested
  // reorganization, drawn over the field as it is (what each cluster would gain, where each piece would stand, and a
  // line from where it stands).
  F.draw = (m, o = {}) => {
    const by = Object.fromEntries(m.convos.map(c => [c.id, c])), sel = id => (id === o.sel ? ' sel' : ''), lh = d => (by[d.conv] ? `--lh:${A.code(by[d.conv].code).hue};` : '');
    const cords = m.designs.filter(d => d.conv && by[d.conv]).map(d => cord(by[d.conv], d));
    const ghost = (o.ghost || []).map(c => { const [x, y] = px(c); return `<path class="ghostcell" d="${hex(x, y, R - 1.2)}"/>`; }).join('');
    // (a cluster the proposal would take in gives up its name to the proposed one while the proposal is drawn)
    const plan = o.plan, pre = plan ? plan.clusters : [], named = m.clusters.filter(cl => !pre.some(q => cl.ids.every(id => q.has.has(id))));
    const place = id => (c => (c ? px(c.at) : px(m.designs.find(d => d.id === id).at)))(by[id]);
    const moves = plan ? Object.entries(plan.at).map(([id, to]) => `<path class="mvline" d="M${place(id).map(f1).join(' ')}L${px(to).map(f1).join(' ')}"/>` + `<circle class="planned" cx="${f1(px(to)[0])}" cy="${f1(px(to)[1])}" r="${by[id] ? 23 : 40}"/>`).join('') : '';
    const pieces = `<defs><clipPath id="atomclip"><path d="${hex(0, 0, 22.6)}"/></clipPath></defs>`
      + m.clusters.map(cl => clusterG(cl, '')).join('') + pre.map(cl => clusterG(cl, ' pre')).join('') + `<g class="centre">${lugs('clug')}<circle class="cbez" r="43"/>${A.markG(36)}</g>`
      + cords.map(c => c.line).join('') + m.designs.map(rods).join('') + m.designs.map(d => plate(d, lh(d))).join('') + m.designs.map(d => standing(d).map(p => atom(d, p, lh(d))).join('')).join('')
      + m.convos.map(seal).join('') + cords.map(c => c.knot).join('') + ghost + moves + (o.over || '');
    // a seal, a plate and a part carry their full title. A part being built says under it what the work is doing:
    // in a word from far off; near, the step in full, then who is doing it. A description shows only where one
    // was written and there is room for it: a design's when he is near, a part's when he is close
    const pos = ([x, y], dy) => `style="left:${f1(x)}px;top:${f1(y + dy)}px`;
    const names = named.map(cl => clusterName(cl, '')).join('') + pre.map(cl => clusterName(cl, ' pre')).join('')
      + m.designs.map(d => {
        const line = F.lineOf(d);
        return `<div class="nm dn st-${F.stateOf(d)}${d.conv ? '' : ' loose'}${sel(d.id)}" ${lk(d.id)} ${pos(px(d.at), 62)}"><b>${d.nm}${d.inv ? dag : ''}</b>${line ? `<span>${line}</span>` : ''}${d.why ? `<span class="ds">${d.why}</span>` : ''}</div>`
          + standing(d).map(p => {
            const w = wordOf(p), told = p.st === 'quick' ? `<span class="lv">${F.verbOf(p)}</span><span class="live">${F.stepOf(p)}</span><span class="who">${F.whoOf(p)}</span>` : w ? `<span class="st">${w}</span>` : '';
            return `<div class="nm pn st-${p.st}${orphan(p) ? ' stalled' : ''}${sel(p.id)}" ${lk(p.id)} ${pos(px(add(d.at, p.rel)), 26)};--warm:${F.warmth(p)}"><b>${p.nm}${p.inv ? dag : ''}</b>${told}${p.why ? `<span class="ds">${p.why}</span>` : ''}</div>`;
          }).join('');
      }).join('')
      + m.convos.map(c => `<div class="nm cn${m.clusters.some(cl => cl.has.has(c.id)) ? ' inc' : ''}${sel(c.id)}" ${lk(c.id)} ${pos(px(c.at), -29)};--h:${A.code(c.code).hue}"><b>${c.title}${c.inv ? dag : ''}</b>${c.now ? `<span class="ds">${c.now}</span>` : ''}<i class="cd">${A.code(c.code).name}</i></div>`).join('');
    return { pieces, names };
  };
  // The stone, as one repeating tile: the desk's three near shades of cut stone repeat every five cells across and
  // ten rows down. The phone lays the tile as the field's ground, so the field has no edge at any distance and a
  // phone paints fifty cells once. Returns the tile as a picture, with its size in field units.
  F.floor = () => {
    const shade = ['', '', ''], w = 5 * HW, h = 15 * R, fills = ['#101c21', '#12202a', '#0f191d'];
    for (let r = -1; r <= 10; r++) for (let q = -7; q <= 6; q++) { const [x, y] = px([q, r]); shade[(((q * 7 + r * 13) % 5) + 5) % 3] += hex(x, y, R - 1.3); }
    return { w, h, svg: `<svg xmlns="http://www.w3.org/2000/svg" width="${f1(w)}" height="${h}" viewBox="0 0 ${f1(w)} ${h}">${shade.map((d, i) => `<path fill="${fills[i]}" stroke="rgba(150,205,205,0.055)" d="${d}"/>`).join('')}</svg>` };
  };
})();
