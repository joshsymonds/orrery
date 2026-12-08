// Round 11, "blueprint": a contract is a set of blueprints that fill in. This file draws them; sheets.js holds
// what each one shows. A blueprint is one artifact on a drafting sheet, in three layers: the ghost of what is there
// now, the blueprint of what will be, and what has been built so far, in the colour of the part that built it.
// Every artifact is a list of regions with stable keys, because that is what a capture gives the engine: an
// outline, one region to a line. Nothing here is drawn from pixels.
(() => {
  const { A, W, F } = window;
  const B = (window.B = {});
  const SW = 900; // a sheet's own width; it is scaled to the room it is given
  const dag = '<sup class="dag">†</sup>';
  const esc = s => String(s).replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');

  // ---- tinctures. A part's colour within its design, in start order. Six pigments, each clear of the stage
  // colours (quicksilver, gold, peach, verdigris) and of red, which means "outside the contract". From the
  // seventh part they come round again, stippled.
  B.TINCT = ['#6aa5ff', '#57d08c', '#bd8cff', '#ff7fb4', '#f2cf3c', '#3fd4d0']; // azurite, malachite, tyrian, madder, orpiment, turquoise
  B.order = d => [...d.parts].sort((a, b) => a.tier - b.tier || a.rel[1] - b.rel[1]);
  B.tint = (d, pid) => { const i = B.order(d).findIndex(p => p.id === pid); return { hue: B.TINCT[i % 6], dots: i >= 6 }; };
  B.of = d => W.BP[d.id];

  // ---- kinds. Three families: a shape to capture, a number to measure, a scenario to run.
  const KIND = {
    web: ['Web page', 'M3 5h18v14H3zM3 9h18'], phone: ['Phone screen', 'M8 3h8v18H8zM11 18h2'], tui: ['Terminal screen', 'M3 5h18v14H3zM6 9l3 3-3 3M12 15h5'],
    cli: ['Command output', 'M4 8l4 4-4 4M11 16h8'], api: ['Request and answer', 'M9 4c-3 0-2 4-2 5s-1 3-3 3c2 0 3 2 3 3s-1 5 2 5M15 4c3 0 2 4 2 5s1 3 3 3c-2 0-3 2-3 3s1 5-2 5'],
    seq: ['Who calls whom', 'M6 3v18M18 3v18M6 8h12M15 5l3 3-3 3M18 16H6M9 13l-3 3 3 3'], fault: ['A fault, step by step', 'M13 3L5 13h6l-1 8 8-10h-6z'],
    config: ['Config', 'M4 7h9M17 7h3M4 17h3M11 17h9M15 5v4M9 15v4'], schema: ['Schema', 'M4 5h16v4H4zM4 9v10h16V9M10 9v10'], code: ['Code shape', 'M9 7l-5 5 5 5M15 7l5 5-5 5'],
    measure: ['A measure', 'M4 20V5M4 20h16M7 16l4-5 3 3 5-7'], scenario: ['A scenario', 'M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z'], none: ['Nothing to show yet', 'M12 17v.5M9.5 9a2.5 2.5 0 1 1 3.6 2.3c-.8.5-1.1 1-1.1 2.2'],
  };
  const kindIc = (k, s = 14) => `<svg class="ic" width="${s}" height="${s}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${KIND[k][1]}"/></svg>`;

  // ---- the series. A design's captures in order: the base, each passed batch, each landing. `at` is how far
  // along it he is looking; a region is poured once a batch of its part has changed it, and set once that part
  // has landed.
  const landAt = (bp, pid) => { const i = bp.caps.findIndex(c => c.part === pid && c.k === 'land'); return i < 0 ? Infinity : i; };
  // What has filled a region by `at`: each part that changed it, in the order they did.
  const fills = (bp, d, r, at) => (r.by || []).map((pid, i) => ({ pid, from: [].concat(r.at)[i], ...B.tint(d, pid) })).filter(f => f.from <= at).sort((a, b) => a.from - b.from).map(f => ({ ...f, set: at >= landAt(bp, f.pid) }));
  const stripes = fs => `repeating-linear-gradient(135deg, ${fs.map((f, i) => `${f.hue} ${i * 9}px ${(i + 1) * 9}px`).join(', ')})`;
  // How a region stands in the layer he is looking at. before: only what is there now. plan: only the blueprint.
  // now: the blueprint with what has been built on it, over the ghost.
  function stand(bp, d, r, o) {
    if (r.wont) return o.layer === 'before' ? null : { cls: `wont${r.unck ? ' unck' : ''}` };
    if (r.varies) return { cls: 'varies' };
    if (r.same) return { cls: 'same' };
    const fs = o.layer === 'now' && o.fills ? fills(bp, d, r, o.at) : [], mine = !o.only || (r.by || []).includes(o.only);
    if (r.gone) return o.layer === 'plan' || fs.length ? null : { cls: `was${mine ? '' : ' dim'}`, tag: r.gone };
    if (o.layer === 'before') return r.was ? { cls: 'was', html: r.was } : null;
    if (!fs.length) return { cls: `todo${mine ? '' : ' dim'}${r.drawn ? ' drawn' : ''}` };
    const last = fs[fs.length - 1];
    return { cls: `done${fs.every(f => f.set) ? ' set' : ''}${fs.length > 1 ? ' two' : ''}${r.merged && fs.length > 1 ? ' merged' : ''}${mine ? '' : ' dim'}${last.dots ? ' stip' : ''}`, fs, by: ` data-by="${last.pid}" data-from="${last.from}"`,
      style: `--t:${last.hue};${fs.length > 1 ? `--tt:${stripes(fs)};` : ''}`, tip: fs.map(f => `${partOf(d, f.pid).nm}: ${f.set ? 'landed' : 'changed, not landed'}`).join(' · ') };
  }
  const partOf = (d, pid) => d.parts.find(p => p.id === pid);

  // ---- the pieces an artifact is drawn from. They take their colour from the region they stand in, so the same
  // drawing reads as a ghost, a blueprint or a built thing.
  B.h = {
    lab: t => `<i class="l">${t}</i>`, val: t => `<b>${t}</b>`, bar: p => `<u class="m"><s style="width:${p}%"></s></u>`,
    blk: n => `<u class="k">${Array.from({ length: 10 }, (_, i) => `<s${i < n ? ' class="on"' : ''}></s>`).join('')}</u>`,
    dot: () => '<s class="d"></s>', btn: t => `<span class="bt">${t}</span>`, line: w => `<s class="tl" style="width:${w}%"></s>`,
  };

  // ---- pins. A criterion is a numbered balloon on the thing it is about. The few that matter most are large and
  // carry their words on a leader into the sheet's margin; the rest say theirs when touched. A pin turns when a
  // judge has ruled on it: holds, fails, or could not tell.
  const verdict = (pin, at) => { let v = ''; for (const [i, w] of pin.v || []) if (i <= at) v = w; return v; };
  const VSAY = { '': 'not judged yet', holds: 'holds', fails: 'failed its last judging', unsure: 'the judge could not tell' };
  const VMARK = { holds: '<path d="M-4 0l3 3 5-6"/>', fails: '<path d="M-3.5 -3.5l7 7M3.5 -3.5l-7 7"/>', unsure: '<path d="M-2.4 -2.2a2.5 2.5 0 1 1 3.6 2.2c-.8.5-1.2.9-1.2 1.8M0 4.6v.2"/>' };
  const pinsFor = (bp, sh, o) => (o.layer === 'before' ? [] : bp.pins.filter(p => p.sheet === sh.id && (p.rev || 1) <= o.rev && !(p.until && o.rev >= p.until)).map(p => { const v = verdict(p, o.at), moved = p.moved && o.rev >= p.moved; return { ...p, v, moved, cls: `${p.big ? ' maj' : ''}${v ? ' v-' + v : ''}${o.pin === p.n ? ' on' : ''}${!o.only || p.part === o.only ? '' : ' dim'}` }; }));
  const balloon = p => `<b>${p.n}</b>${p.v ? `<svg viewBox="-8 -8 16 16">${VMARK[p.v]}</svg>` : ''}`;
  // A pin stands on its region at any scale, and never past the sheet's right edge, where the pane would cut it.
  const pinsOn = (bp, d, sh, o) => `<div class="pins">${pinsFor(bp, sh, o).map(p => `<button class="pin${p.cls}" data-do="bppin:${p.n}" data-pin="${p.n}" style="left:${Math.min(p.at[0] * o.z, widthOf(sh) * o.z - 20).toFixed(1)}px;top:${(p.at[1] * o.z).toFixed(1)}px" title="${esc(p.say)} · ${VSAY[p.v]} · ${p.req} of ${esc(partOf(d, p.part).nm)}">${balloon(p)}</button>`).join('')}</div>`;
  // The title block: each pin's words, the large ones first. Drawn small, a sheet's own words are too small to
  // read, so what won't be built is said here too.
  function block(bp, d, sh, o) {
    const pins = pinsFor(bp, sh, o).sort((a, b) => !!b.big - !!a.big || a.n - b.n), small = o.z < 0.8 && o.layer !== 'before';
    const wont = small ? [...(sh.regions ? sh.regions(o.rev).map(r => r[6]) : sh.lines ? sh.lines(o.rev).map(r => r[2]) : sh.calls ? sh.calls(o.rev).map(r => r[4]) : [])].filter(r => r && r.wont) : [];
    // a region two parts have changed: both by title, in the order they did, under the stripes the region wears
    const twos = o.layer === 'now' && sh.live ? keyed(sh).map(r => ({ r, fs: fills(bp, d, r, o.at) })).filter(x => x.fs.length > 1) : [];
    const two = twos.map(({ r, fs }) => `<div class="pnote twon"><i class="sw" style="--tt:${stripes(fs)}"></i><span><strong>Changed by ${fs.length} parts</strong><em>${fs.map(f => partOf(d, f.pid).nm).join(', then ')}. ${r.merged ? 'The release merged them.' : 'The newest is shown.'}</em></span></div>`).join('');
    return pins.length || wont.length || two ? `<div class="pnotes">${pins.map(p => `<div class="pnote${p.cls}" data-do="bppin:${p.n}"><span class="pin${p.cls}">${balloon(p)}</span><span><strong>${p.say}</strong><em>${p.moved ? '<i class="pmv">moved</i>' : ''}${VSAY[p.v]}${p.seen && p.big ? ` · ${p.seen}` : ''}</em></span></div>`).join('')}${wont.map(r => `<div class="pnote wontn${r.unck ? ' unck' : ''}"><i class="sw"></i><span><strong>Won’t be built</strong><em>${r.wont}<i>${r.check}</i></em></span></div>`).join('')}${two}</div>` : '';
  }

  // ---- a shape drawn from boxes: a web page, a phone screen. Each region is a box at its place.
  const tab = st => (st.fs ? `<span class="tabs">${st.fs.map(f => `<s style="--t:${f.hue}"></s>`).join('')}</span>` : '');
  function boxes(bp, d, sh, o) {
    return sh.regions(o.rev).map(([k, x, y, w, h, html, r = {}]) => {
      const st = stand(bp, d, { ...r, k }, o);
      if (!st) return '';
      const words = r.wont ? `<span class="wl"><b>Won’t be built</b>${r.wont}<i>${r.check}</i></span>` : st.tag ? `<em class="tag">${st.tag}</em>` : r.varies ? '<em class="tag">varies between captures</em>' : '';
      return `<div class="rg ${st.cls}" data-k="${k}"${st.by || ''} style="left:${x}px;top:${y}px;width:${w}px;height:${h}px;${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><div class="in">${st.html || html}</div>${words}${tab(st)}</div>`;
    }).join('') + (sh.frame ? `<div class="frame" style="left:${sh.frame[0]}px;top:${sh.frame[1]}px;width:${sh.frame[2]}px;height:${sh.frame[3]}px"></div>` : '');
  }

  // ---- a shape drawn from lines: command output, a request and its answer, a config file, a schema, a code
  // shape, a terminal screen. Each line is a region. A line that goes is struck; a line that comes is blueprint.
  function lines(bp, d, sh, o) {
    const rows = sh.lines(o.rev).map(([k, text, r = {}]) => {
      if (r.head) return `<div class="ln head"><code>${text}</code></div>`;
      const st = stand(bp, d, { ...r, k }, o);
      if (!st) return '';
      const sign = r.wont ? '×' : r.gone ? '−' : r.same || r.varies ? '' : '+';
      const words = r.wont ? `<span class="wl"><b>Won’t be built</b>${r.wont}<i>${r.check}</i></span>` : st.tag ? `<em class="tag">${st.tag}</em>` : r.varies ? '<em class="tag">varies between captures</em>' : r.note && o.layer !== 'before' ? `<em class="tag n">${r.note}</em>` : '';
      return `<div class="ln rg ${st.cls}" data-k="${k}"${st.by || ''} style="${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><i class="lsg">${sign}</i><code>${st.html || text}</code>${words}${tab(st)}</div>`;
    }).join('');
    return `<div class="tx${sh.cols ? ' cols' : ''}" style="left:20px;top:${sh.top || 14}px;width:${sh.tw || 560}px">${rows}</div>`;
  }

  // ---- who calls whom. Lanes, and calls in order; each call is a region.
  function calls(bp, d, sh, o) {
    const lx = i => 110 + i * ((SW - 220) / (sh.lanes.length - 1)), top = 46, step = sh.step;
    const lanes = sh.lanes.map((l, i) => `<g class="lane"><path d="M${lx(i)} ${top}V${sh.h - 84}"/><rect x="${lx(i) - 76}" y="12" width="152" height="26" rx="5"/><text x="${lx(i)}" y="29">${l}</text></g>`).join('');
    let row = 0;
    const arrows = sh.calls(o.rev).map(([k, a, b, text, r = {}]) => {
      const st = stand(bp, d, { ...r, k }, o);
      if (!st) return '';
      const y = top + 26 + row++ * step + (r.wont ? 10 : 0), x0 = lx(a), x1 = lx(b), dir = x1 > x0 ? 1 : -1, mid = (x0 + x1) / 2;
      const label = r.wont ? `Won’t be built: ${r.wont}` : text + (st.tag ? ` · ${st.tag}` : '');
      return `<g class="call rg ${st.cls}" data-k="${k}"${st.by || ''} style="${st.style || ''}">${st.tip ? `<title>${esc(st.tip)}</title>` : ''}${r.wont ? `<rect class="hatch" x="${Math.min(x0, x1) + 8}" y="${y - 9}" width="${Math.abs(x1 - x0) - 16}" height="18" rx="3"/>` : ''}
        <path class="shaft" d="M${x0 + dir * 4} ${y}H${x1 - dir * 6}"/><path class="ah" d="M${x1 - dir * 14} ${y - 6}L${x1 - dir * 4} ${y}L${x1 - dir * 14} ${y + 6}"/><circle cx="${x0}" cy="${y}" r="3.2"/>
        <text x="${mid}" y="${y - (r.wont ? 14 : 8)}">${label}</text>${r.wont ? `<text class="ck" x="${mid}" y="${y + 23}">${r.check}</text>` : ''}${st.fs && st.fs.length > 1 ? `<path class="shaft second" style="stroke:${st.fs[0].hue}" d="M${x0 + dir * 4} ${y + 3.5}H${x1 - dir * 12}"/>` : ''}</g>`;
    }).join('');
    return `<svg class="seq" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}"><defs><pattern id="bphatch" patternUnits="userSpaceOnUse" width="11" height="11" patternTransform="rotate(45)"><rect width="5" height="11" fill="rgba(255,90,90,.42)"/></pattern></defs>${lanes}${arrows}</svg>`;
  }

  // ---- a fault, step by step. The fault has the first lane; time runs across in steps, not seconds. Each beat is
  // a region.
  function beats(bp, d, sh, o) {
    const x0 = 150, cw = (SW - x0 - 20) / sh.cols, lh = 44, top = 14;
    const heads = sh.lanes.map((l, i) => `<div class="blane${i ? '' : ' flt'}" style="top:${top + i * lh}px;height:${lh - 6}px"><b>${l}</b></div>`).join('');
    const cells = sh.beats(o.rev).map(([k, lane, col, span, text, r = {}]) => {
      const st = stand(bp, d, { ...r, k }, o);
      if (!st) return '';
      return `<div class="rg beat ${st.cls}${lane ? '' : ' flt'}" data-k="${k}"${st.by || ''} style="left:${x0 + col * cw + 3}px;top:${top + lane * lh}px;width:${span * cw - 6}px;height:${lh - 6}px;${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><div class="in">${st.html || text}</div>${st.tag ? `<em class="tag">${st.tag}</em>` : ''}${tab(st)}</div>`;
    }).join('');
    return heads + cells;
  }

  // ---- a measure. One axis. The ghost is today's spread on the fixed scene; the blueprint is a band on the same
  // axis; each part is one step toward it, measured at its tip, with the spread of its repeated runs. A step
  // smaller than the spread is within noise and is credited to no one; a step backward is tarnished.
  function measure(bp, d, sh, o) {
    const M = sh.m, y = v => 252 - ((v - M.lo) / (M.hi - M.lo)) * 214, x0 = 70, colW = 118, cx = i => 262 + i * colW, x1 = SW - 20;
    const ticks = Array.from({ length: (M.hi - M.lo) / M.tick + 1 }, (_, i) => M.lo + i * M.tick).map(v => `<g class="tick"><path d="M${x0} ${y(v)}H${x1}"/><text x="${x0 - 8}" y="${y(v) + 4}">${v}</text></g>`).join('');
    const hist = M.hist.map(([v, n]) => `<rect class="hb" x="${x0 + 6}" y="${y(v + M.bin / 2)}" width="${n * 6}" height="${y(v - M.bin / 2) - y(v + M.bin / 2) - 1}"/>`).join('');
    const band = o.layer === 'before' ? '' : `<g class="band"><rect x="${x0}" y="${y(M.band[1])}" width="${x1 - x0}" height="${y(M.band[0]) - y(M.band[1])}"/><text x="${x0 + 10}" y="${y(M.band[1]) + 18}">${M.bandSay}</text></g>`;
    const base = `<g class="mbase"><path d="M${x0} ${y(M.base)}H${x1}"/>${hist}<text x="${x1 - 8}" y="${y(M.base) + 17}">today: ${M.base} ${M.unit}${M.baseSay ? ' · ' + M.baseSay : ''}</text></g>`;
    let v = M.base, col = 0, out = '';
    for (const s of M.steps) {
      const f = fills(bp, d, { by: [s.part], at: s.at }, o.layer === 'now' ? o.at : -1)[0], x = cx(col++), mine = !o.only || s.part === o.only, words = partOf(d, s.part).nm.split(' '), half = Math.ceil(words.length / 2), name = `<text class="sn" x="${x}" y="268">${words.slice(0, half).join(' ')}</text><text class="sn" x="${x}" y="282">${words.slice(half).join(' ')}</text>`;
      if (o.layer === 'before') continue;
      if (!f) { out += `<g class="step todo${mine ? '' : ' dim'}"><rect x="${x - 30}" y="${y(M.band[0])}" width="60" height="${y(v) - y(M.band[0])}"/>${name}<text class="sv" x="${x}" y="${y(M.band[0]) - 9}">not measured yet</text></g>`; continue; }
      const to = v + s.d, noise = Math.abs(s.d) < s.spread, back = s.d < 0 && !noise, cls = noise ? 'noise' : back ? 'back' : 'gain', top = Math.min(y(v), y(to)), hgt = Math.max(2, Math.abs(y(v) - y(to)));
      out += `<g class="step ${cls}${f.set ? ' set' : ''}${mine ? '' : ' dim'}" data-by="${f.pid}" data-from="${f.from}" style="--t:${f.hue}"><title>${esc(partOf(d, s.part).nm)}</title><path class="join" d="M${x - colW + 30} ${y(v)}H${x - 30}"/><rect x="${x - 30}" y="${top}" width="60" height="${hgt}"/>${back ? `<rect class="tarn" x="${x - 30}" y="${top}" width="60" height="${hgt}"/>` : ''}
        <path class="whisk" d="M${x} ${y(to + s.spread)}V${y(to - s.spread)}M${x - 7} ${y(to + s.spread)}h14M${x - 7} ${y(to - s.spread)}h14"/>${name}
        <text class="sv" x="${x}" y="${Math.min(top, y(to + s.spread)) - 7}">${noise ? 'within noise' : (s.d > 0 ? '+' : '−') + Math.abs(s.d).toFixed(1)}${s.inv ? '†' : ''}</text>${noise ? `<text class="sb" x="${x}" y="${y(to + s.spread) - 22}">credited to no one</text>` : ''}${back ? `<text class="sb" x="${x}" y="${Math.max(top + hgt, y(to - s.spread)) + 15}">a step back</text>` : ''}</g>`;
      if (!noise) v = to;
    }
    const nowAt = o.layer === 'now' && v !== M.base ? `<g class="mnow"><path d="M${cx(col) - 80} ${y(v)}H${x1}"/><text x="${x1 - 8}" y="${y(v) - 7}">now: ${v.toFixed(1)} ${M.unit}</text></g>` : '';
    return `<svg class="meas" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}"><defs><pattern id="bptarn" patternUnits="userSpaceOnUse" width="7" height="7" patternTransform="rotate(45)"><rect width="3" height="7" fill="#0a1524"/></pattern></defs>${ticks}${band}${base}${out}${nowAt}</svg>`;
  }

  // ---- a scenario. A small map of what talks to what, with the lines of trust drawn. The ghost is every path
  // that gets through today, each one a probe that succeeds at the base. The blueprint seals each. A path is
  // sealed, in a part's colour, when that part's tip makes its probe fail. A threat with no probe is unchecked.
  function scenario(bp, d, sh, o) {
    const S = sh.s, more = o.rev > 1 && !o.dropped, paths = S.paths.filter(p => !p[4].rev || more), says = {};
    const zones = S.zones.map(([x, y, w, h, t]) => `<g class="zone"><rect x="${x}" y="${y}" width="${w}" height="${h}" rx="10"/><text x="${x + 12}" y="${y + 18}">${t}</text></g>`).join('');
    const ways = paths.map(([k, pts, bar, node, r]) => {
      const unck = !r.by, f = unck ? null : fills(bp, d, { by: r.by, at: r.at }, o.layer === 'now' ? o.at : -1)[0], mine = !o.only || (r.by || []).includes(o.only), [bx, by, rot] = bar;
      const cls = unck ? 'unck' : f ? `sealed${f.set ? ' set' : ''}` : o.layer === 'before' ? 'open' : 'open todo';
      says[node] = { cls: `${cls}${mine ? '' : ' dim'}`, hue: f && f.hue, text: unck ? 'unchecked: nothing probes it' : f ? `sealed${f.set ? '' : ' at its tip'}: the probe fails` : r.open, by: f && partOf(d, f.pid).nm };
      return `<g class="path ${cls}${mine ? '' : ' dim'}" data-k="${k}"${f ? ` data-by="${f.pid}" data-from="${f.from}"` : ''} style="${f ? `--t:${f.hue}` : ''}"><title>${esc(r.probe || 'no probe')}</title><path class="way" d="M${pts.map(p => p.join(' ')).join('L')}"/><circle class="from" cx="${pts[0][0]}" cy="${pts[0][1]}" r="4"/>
        ${o.layer === 'before' || unck ? '' : `<g class="bar" transform="translate(${bx} ${by}) rotate(${rot})"><rect x="-4.5" y="-15" width="9" height="30" rx="2"/></g>`}</g>`;
    }).join('');
    const nodes = S.nodes.filter(n => !n[6] || more).map(([id, x, y, w, h, t]) => { const st = says[id]; return `<g class="node${st ? ' ' + st.cls : ''}"${st && st.hue ? ` style="--t:${st.hue}"` : ''}><rect x="${x}" y="${y}" width="${w}" height="${h}" rx="6"/><text x="${x + w / 2}" y="${y + (st ? 19 : h / 2 + 4)}">${t}</text>${st ? `<text class="sub" x="${x + w / 2}" y="${y + 34}">${st.text}</text>${st.by ? `<text class="who" x="${x + w / 2}" y="${y + 48}">by ${st.by}</text>` : ''}` : ''}</g>`; }).join('');
    return `<svg class="scen" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}">${zones}${ways}${nodes}</svg>`;
  }

  // ---- a goal with nothing to show it is done. It cannot be accepted. The conversation asks what would show it,
  // and offers what it can capture, measure or run.
  const none = sh => `<div class="nob"><div class="q"><span class="lbl">Nothing shows this is done</span><b>“${sh.goal}”${dag}</b><p>${sh.ask}</p></div><div class="offers">${sh.offers.map(([k, t, s], i) => `<button data-do="bpoffer:${i}">${kindIc(k, 18)}<span><b>${t}</b><em>${s}</em></span></button>`).join('')}</div></div>`;

  const DRAW = { web: boxes, phone: boxes, tui: lines, cli: lines, api: lines, config: lines, schema: lines, code: lines, seq: calls, fault: beats, measure, scenario };
  // How much of a sheet has been filled by `at`, as each part's share: for the plate on the field and the folio.
  const keyed = sh => (sh.regions ? sh.regions(9).map(r => r[6]) : sh.lines ? sh.lines(9).map(r => r[2]) : sh.calls ? sh.calls(9).map(r => r[4]) : sh.beats ? sh.beats(9).map(r => r[5]) : sh.m ? sh.m.steps.map(s => ({ by: [s.part], at: s.at })) : sh.s ? sh.s.paths.map(p => p[4]) : []).filter(r => r && r.by && !r.wont);
  B.share = (bp, d, sh, at) => { const rs = keyed(sh); return { n: rs.length, parts: B.order(d).map(p => ({ pid: p.id, hue: B.tint(d, p.id).hue, n: rs.filter(r => fills(bp, d, r, at).some(f => f.pid === p.id) && fills(bp, d, r, at).slice(-1)[0].pid === p.id).length })).filter(x => x.n) }; };
  const stateSay = (bp, d, sh, at) => { const s = B.share(bp, d, sh, at), n = s.parts.reduce((a, b) => a + b.n, 0); return sh.kind === 'none' ? 'nothing shows it’s done' : !sh.live ? 'drawn only' : !n ? 'not started' : n === s.n ? 'filled' : `${n} of ${s.n} filled`; };

  // ---- one sheet, drawn at its own width and scaled to its room. o: { z scale, layer, at, rev, pin, only, thumb }.
  const widthOf = sh => (sh.tw ? sh.tw + 40 : SW);
  B.sheet = (bp, d, sh, o) => {
    const draw = sh.kind === 'none' ? none(sh) : DRAW[sh.kind](bp, d, sh, { ...o, fills: sh.live }); // a sheet nothing captures never fills
    return `<div class="bpv k-${sh.kind} l-${o.layer}${o.thumb ? ' thumb' : ''}" style="width:${Math.round(widthOf(sh) * o.z)}px;height:${Math.round((o.thumb ? Math.min(sh.h, 250) : sh.h) * o.z)}px"><div class="bpa" style="width:${widthOf(sh)}px;height:${sh.h}px;transform:scale(${o.z.toFixed(4)})">${draw}</div>${o.thumb || sh.kind === 'none' ? '' : pinsOn(bp, d, sh, o)}</div>`;
  };
  // What its cartouche says about how it is captured. A sheet nothing captures is a drawn target: it does not
  // fill, and says so.
  const capSay = (sh, o) => (sh.m ? `<span class="cap">${sh.m.scene}</span>` : '') + (sh.kind === 'none' ? '' : !sh.live ? `<span class="cap off">Drawn target. ${sh.nolive} It doesn’t fill; its pins are still judged.</span>` : sh.ghost === 'drawn' ? '<span class="cap off">The ghost is drawn, not captured: this can’t run on the old code.</span>' : sh.restyled && o.at >= sh.restyled && o.layer === 'now' ? `<span class="cap off">Restyled by ${sh.restyledBy}. Its outline didn’t change, and looks aren’t judged. <button data-do="bplooks">${o.looks ? 'Hide' : 'Show'} the two pictures</button></span>` : '');

  // ---- under a sheet: who has filled it. Each part that changes this sheet, by title and in its colour, with how
  // much of the sheet is its own and its captures in order. He presses a capture to see the sheet as it stood
  // then. A landing with no capture is a gap, and nothing is drawn across it.
  function series(bp, d, sh, o) {
    const sv = B.share(bp, d, sh, o.at), mark = (c, i) => `<button class="cm k-${c.k}${i === o.at ? ' on' : ''}${i > o.at ? ' ahead' : ''}" data-do="bpat:${i}" title="${esc(c.say)}${c.when ? ' · ' + c.when : ''}" aria-label="${esc(c.say)}"><s></s></button>`;
    const groups = B.order(d).filter(p => keyed(sh).some(r => r.by.includes(p.id))).map(p => {
      const t = B.tint(d, p.id), mine = sv.parts.find(x => x.pid === p.id), all = keyed(sh).filter(r => r.by.includes(p.id)).length, marks = bp.caps.map((c, i) => (c.part === p.id ? mark(c, i) : '')).join('');
      return `<div class="sgr${mine ? '' : ' none'}" style="--t:${t.hue}"><span class="cms">${marks}</span><b>${p.nm}${p.inv ? dag : ''}</b><i>${mine ? `${mine.n} of ${all} here` : `0 of ${all} here`}</i></div>`;
    }).join('');
    const c = bp.caps[o.at];
    return `<div class="series"><div class="sgs"><div class="sgr base"><span class="cms">${mark(bp.caps[0], 0)}</span><b>Before</b><i>${bp.caps[0].when}</i></div>${groups}</div><p class="csay${c.k === 'gap' || c.k === 'recut' ? ' off' : ''}"><span class="lbl">Shown</span>${c.say}${c.when ? ` · ${c.when}` : ''}${c.inv ? dag : ''}</p></div>`;
  }

  // ---- held as it is. Everything a capture reaches that the contract does not target must read the same at
  // each tip as at the base. It is a count, not a drawing. A change outside every blueprint needs no judge: it is
  // marked here in red, with who made it. What no capture reaches is said in grey.
  function held(bp, d, o) {
    const out = (bp.strayed || []).filter(s => s.at <= o.at && o.layer === 'now' && !(o.strays || {})[s.k]), t = s => B.tint(d, s.part);
    return `<section class="held${out.length ? ' broke' : ''}"><h4 class="sec">Held as it is<span>${bp.held.filter(h => !h.off).reduce((a, h) => a + h.n, 0)} captures must read the same after every part</span></h4>
      <div class="hrow">${bp.held.map(h => `<span class="hc${h.off ? ' off' : ''}">${kindIc(h.kind, 13)}<b>${h.off ? '' : h.n + ' '}${h.say}</b>${h.off ? '<em>not held by any capture</em>' : ''}${h.inv ? dag : ''}</span>`).join('')}</div>
      ${out.map(s => `<div class="stray" style="--t:${t(s).hue}"><span class="lbl">Changed outside the contract</span><b>${s.say}${dag}</b><em>by <i></i>${partOf(d, s.part).nm}</em><span class="sacts"><button data-do="bpstray:${s.k}:fix">Hand it to the planner</button><button data-do="bpstray:${s.k}:keep">Keep it as a side effect</button></span></div>`).join('')}</section>`;
  }

  // ---- the parts, as a key: each with its colour and its title, then on one line how it stands and as much of
  // its description as fits, in start order.
  // A part is never a colour or a mark alone: wherever its colour is used, its title is beside it.
  // A part's mark in its colour: dashed before it starts, washed while it is built, solid once it has landed.
  B.atom = (d, p) => `<svg class="ta st-${p.st}" style="--t:${B.tint(d, p.id).hue}" width="24" height="26" viewBox="-13 -14 26 28"><path class="pl" d="${F.hex(0, 0, 12)}"/>${A.sigilG(p.sig, 14, 1.1)}</svg>`;
  B.key = (d, says) => {
    const ps = B.order(d);
    return `<section class="bkey"><h4 class="sec">${ps.length === 1 ? '1 part' : `${ps.length} parts`}<span>in start order, each in its own colour</span></h4><div class="krow">${ps.map(p => `<a class="kp st-${p.st}" data-row="${p.id}" data-go="epic:${p.id}">${B.atom(d, p)}<b>${p.nm}${p.inv ? dag : ''}</b><em><i>${says(p)}</i> · ${p.why}</em></a>`).join('')}</div></section>`;
  };
  const key = B.key;

  // ---- the thin record under the blueprints: decisions, start order, and limits on how. One press down.
  const record = (bp, d) => (bp.record ? `<details class="brec"><summary>The record<span>${bp.record.map(r => r[0]).join(' · ')}</span></summary>${d.real ? `<h5>Named</h5><ul><li>${d.real}</li></ul>` : ''}${bp.record.map(([h, rows]) => `<h5>${h}</h5><ul>${rows.map(t => `<li>${t}</li>`).join('')}</ul>`).join('')}</details>` : '');

  // ---- a contract, as its blueprints. o: { w: room in px, sheet, layer, at, rev (the one shown), made (how many
  // exist), pin, only, note, strays, fresh, dropped, proposal, zoom, looks, keyLast: the phone puts the parts after the sheet }.
  B.contract = (d, o, says) => {
    const bp = B.of(d);
    if (!bp) return (o.only ? '' : key(d, says)) + '<p class="nobp">Its blueprints aren’t drawn in this wireframe.</p>';
    const all = B.sheets(d, o), mine = sh => !o.only || keyed(sh).some(r => r.by.includes(o.only)) || bp.pins.some(p => p.sheet === sh.id && p.part === o.only);
    const shown = all.filter(mine), sh = shown.find(s => s.id === o.sheet) || shown[0], z = Math.min(o.zoom ? 1 : 1.06, (o.zoom ? 9 : 1) * (o.w - 2) / widthOf(sh)), sides = all.filter(s => s.side).length;
    const cols = Math.max(1, Math.min(shown.length, Math.floor((o.w + 8) / 112))), fw = (o.w - 8 * (cols - 1)) / cols - 10; // the folio's columns, and a thumbnail's width
    const folio = shown.map((s, n) => {
      const sv = s.kind === 'none' ? null : B.share(bp, d, s, o.at);
      return `<a class="fo${s === sh ? ' on' : ''}${s.side ? ' side' : ''}${s.kind === 'none' ? ' blocked' : ''}" data-do="bpsheet:${s.id}" data-sheet="${s.id}"><div class="fth">${s.kind === 'none' ? '<i>?</i>' : B.sheet(bp, d, s, { ...o, z: fw / widthOf(s), pin: null, thumb: true })}</div>
        <span class="ft"><span class="fk">${kindIc(s.kind, 12)}${n + 1}${s.side ? '<em>side effect</em>' : ''}${o.fresh === s.id ? '<em class="new">new</em>' : ''}</span><b>${s.nm}</b></span>
        <span class="fs">${sv && s.live ? `<u>${sv.parts.map(p => `<s style="flex:${p.n};background:${p.hue}"></s>`).join('')}<s class="rest" style="flex:${sv.n - sv.parts.reduce((a, b) => a + b.n, 0)}"></s></u>` : ''}<i>${stateSay(bp, d, s, o.at)}</i></span></a>`;
    }).join('');
    const layers = sh.kind === 'none' ? '' : `<span class="layers">${[['before', 'Before', '1'], ['plan', 'Blueprint', '2'], ['now', o.proposal ? 'Both' : 'Now', '3']].map(([k, t, n]) => `<button class="${o.layer === k ? 'on' : ''}" data-do="bplayer:${k}">${t}<kbd>${n}</kbd></button>`).join('')}</span>`;
    const made = sh.revs ? Math.min(o.made, sh.revs.length) : 1; // the revisions his words have made of this sheet so far
    const revs = made > 1 && o.proposal ? `<span class="revs${o.fresh === sh.id ? ' fresh' : ''}"><button data-do="bprev:${o.rev - 1}"${o.rev > 1 ? '' : ' disabled'} aria-label="The revision before">${A.ui('left', 12)}</button>revision ${Math.min(o.rev, made)} of ${made}<button data-do="bprev:${o.rev + 1}"${o.rev < made ? '' : ' disabled'} aria-label="The revision after">${A.ui('right', 12)}</button></span>` : '';
    const said = sh.revs && o.proposal && o.rev > 1 && o.layer !== 'before' ? `<div class="revsay${o.fresh === sh.id ? ' fresh' : ''}"><span class="lbl">Revised</span>${sh.revs[Math.min(o.rev, sh.revs.length) - 1]}</div>` : '';
    const zoom = widthOf(sh) * 0.8 > o.w && sh.kind !== 'none' ? `<button class="zoomb${o.zoom ? ' on' : ''}" data-do="bpzoom" title="${o.zoom ? 'Fit the sheet to the pane' : 'Full size; drag to move'}">${o.zoom ? 'Fit' : 'Full size'}</button>` : '';
    const note = o.note && bp.pins.some(p => p.n === o.note.pin && p.sheet === sh.id) ? (p => `<form class="pnotebox" style="left:${Math.round(Math.min(Math.max(p.at[0] * z - 20, 8), o.w - 352))}px;top:${Math.round(p.at[1] * z + 26)}px"><span class="lbl">On pin ${p.n} · ${p.say}</span><textarea class="inp" rows="2" placeholder="Say what should change">${o.note.text || ''}</textarea><div><button type="button" class="quietb" data-do="bpnote">Cancel</button><button type="button" class="primary" data-do="bpsay"${o.note.text ? '' : ' disabled'}>Send to ${o.note.to}</button></div></form>`)(bp.pins.find(p => p.n === o.note.pin && (p.rev || 1) <= o.rev && !(p.until && o.rev >= p.until))) : '';
    return `${o.only || o.keyLast ? '' : key(d, says)}<section class="bps"><h4 class="sec">${o.only ? 'Its share of the blueprints' : 'Blueprints'}<span>${shown.length}${o.only ? ` of ${all.length}` : ''}${sides && !o.only ? ` · ${sides} side effect${sides > 1 ? 's' : ''}` : ''}</span>${shown.length > 1 ? '<em class="keys"><kbd>[</kbd><kbd>]</kbd></em>' : ''}</h4>
      ${shown.length > 1 ? `<div class="folio" style="grid-template-columns:repeat(${cols}, 1fr)">${folio}</div>` : ''}
      <figure class="bp k-${sh.kind}${sh.side ? ' side' : ''}${o.fresh === sh.id ? ' fresh' : ''}" data-sheet="${sh.id}"><figcaption class="bph"><span class="bpk">${kindIc(sh.kind)}${KIND[sh.kind][0]}${sh.side ? ' · side effect' : ''}</span><b>${sh.nm}${sh.inv ? dag : ''}</b>${revs}${zoom}${layers}</figcaption>
        ${capSay(sh, o)}${sh.restyled && o.looks && o.at >= sh.restyled && o.layer === 'now' ? `<div class="looks"><figure><div class="shot"></div><figcaption>A picture before · ${bp.caps[0].when}</figcaption></figure><figure><div class="shot"></div><figcaption>A picture after · ${bp.caps[sh.restyled].when}${dag}</figcaption></figure></div>` : ''}${said}<div class="bpw${o.zoom ? ' zoomed' : ''}">${B.sheet(bp, d, sh, { ...o, z })}${note}</div>${sh.kind === 'none' ? '' : block(bp, d, sh, { ...o, z })}${!o.proposal && sh.kind !== 'none' && sh.live ? series(bp, d, sh, o) : ''}</figure></section>
      ${o.only ? '' : (o.keyLast ? key(d, says) : '') + held(bp, d, o) + record(bp, d)}`;
  };
  // Where a design's series stands, read from its parts: a landed part has every capture of its own; a part being
  // built has one for each batch that has passed.
  B.atOf = d => {
    const bp = B.of(d), seen = {};
    let at = 0;
    for (let i = 1; i < bp.caps.length; i++) {
      const c = bp.caps[i], p = partOf(d, c.part);
      if (p.st === 'gold' || p.st === 'tarnish') at = i;
      else if (p.st === 'quick' && c.k !== 'land' && (seen[p.id] = (seen[p.id] || 0) + 1) <= (p.batches || 0)) at = i;
      else break;
    }
    return at;
  };
  // On the field a design's plate carries its blueprints: one of its six outer cells for each sheet, filling like
  // a vessel with the colours of the parts that have filled the sheet.
  B.lugs = (d, cells) => {
    const bp = B.of(d);
    if (!bp) return '';
    const at = B.atOf(d), R = 21;
    return bp.sheets.filter(s => !s.kept && s.kind !== 'none').slice(0, 6).map((sh, i) => {
      const [x, y] = cells[i], sv = B.share(bp, d, sh, at);
      let done = 0;
      const bands = sh.live ? sv.parts.map(p => { const h = (2 * R * p.n) / sv.n, r = `<rect x="${(x - R).toFixed(1)}" y="${(y + R - done - h).toFixed(1)}" width="${2 * R}" height="${h.toFixed(1)}" fill="${p.hue}" data-lug="${p.pid}"/>`; done += h; return r; }).join('') : '';
      return `<g class="bplug${sh.live ? '' : ' drawn'}"><clipPath id="lug-${d.id}-${i}"><path d="${F.hex(x, y, R - 3)}"/></clipPath><path class="mould" d="${F.hex(x, y, R - 3)}"/><g clip-path="url(#lug-${d.id}-${i})">${bands}</g><path class="ki" transform="translate(${(x * 1.3 - 6.6).toFixed(1)} ${(y * 1.3 - 6.6).toFixed(1)}) scale(.55)" d="${KIND[sh.kind][1]}"/></g>`;
    }).join('');
  };
  B.sheets = (d, o) => B.of(d).sheets.filter(s => !(s.until && (o.made >= s.until || o.dropped)) && (!s.kept || (o.strays || {})[s.kept] === 'keep'));
})();
