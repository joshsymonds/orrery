// Round 11, "blueprint": a contract is a set of blueprints under an epic graph. This file draws them; sheets.js
// holds what each one shows. A blueprint is one artifact on a drafting sheet. The design's epics stand on columns:
// today, each landing, what is being built now, the plan in layers, the goal. Each blueprint is a track across
// those columns, with a station wherever an epic changes it, and its line is how far it has got. He chooses a
// column and a sheet shows that moment: what is there today, what each epic has built in its own colour, what
// each epic still to come will add, and what the goal draws that no epic has reached.
// Every artifact is a list of regions with stable keys, because that is what a capture gives the engine: an
// outline, one region to a line. Nothing here is drawn from pixels.
(() => {
  const { A, W, F } = window;
  const B = (window.B = {});
  const SW = 900; // a sheet's own width; it is scaled to the room it is given
  const dag = '<sup class="dag">†</sup>';
  const esc = s => String(s).replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');

  // ---- tinctures. An epic's colour and number within its design are fixed when the contract is accepted, by the
  // plan: start order, never the order the work happens to arrive in. Six pigments, each clear of the stage
  // colours (quicksilver, gold, peach, verdigris), of chalk, which is the goal, and of red, which is outside the
  // contract. From the seventh epic they come round again, stippled. A colour never stands alone: the epic's
  // number is on every tab, node, station and step that wears it.
  B.TINCT = ['#6b9fe6', '#4bb98b', '#a990e6', '#e282ad', '#bcc85c', '#4bbfcd']; // azurite, malachite, tyrian, madder, chartreuse, turquoise: quiet enough to sit on the slate, far enough apart to tell
  B.of = d => W.BP[d.id];
  B.order = d => [...d.parts].sort((a, b) => a.tier - b.tier || (a.i || 0) - (b.i || 0)); // by start order, and within a tier by its settled order: never by where a part stands on the field
  B.tint = (d, pid) => { const i = B.order(d).findIndex(p => p.id === pid); return { hue: B.TINCT[i % 6], dots: i >= 6, n: i + 1 }; };

  // ---- kinds. Three families: a shape to capture, a number to measure, a scenario to run.
  const KIND = {
    web: ['Web page', 'M3 5h18v14H3zM3 9h18'], phone: ['Phone screen', 'M8 3h8v18H8zM11 18h2'], tui: ['Terminal screen', 'M3 5h18v14H3zM6 9l3 3-3 3M12 15h5'],
    cli: ['Command output', 'M4 8l4 4-4 4M11 16h8'], api: ['Request and answer', 'M9 4c-3 0-2 4-2 5s-1 3-3 3c2 0 3 2 3 3s-1 5 2 5M15 4c3 0 2 4 2 5s1 3 3 3c-2 0-3 2-3 3s1 5-2 5'],
    seq: ['Who calls whom', 'M6 3v18M18 3v18M6 8h12M15 5l3 3-3 3M18 16H6M9 13l-3 3 3 3'], fault: ['A fault, step by step', 'M13 3L5 13h6l-1 8 8-10h-6z'],
    config: ['Config', 'M4 7h9M17 7h3M4 17h3M11 17h9M15 5v4M9 15v4'], schema: ['Schema', 'M4 5h16v4H4zM4 9v10h16V9M10 9v10'], code: ['Code shape', 'M9 7l-5 5 5 5M15 7l5 5-5 5'],
    world: ['A world', 'M12 5a7 7 0 1 0 0 14 7 7 0 0 0 0-14M3 15c4 3 14-3 18-6'], talk: ['In conversation', 'M4 5h16v11H10l-5 4v-4H4z'],
    measure: ['A measure', 'M4 20V5M4 20h16M7 16l4-5 3 3 5-7'], scenario: ['A scenario', 'M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z'], none: ['Nothing to show yet', 'M12 17v.5M9.5 9a2.5 2.5 0 1 1 3.6 2.3c-.8.5-1.1 1-1.1 2.2'],
  };
  const kindIc = (k, s = 14) => `<svg class="ic" width="${s}" height="${s}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${KIND[k][1]}"/></svg>`;

  // ---- progress. Time is not one line: epics land when they can, and several are in flight at once. So a moment
  // is not a place on a line but how far each epic has got: { epic: how many of its own captures have happened }.
  // `prog` is the moment he is looking at and `here` the moment the work has really reached. A region says which
  // of an epic's captures first shows its change (1 is that epic's first).
  const capsOf = (bp, pid) => bp.caps.filter(c => c.part === pid);
  const full = (bp, pid) => capsOf(bp, pid).length;
  B.full = (bp, d) => Object.fromEntries(d.parts.map(p => [p.id, full(bp, p.id)]));
  // Where a design's work has reached, read from its epics: a landed epic has every capture of its own; an epic
  // being built has one for each batch that has passed.
  B.hereOf = d => { const bp = B.of(d); return Object.fromEntries(d.parts.map(p => [p.id, p.st === 'gold' || p.st === 'tarnish' ? full(bp, p.id) : p.st === 'quick' ? Math.min(p.batches || 0, full(bp, p.id) - 1) : 0])); };
  const partOf = (d, pid) => d.parts.find(p => p.id === pid);
  const landedOn = (bp, pid) => { const c = capsOf(bp, pid).find(x => x.k === 'land'); return c && c.when ? c.when + (c.inv ? '†' : '') : ''; }; // the day an epic landed, where one is recorded, for a tip
  // What has changed a region at a moment: each epic that changes it, in the plan's order. A change is a plan
  // while the work has not really reached it, and set once its epic has landed. An interface epic's change is a
  // skeleton: it fixes the region's outline and leaves it for a later epic to fill.
  const fills = (bp, d, r, o) => (r.by || []).map((pid, i) => ({ pid, need: [].concat(r.at)[i], ...B.tint(d, pid) })).filter(f => (o.prog[f.pid] || 0) >= f.need)
    .map(f => ({ ...f, plan: (o.here[f.pid] || 0) < f.need, set: (o.here[f.pid] || 0) >= full(bp, f.pid), skel: (bp.iface || []).includes(f.pid) }));
  const stripes = fs => `repeating-linear-gradient(135deg, ${fs.map((f, i) => `${f.hue} ${i * 9}px ${(i + 1) * 9}px`).join(', ')})`;
  // How a region stands at the moment he is looking at. At today, only what is there. After it: what stays, what
  // goes until an epic takes it away, the skeleton an interface epic fixed, what an epic has built (a wash, then
  // solid once it has landed), what an epic still to come will add (its colour, hatched), and what the goal draws
  // that nothing has reached (chalk).
  function stand(bp, d, r, o) {
    if (r.wont) return o.today ? null : { cls: `wont${r.unck ? ' unck' : ''}` };
    if (r.varies) return { cls: 'varies' };
    if (r.same) return { cls: 'same' };
    const fs = fills(bp, d, r, o), real = fs.filter(f => !f.skel), dim = !o.only || (r.by || []).includes(o.only) ? '' : ' dim';
    if (r.gone) return fs.length ? null : { cls: `was${o.today ? '' : ' goes'}${dim}`, tag: o.today ? '' : r.gone };
    if (o.today) return null;
    if (!fs.length) return { cls: `todo${dim}${r.drawn ? ' drawn' : ''}` };
    const last = real[real.length - 1] || fs[fs.length - 1];
    return { cls: `${last.plan ? 'plan' : last.skel ? 'skel' : `done${real.every(f => f.set || f.plan) ? ' set' : ''}`}${real.length > 1 ? ' two' : ''}${dim}${last.dots ? ' stip' : ''}`, fs,
      by: ` data-by="${fs.map(f => f.pid).join(' ')}" data-n="${fs.map(f => `${f.pid}:${f.need}`).join(' ')}"`, style: `--t:${last.hue};${real.length > 1 ? `--tt:${stripes(real)};` : ''}`,
      tip: fs.map(f => `${f.n}. ${partOf(d, f.pid).nm}: ${f.plan ? 'to come' : f.skel ? 'fixed its outline' : f.set ? landedOn(bp, f.pid) || 'built' : 'built so far, in a batch'}`).join(' · ') };
  }
  // The tab a changed region wears: each epic's number, on its colour; outlined while that epic's change is a plan.
  const tab = st => (st.fs ? `<span class="tabs">${st.fs.map(f => `<s class="${f.plan ? 'p' : ''}" style="--t:${f.hue}">${f.n}</s>`).join('')}</span>` : '');
  const ctabs = (fs, at) => (fs ? fs.map((f, i) => `<g class="ctab${f.plan ? ' p' : ''}" transform="${at(i)}" style="--t:${f.hue}"><rect x="-6.5" y="-6.5" width="13" height="13" rx="2"/><text y="3.6">${f.n}</text></g>`).join('') : '');

  // ---- the pieces an artifact is drawn from. They take their colour from the region they stand in, so the same
  // drawing reads as today's thing, a goal or a built thing.
  B.h = {
    lab: t => `<i class="l">${t}</i>`, val: t => `<b>${t}</b>`, bar: p => `<u class="m"><s style="width:${p}%"></s></u>`,
    blk: n => `<u class="k">${Array.from({ length: 10 }, (_, i) => `<s${i < n ? ' class="on"' : ''}></s>`).join('')}</u>`,
    dot: () => '<s class="d"></s>', btn: t => `<span class="bt">${t}</span>`, line: w => `<s class="tl" style="width:${w}%"></s>`,
  };

  // ---- pins. A criterion is a numbered balloon on the thing it is about. The few that matter most are large and
  // lead the title block under the sheet. A pin turns when a judge has ruled on it: holds, fails, or could not
  // tell. A judge has ruled only on what is built, so a pin shows no verdict later than where the work has reached.
  const verdict = (pin, n) => { let v = ''; for (const [i, w] of pin.v || []) if (i <= n) v = w; return v; };
  // What is written beside a pin. Its mark already says whether it holds, failed or could not be told, so the
  // words say only the rest, in two parts. `own` is what is this pin's alone: that it failed before it held, or
  // where it failed. `when` is since which capture it has held, when it will be judged, or what stops it being
  // judged; pins of one epic often share that, and the title block then says it once for all of them. A capture
  // is named by its epic's number and which of that epic's batches it was, or its landing.
  const NTH = ['first', 'second', 'third', 'fourth'];
  const capSay = (bp, d, pin, i, bare) => {
    const c = capsOf(bp, pin.part)[i - 1], t = B.tint(d, pin.part), who = bare ? '' : `<i class="tnum" style="--t:${t.hue}">${t.n}</i>`, day = c.when ? `, ${c.when}${c.inv ? dag : ''}` : '';
    return c.k === 'land' ? `${bare ? 'its landing' : `${who} landed`}${day}` : `${bare ? 'its' : `${who}’s`} ${NTH[capsOf(bp, pin.part).slice(0, i).filter(x => x.k !== 'land').length - 1] || 'next'} batch${day}`;
  };
  const judged = (bp, d, sh, pin, o) => {
    const part = partOf(d, pin.part), t = B.tint(d, pin.part), by = `<i class="tnum p" style="--t:${t.hue}">${t.n}</i> ${W.SHORT[part.id] || part.nm}`, got = o.here[pin.part] || 0, reach = Math.min(o.prog[pin.part] || 0, got);
    const at = pin.vs.filter(([i]) => i <= reach).pop(), failed = pin.vs.find(([i, w]) => i <= reach && w === 'fails'), later = pin.vs.find(([i]) => i > reach && i <= got);
    if (at && at[1] === 'holds') return { own: failed ? `failed at ${capSay(bp, d, pin, failed[0], true).split(',')[0]}` : '', when: `since ${capSay(bp, d, pin, at[0])}` };
    if (at) return { own: `${at[1] === 'fails' ? 'failed' : 'the judge couldn’t tell'} at ${capSay(bp, d, pin, at[0])}`, when: got < full(bp, pin.part) ? `judged at the next batch of ${by}` : '' };
    if (!sh.live) return { own: '', when: `can’t be judged: nothing captures this ${KIND[sh.kind][0].toLowerCase()} yet` };
    if (later) return { own: '', when: `first judged at ${capSay(bp, d, pin, later[0])}` };
    return { own: '', when: got >= full(bp, pin.part) ? (pin.seen ? '' : 'no judge has ruled') : got > 0 || part.st === 'quick' ? `judged at the next batch of ${by}` : `judged when ${by} lands` };
  };
  const plain = t => t.replace(/<i class="tnum[^>]*>(\d+)<\/i>/g, 'epic $1').replace(/<[^>]*>/g, ''); // for a tip, which holds no marks
  const VMARK = { holds: '<path d="M-4 0l3 3 5-6"/>', fails: '<path d="M-3.5 -3.5l7 7M3.5 -3.5l-7 7"/>', unsure: '<path d="M-2.4 -2.2a2.5 2.5 0 1 1 3.6 2.2c-.8.5-1.2.9-1.2 1.8M0 4.6v.2"/>' };
  const inOrder = pins => { const read = [...pins].sort((a, b) => Math.round(a.at[1] / 36) - Math.round(b.at[1] / 36) || a.at[0] - b.at[0]); return pins.map(p => ({ ...p, no: read.indexOf(p) + 1 })); };
  const pinsFor = (bp, sh, o) => (o.today ? [] : inOrder(bp.pins.filter(p => p.sheet === sh.id && (p.rev || 1) <= o.rev && !(p.until && o.rev >= p.until) && !(p.offer && o.dropped)).map(p => { const v = verdict(p, Math.min(o.prog[p.part] || 0, o.here[p.part] || 0)), moved = p.moved && o.rev >= p.moved; return { ...p, v, vs: p.v || [], moved, cls: `${p.big ? ' maj' : ''}${v ? ' v-' + v : ''}${o.pin === p.n ? ' on' : ''}${!o.only || p.part === o.only ? '' : ' dim'}` }; })));
  // The number a pin wears on its sheet, for what is said about it elsewhere.
  B.pinNo = (d, n, rev) => { const bp = B.of(d), pin = bp.pins.find(p => p.n === n); return pinsFor(bp, { id: pin.sheet }, { prog: {}, here: {}, rev }).find(p => p.n === n).no; };
  const balloon = p => `<b>${p.no}</b>${p.v ? `<svg viewBox="-8 -8 16 16">${VMARK[p.v]}</svg>` : ''}`;
  // A pin stands on its region at any scale, and never past the sheet's right edge, where the pane would cut it.
  // On a sheet drawn small every pin is the small size, so it does not cover the words beside it; the title block
  // under the sheet still says which are the large ones.
  const pinsOn = (bp, d, sh, o) => `<div class="pins${o.z < 0.8 ? ' sm' : ''}">${pinsFor(bp, sh, o).map(p => `<button class="pin${p.cls}" data-do="bppin:${p.n}" data-pin="${p.n}" style="left:${Math.min(p.at[0] * o.z, widthOf(sh) * o.z - 20).toFixed(1)}px;top:${(p.at[1] * o.z).toFixed(1)}px" title="${esc([p.say, ...Object.values(judged(bp, d, sh, p, o)).map(plain), `${p.req} of ${partOf(d, p.part).nm}`].filter(Boolean).join(' · '))}">${balloon(p)}</button>`).join('')}</div>`;
  // Every region of a sheet, whatever it is drawn from: its options, with its key.
  const rows = (sh, rev) => (sh.regions ? sh.regions(rev).map(r => r[6]) : sh.lines ? sh.lines(rev).map(r => r[2]) : sh.calls ? sh.calls(rev).map(r => r[4]) : sh.beats ? sh.beats(rev).map(r => r[5]) : sh.shapes ? sh.shapes(rev).map(r => r[4]) : sh.says ? sh.says(rev).map(r => r[3]) : sh.m ? sh.m.steps.map(s => ({ by: [s.part], at: s.at })) : sh.s ? sh.s.paths.map(p => p[4]) : []).filter(Boolean);
  const keyed = sh => rows(sh, 9).filter(r => r.by && !r.wont);
  // The title block: each pin's words, the large ones first. Drawn small, a sheet's own words are too small to
  // read, so what won't be built is said here too.
  function block(bp, d, sh, o) {
    const pins = pinsFor(bp, sh, o).sort((a, b) => a.no - b.no), small = o.z < 0.8 && !o.today;
    const wont = small ? rows(sh, o.rev).filter(r => r.wont) : [];
    // a region two epics have changed: both by title, in the order they did, under the stripes the region wears
    const twos = o.today ? [] : keyed(sh).map(r => ({ r, fs: fills(bp, d, r, o).filter(f => !f.plan && !f.skel) })).filter(x => x.fs.length > 1);
    const two = twos.map(({ r, fs }) => `<div class="pnote twon"><i class="sw" style="--tt:${stripes(fs)}"></i><span><strong>Changed in turn</strong><em>${fs.map(f => partOf(d, f.pid).nm).join(', then ')}.${r.merged ? ' The release merged them.' : ''}</em></span></div>`).join('');
    // what two or more pins share about when they were judged is said once, over them, with their numbers
    const says = new Map(pins.map(p => [p, judged(bp, d, sh, p, o)])), same = w => pins.filter(p => says.get(p).when === w), shared = [...new Set(pins.map(p => says.get(p).when))].filter(w => w && same(w).length > 1);
    const once = shared.map(w => `<div class="pwhen${same(w).every(p => p.cls.includes(' dim')) ? ' dim' : ''}"><b>${same(w).length === pins.length ? (pins.length === 2 ? 'Both' : 'All') : `Pins ${same(w).map(p => p.no).join(', ')}`}</b>${w}</div>`).join('');
    const line = p => [says.get(p).own, shared.includes(says.get(p).when) ? '' : says.get(p).when, p.seen && p.big ? p.seen : ''].filter(Boolean).join(' · ');
    return pins.length || wont.length || two ? `<div class="pnotes">${once}${pins.map(p => `<div class="pnote${p.cls}" data-do="bppin:${p.n}"><span class="pin${p.cls}">${balloon(p)}</span><span><strong>${p.say}</strong>${p.moved || line(p) ? `<em>${p.moved ? '<i class="pmv">moved</i>' : ''}${line(p)}</em>` : ''}</span></div>`).join('')}${wont.map(r => `<div class="pnote wontn${r.unck ? ' unck' : ''}"><i class="sw"></i><span><strong>Won’t be built</strong><em>${r.wont}<i>${r.check}</i></em></span></div>`).join('')}${two}</div>` : '';
  }
  const wontSay = r => `<span class="wl"><b>Won’t be built</b>${r.wont}<i>${r.check}</i></span>`;

  // ---- a shape drawn from boxes: a web page, a phone screen. Each region is a box at its place.
  function boxes(bp, d, sh, o) {
    return sh.regions(o.rev).map(([k, x, y, w, h, html, r = {}]) => {
      const st = stand(bp, d, r, o);
      if (!st) return '';
      const words = r.wont ? wontSay(r) : st.tag ? `<em class="tag">${st.tag}</em>` : r.varies ? '<em class="tag">varies between captures</em>' : '';
      return `<div class="rg ${st.cls}" data-k="${k}"${st.by || ''} style="left:${x}px;top:${y}px;width:${w}px;height:${h}px;${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><div class="in">${html}</div>${words}${tab(st)}</div>`;
    }).join('') + (sh.frame ? `<div class="frame" style="left:${sh.frame[0]}px;top:${sh.frame[1]}px;width:${sh.frame[2]}px;height:${sh.frame[3]}px"></div>` : '');
  }

  // ---- a shape drawn from lines: command output, a request and its answer, a config file, a schema, a code
  // shape, a terminal screen. Each line is a region. A line that goes is struck; a line that comes is the goal.
  function lines(bp, d, sh, o) {
    const out = sh.lines(o.rev).map(([k, text, r = {}]) => {
      if (r.head) return `<div class="ln head"><code>${text}</code></div>`;
      const st = stand(bp, d, r, o);
      if (!st) return '<div class="ln"></div>';
      const sign = r.wont ? '×' : r.gone ? '−' : r.same || r.varies ? '' : '+';
      const words = r.wont ? wontSay(r) : st.tag ? `<em class="tag">${st.tag}</em>` : r.varies ? '<em class="tag">varies between captures</em>' : r.note && !o.today ? `<em class="tag n">${r.note}</em>` : '';
      return `<div class="ln rg ${st.cls}" data-k="${k}"${st.by || ''} style="${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><i class="lsg">${sign}</i><code>${text}</code>${words}${tab(st)}</div>`;
    }).join('');
    return `<div class="tx" style="left:20px;top:14px;width:${sh.tw}px">${out}</div>`;
  }

  // ---- in conversation: what he says and what answers, turn by turn. Each turn is a region, so an answer that is
  // the goal is chalk until the part that teaches it has landed.
  function talk(bp, d, sh, o) {
    const out = sh.says(o.rev).map(([k, who, text, r = {}]) => {
      const st = stand(bp, d, r, o);
      if (!st) return '';
      return `<div class="say rg ${st.cls} w-${who === sh.me ? 'me' : who === 'reads' ? 'tool' : 'it'}" data-k="${k}"${st.by || ''} style="${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><i class="who">${who}</i><p>${text}</p>${r.wont ? wontSay(r) : ''}${tab(st)}</div>`;
    }).join('');
    return `<div class="tx tconv" style="left:20px;top:14px;width:${sh.tw}px">${out}</div>`;
  }

  // ---- who calls whom. Lanes, and calls in order; each call is a region.
  function calls(bp, d, sh, o) {
    const lx = i => 110 + i * ((SW - 220) / (sh.lanes.length - 1)), top = 46, step = sh.step;
    const lanes = sh.lanes.map((l, i) => `<g class="lane"><path d="M${lx(i)} ${top}V${sh.h - 14}"/><rect x="${lx(i) - 76}" y="12" width="152" height="26" rx="5"/><text x="${lx(i)}" y="29">${l}</text></g>`).join('');
    let row = 0;
    const arrows = sh.calls(o.rev).map(([k, a, b, text, r = {}]) => {
      const st = stand(bp, d, r, o), y = top + 26 + row++ * step + (r.wont ? 10 : 0);
      if (!st) return '';
      const x0 = lx(a), x1 = lx(b), dir = x1 > x0 ? 1 : -1, mid = (x0 + x1) / 2, end = x1 - dir * 6;
      const label = r.wont ? `Won’t be built: ${r.wont}` : text + (st.tag ? ` · ${st.tag}` : '');
      return `<g class="call rg ${st.cls}" data-k="${k}"${st.by || ''} style="${st.style || ''}">${st.tip ? `<title>${esc(st.tip)}</title>` : ''}${r.wont ? `<rect class="hatch" x="${Math.min(x0, x1) + 8}" y="${y - 9}" width="${Math.abs(x1 - x0) - 16}" height="18" rx="3"/>` : ''}
        <path class="shaft" d="M${x0 + dir * 4} ${y}H${end}"/><path class="ah" d="M${x1 - dir * 14} ${y - 6}L${x1 - dir * 4} ${y}L${x1 - dir * 14} ${y + 6}"/><circle cx="${x0}" cy="${y}" r="3.2"/>
        <text x="${mid}" y="${y - (r.wont ? 14 : 8)}">${label}</text>${r.wont ? `<text class="ck" x="${mid}" y="${y + 23}">${r.check}</text>` : ''}${ctabs(st.fs, i => `translate(${x0 - dir * (13 + i * 15)} ${y})`)}</g>`;
    }).join('');
    return `<svg class="seq" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}"><defs><pattern id="bphatch" patternUnits="userSpaceOnUse" width="11" height="11" patternTransform="rotate(45)"><rect width="5" height="11" fill="rgba(255,90,90,.42)"/></pattern></defs>${lanes}${arrows}</svg>`;
  }

  // ---- a fault, step by step. The fault has the first lane; time runs across in steps, not seconds. Each beat is
  // a region.
  function beats(bp, d, sh, o) {
    const x0 = 150, cw = (SW - x0 - 20) / sh.cols, lh = 44, top = 14;
    const heads = sh.lanes.map((l, i) => `<div class="blane${i ? '' : ' flt'}" style="top:${top + i * lh}px;height:${lh - 6}px"><b>${l}</b></div>`).join('');
    const cells = sh.beats(o.rev).map(([k, lane, col, span, text, r = {}]) => {
      const st = stand(bp, d, r, o);
      if (!st) return '';
      return `<div class="rg beat ${st.cls}${lane ? '' : ' flt'}" data-k="${k}"${st.by || ''} style="left:${x0 + col * cw + 3}px;top:${top + lane * lh}px;width:${span * cw - 6}px;height:${lh - 6}px;${st.style || ''}"${st.tip ? ` title="${esc(st.tip)}"` : ''}><div class="in">${text}</div>${st.tag ? `<em class="tag">${st.tag}</em>` : ''}${tab(st)}</div>`;
    }).join('');
    return heads + cells;
  }

  // ---- a world, or any figure: shapes at their places, each a region. What is there today is drawn once, under
  // them. A shape is an outline until a part has made it; then it is filled in that part's colour.
  function world(bp, d, sh, o) {
    const shapes = sh.shapes(o.rev, o.draft).map(([k, inner, [lx, ly, anchor], label, r = {}]) => {
      const st = stand(bp, d, r, o);
      if (!st) return '';
      const [name, sub] = r.wont ? ['Won’t be built', r.wont] : label;
      return `<g class="wsh rg ${st.cls}" data-k="${k}"${st.by || ''} style="${st.style || ''}">${st.tip ? `<title>${esc(st.tip)}</title>` : ''}<g class="wdraw">${inner}</g><text class="wn" x="${lx}" y="${ly}" text-anchor="${anchor}">${name}</text><text class="ws" x="${lx}" y="${ly + 14}" text-anchor="${anchor}">${sub}${st.tag ? ` · ${st.tag}` : ''}</text>${r.wont ? `<text class="ck" x="${lx}" y="${ly + 28}" text-anchor="${anchor}">${r.check}</text>` : ''}${ctabs(st.fs, i => `translate(${lx + (anchor === 'end' ? 12 + i * 15 : -12 - i * 15 - (anchor === 'middle' ? name.length * 3.6 : 0))} ${ly - 4})`)}</g>`;
    }).join('');
    return `<svg class="wld" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}"><defs><pattern id="bpwhatch" patternUnits="userSpaceOnUse" width="9" height="9" patternTransform="rotate(45)"><rect width="4" height="9" fill="rgba(255,90,90,.5)"/></pattern></defs><g class="wtoday">${sh.today}</g>${shapes}</svg>`;
  }

  // ---- a measure. One axis. Today's spread on the fixed scene is at the left; the goal is a band on the same
  // axis; each part is one step toward it, measured at its tip, with the spread of its repeated runs. A step
  // smaller than the spread is within noise and is credited to no one; a step away from the band is tarnished. A
  // part still to come is an outline in its colour that reaches the band. `lower` says less is better.
  function measure(bp, d, sh, o) {
    const M = sh.m, y = v => 252 - ((v - M.lo) / (M.hi - M.lo)) * 214, x0 = 70, colW = 118, cx = i => 262 + i * colW, x1 = SW - 20, edge = M.lower ? M.band[1] : M.band[0];
    const ticks = Array.from({ length: (M.hi - M.lo) / M.tick + 1 }, (_, i) => M.lo + i * M.tick).map(v => `<g class="tick"><path d="M${x0} ${y(v)}H${x1}"/><text x="${x0 - 8}" y="${y(v) + 4}">${v}</text></g>`).join('');
    const hist = M.hist.map(([v, n]) => `<rect class="hb" x="${x0 + 6}" y="${y(v + M.bin / 2)}" width="${n * 6}" height="${y(v - M.bin / 2) - y(v + M.bin / 2) - 1}"/>`).join('');
    const band = !o.today ? `<g class="band"><rect x="${x0}" y="${y(M.band[1])}" width="${x1 - x0}" height="${y(M.band[0]) - y(M.band[1])}"/><text x="${x0 + 10}" y="${y(M.band[1]) + 18}">${M.bandSay}</text></g>` : '';
    const base = `<g class="mbase"><path d="M${x0} ${y(M.base)}H${x1}"/>${hist}<text x="${x1 - 8}" y="${y(M.base) + (M.lower ? -7 : 17)}">today: ${M.base} ${M.unit}${M.baseSay ? ' · ' + M.baseSay : ''}</text></g>`;
    let v = M.base, col = 0, out = '', ahead = false;
    for (const s of M.steps) {
      const f = fills(bp, d, { by: [s.part], at: s.at }, o)[0], x = cx(col++), part = partOf(d, s.part), words = part.nm.split(' '), half = Math.ceil(words.length / 2), n = B.tint(d, s.part);
      const name = `<g class="ctab" transform="translate(${x} 262)" style="--t:${n.hue}"><rect x="-6.5" y="-6.5" width="13" height="13" rx="2"/><text y="3.6">${n.n}</text></g><text class="sn" x="${x}" y="282">${words.slice(0, half).join(' ')}</text><text class="sn" x="${x}" y="296">${words.slice(half).join(' ')}</text>`;
      const cls = `${!o.only || s.part === o.only ? '' : ' dim'}`;
      if (o.today) continue;
      // not reached at this moment, or reached only by a part still to come: an outline as far as the band
      if (!f || f.plan) { ahead = ahead || !!f; out += `<g class="step ${f ? 'plan' : 'todo'}${cls}"${f ? ` data-by="${f.pid}" data-n="${f.pid}:${f.need}"` : ''} style="--t:${n.hue}"><rect x="${x - 30}" y="${Math.min(y(v), y(edge))}" width="60" height="${Math.max(2, Math.abs(y(v) - y(edge)))}"/>${name}<text class="sv" x="${x}" y="${Math.min(y(v), y(edge)) - 8}">${f ? 'still to come' : 'not measured yet'}</text></g>`; continue; }
      const to = v + s.d, noise = Math.abs(s.d) < s.spread, back = !noise && (M.lower ? s.d > 0 : s.d < 0), top = Math.min(y(v), y(to)), hgt = Math.max(2, Math.abs(y(v) - y(to)));
      out += `<g class="step ${noise ? 'noise' : back ? 'back' : 'gain'}${f.set ? ' set' : ''}${cls}" data-by="${f.pid}" data-n="${f.pid}:${f.need}" style="--t:${f.hue}"><title>${esc(part.nm)}</title><path class="join" d="M${x - colW + 30} ${y(v)}H${x - 30}"/><rect x="${x - 30}" y="${top}" width="60" height="${hgt}"/>${back ? `<rect class="tarn" x="${x - 30}" y="${top}" width="60" height="${hgt}"/>` : ''}
        <path class="whisk" d="M${x} ${y(to + s.spread)}V${y(to - s.spread)}M${x - 7} ${y(to + s.spread)}h14M${x - 7} ${y(to - s.spread)}h14"/>${name}
        <text class="sv" x="${x}" y="${Math.min(top, y(to + s.spread)) - 7}">${noise ? 'within noise' : (s.d > 0 ? '+' : '−') + Math.abs(s.d).toFixed(M.dp)}${s.inv ? '†' : ''}</text>${noise ? `<text class="sb" x="${x}" y="${y(to + s.spread) - 22}">credited to no one</text>` : back ? `<text class="sb" x="${x}" y="${Math.min(top, y(to + s.spread)) - 22}">a step back</text>` : ''}</g>`;
      if (!noise) v = to;
    }
    const reached = !o.today && v !== M.base ? `<g class="mnow"><path d="M${cx(col) - 80} ${y(v)}H${x1}"/><text x="${x1 - 8}" y="${y(v) + (M.lower ? 17 : -7)}">${ahead ? 'so far' : 'at this moment'}: ${v.toFixed(M.dp)} ${M.unit}</text></g>` : '';
    return `<svg class="meas" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}"><defs><pattern id="bptarn" patternUnits="userSpaceOnUse" width="7" height="7" patternTransform="rotate(45)"><rect width="3" height="7" fill="#0b0d10"/></pattern></defs>${ticks}${band}${base}${out}${reached}</svg>`;
  }

  // ---- a scenario. A small map of what talks to what, with the lines of trust drawn. Today is every path that
  // gets through, each one a probe that succeeds at the base. The goal is a barrier across each. A path is sealed,
  // in a part's colour, when that part's tip makes its probe fail; a part still to come shows its barrier hatched.
  // A threat with no probe is unchecked.
  function scenario(bp, d, sh, o) {
    const S = sh.s, more = o.rev > 1 && !o.dropped, paths = S.paths.filter(p => !p[4].rev || more), says = {};
    const zones = S.zones.map(([x, y, w, h, t]) => `<g class="zone"><rect x="${x}" y="${y}" width="${w}" height="${h}" rx="10"/><text x="${x + 12}" y="${y + 18}">${t}</text></g>`).join('');
    const ways = paths.map(([k, pts, bar, node, r]) => {
      const unck = !r.by, f = unck ? null : fills(bp, d, { by: r.by, at: r.at }, o)[0], plan = f && f.plan, dim = !o.only || (r.by || []).includes(o.only) ? '' : ' dim', [bx, by, rot] = bar;
      const cls = unck ? 'unck' : f ? (plan ? 'open plan' : `sealed${f.set ? ' set' : ''}`) : o.today ? 'open' : 'open todo';
      says[node] = { cls: `${cls}${dim}`, hue: f && f.hue, text: unck ? 'unchecked: nothing probes it' : plan ? 'still open: to be sealed' : f ? `sealed${f.set ? '' : ' at its tip'}: the probe fails` : r.open, by: f && `${f.n}. ${partOf(d, f.pid).nm}`, attrs: f ? ` data-by="${f.pid}" data-n="${f.pid}:${f.need}"` : '' };
      return `<g class="path ${cls}${dim}" data-k="${k}"${says[node].attrs} style="${f ? `--t:${f.hue}` : ''}"><title>${esc(r.probe || 'no probe')}</title><path class="way" d="M${pts.map(p => p.join(' ')).join('L')}"/><circle class="from" cx="${pts[0][0]}" cy="${pts[0][1]}" r="4"/>
        ${o.today || unck ? '' : `<g class="bar" transform="translate(${bx} ${by}) rotate(${rot})"><rect x="-5" y="-16" width="10" height="32" rx="2"/></g>`}</g>`;
    }).join('');
    const nodes = S.nodes.filter(n => !n[6] || more).map(([id, x, y, w, h, t]) => { const st = says[id]; return `<g class="node${st ? ' ' + st.cls : ''}"${st ? st.attrs : ''}${st && st.hue ? ` style="--t:${st.hue}"` : ''}><rect x="${x}" y="${y}" width="${w}" height="${h}" rx="6"/><text x="${x + w / 2}" y="${y + (st ? 19 : h / 2 + 4)}">${t}</text>${st ? `<text class="sub" x="${x + w / 2}" y="${y + 34}">${st.text}</text>${st.by ? `<text class="who" x="${x + w / 2}" y="${y + 48}">${st.by}</text>` : ''}` : ''}</g>`; }).join('');
    return `<svg class="scen" viewBox="0 0 ${SW} ${sh.h}" width="${SW}" height="${sh.h}"><defs><pattern id="bpplan" patternUnits="userSpaceOnUse" width="6" height="6" patternTransform="rotate(45)"><rect width="3" height="6" fill="currentColor"/></pattern></defs>${zones}${ways}${nodes}</svg>`;
  }

  // ---- a goal with nothing to show it is done. It cannot be accepted. The conversation asks what would show it,
  // and offers what it can capture, measure or run.
  const none = sh => `<div class="nob"><div class="q"><span class="lbl">Nothing shows this is done</span><b>“${sh.goal}”${dag}</b><p>${sh.ask}</p></div><div class="offers">${sh.offers.map(([k, t, s], i) => `<button data-do="bpoffer:${i}">${kindIc(k, 18)}<span><b>${t}</b><em>${s}</em></span></button>`).join('')}</div></div>`;

  const DRAW = { web: boxes, phone: boxes, tui: lines, cli: lines, api: lines, config: lines, schema: lines, code: lines, talk, seq: calls, fault: beats, world, measure, scenario };

  // ---- one sheet at one moment, drawn at its own width and scaled to its room. o: { z scale, prog (the moment),
  // here (where the work really is), today (it is the column before any epic), rev, pin, only, thumb (small: words
  // become bars), crop (a station's close-up: app.js moves it onto the change), whole (a thumbnail of all of it),
  // draft (its first draft, for the check) }. A sheet nothing captures is never built: every change on it is a plan.
  const widthOf = sh => (sh.tw ? sh.tw + 40 : SW);
  B.sheet = (bp, d, sh, o) => {
    const real = { ...o, here: sh.live ? o.here : {} }, draw = sh.kind === 'none' ? none(sh) : DRAW[sh.kind](bp, d, sh, real);
    return `<div class="bpv k-${sh.kind}${o.thumb ? ' thumb' : ''}${o.crop ? ' crop' : ''}" style="width:${Math.round(widthOf(sh) * o.z)}px;height:${Math.round((o.thumb && !o.whole ? Math.min(sh.h, 250) : sh.h) * o.z)}px"><div class="bpa" style="width:${widthOf(sh)}px;height:${sh.h}px;transform:scale(${o.z.toFixed(4)})">${draw}</div>${o.thumb || o.crop || sh.kind === 'none' ? '' : pinsOn(bp, d, sh, real)}</div>`;
  };

  // ---- the columns of a design: its one time axis, shared by the epic graph and every blueprint's track.
  //   today   what is there now
  //   past    one column for each landing, in the order they landed, whatever the plan's order was
  //   now     one column holding every epic in flight
  //   next    the plan, in layers: epics that can start, then those that wait on them
  //   goal    everything the sheets draw
  // A column's `prog` is the moment it stands for. A design with no blueprints still has its columns.
  B.columns = d => {
    const bp = B.of(d), parts = B.order(d), here = bp ? B.hereOf(d) : {}, by = id => parts.find(p => p.id === id), done = p => p.st === 'gold' || p.st === 'tarnish';
    const when = p => (bp ? bp.caps.findIndex(c => c.part === p.id && c.k === 'land') : +(p.tag || '').split('.').pop() || 0);
    const landed = parts.filter(done).sort((a, b) => when(a) - when(b)), flying = parts.filter(p => p.st === 'quick' || p.st === 'wait'), rest = parts.filter(p => !done(p) && !flying.includes(p));
    const open = p => (p.after || []).map(by).filter(q => q && !done(q)); // what it still waits on
    const depth = p => (open(p).length ? 1 + Math.max(...open(p).map(q => (flying.includes(q) ? 0 : depth(q)))) : 0);
    const all = ps => (bp ? Object.fromEntries(ps.map(p => [p.id, full(bp, p.id)])) : {});
    const cols = [{ k: 'today', key: 'today', parts: [], prog: {} }];
    let prog = {};
    const landing = p => (bp && bp.caps.find(c => c.part === p.id && c.k === 'land')) || p; // when it landed: its capture's date, or the epic's own
    for (const p of landed) cols.push({ k: 'past', key: 'p:' + p.id, parts: [p], when: landing(p).when, inv: landing(p).inv, prog: (prog = { ...prog, ...all([p]) }) });
    // in flight: what each has built so far is real; the rest of its share is its plan
    if (flying.length) cols.push({ k: 'now', key: 'now', parts: flying, prog: (prog = { ...here, ...all(flying) }) });
    for (const k of [...new Set(rest.map(depth))].sort((a, b) => a - b)) { const ps = rest.filter(p => depth(p) === k); cols.push({ k: 'next', key: 'f:' + k, depth: k, parts: ps, prog: (prog = { ...prog, ...all(ps) }) }); }
    cols.push({ k: 'goal', key: 'goal', parts: [], prog: all(parts) });
    return Object.assign(cols, { here, hereKey: flying.length ? 'now' : landed.length ? 'p:' + landed[landed.length - 1].id : 'today', open, done, flying });
  };
  // The column shown: the one he chose. With none chosen, in an epic's own pane it is that epic's column; in a
  // design's it is where the work is, and a design nothing has been built of stands at its goal.
  B.colOf = (cols, at, only) => cols.find(c => c.key === at) || cols.find(c => c.parts.some(p => p.id === only)) || cols.find(c => c.key === (cols.hereKey === 'today' ? 'goal' : cols.hereKey));
  // ---- what is shown of the columns. Today and the goal are the two ends: they are always shown, held at the
  // left and the right of the slate, and the epics' columns are the road between them. Where the road fits the
  // pane, all of it is shown whole. Where it does not, it is compressed by distance from now, and only as far as
  // it must be: first, an epic away from now is its number and a short title; then groups fold, the farthest from
  // now first: the landings of one week into one group, and the plan's layers after the next one into one group.
  // The column he chose stands out of its group, with the rest of the group folded on either side of it. A group
  // opens when he presses it and stays open until he folds it. What still does not fit is a longer window: the
  // road scrolls between its two ends. With an epic opened (o.only), its column is the wide one and every other
  // epic is short. view.opened gives, for each shown column of a group he opened, that group's key.
  // The least widths, in px. What is shown is decided on these, so more room means more columns before anything
  // folds. The slate is one design at any width: a narrow pane (beside the field, or beside a conversation) keeps
  // the two ends at their least; a wide one (most of a window) shows a node whole only where its line has room to
  // run two or three lines, and gives what room is left over first to the two ends, as far as a share of the
  // width, then to the columns, the chosen one most. The first column, the tracks' names, is also where the
  // design's title card stands, so it is as wide as that card needs.
  const SIZE = {
    side: { LW: 130, TODAY: 118, GOAL: 160, WIDE: 190, OPEN: 400, COL: 100, NEAR: 100, SMALL: 84, GROUP: 104, ENDS: [0, 0], LEAD: 3 }, // a track's name; the two ends; the chosen column; an opened epic's; a whole node; now and the next layer, among short ones; a short node; a group; how far the ends may grow, as shares of the width; the chosen column's share of spare room
    wide: { LW: 170, TODAY: 118, GOAL: 160, WIDE: 190, OPEN: 520, COL: 150, NEAR: 110, SMALL: 84, GROUP: 104, ENDS: [0.09, 0.135], LEAD: 3 },
  };
  const sizeOf = o => (o.w >= 1180 ? 'wide' : 'side'), DOCK = { side: 204, wide: 216 }; // DOCK: the names' column where the title block is docked in its head, with its picture of the field
  const zOf = o => ({ ...SIZE[sizeOf(o)], ...(o.dock ? { LW: DOCK[sizeOf(o)] } : {}) });
  const GAP = 4, EDGE = 2; // between columns; the slate's own edge
  const week = c => (c.when ? Math.floor((Date.parse(`${c.when} 2026 UTC`) / 864e5 + 3) / 7) : 0); // Monday to Sunday; the wireframe's dates are all in 2026
  const holds = (c, only) => !!only && c.parts.some(p => p.id === only);
  const room = (view, at, c, only) => (z => (c.k === 'group' ? z.GROUP : c.k === 'today' ? (c === at ? z.WIDE : z.TODAY) : c.k === 'goal' ? (c === at ? z.WIDE + 30 : z.GOAL) : holds(c, only) ? z.OPEN : c === at ? z.WIDE : !view.many ? z.COL : !only && (c.k === 'now' || c === view.near) ? z.NEAR : z.SMALL))(view.z);
  const needs = (view, at, only) => view.z.LW + view.reduce((n, c) => n + GAP + room(view, at, c, only), 0) + EDGE; // the least width a view can be drawn in
  B.view = (cols, o) => {
    const at = B.colOf(cols, o.at, o.only), open = o.unfold || [], past = cols.filter(c => c.k === 'past'), next = cols.filter(c => c.k === 'next'), opened = new Map();
    const as = (view, many) => Object.assign(view, { many, opened, near: next[0], z: zOf(o), w: o.w }), fits = view => needs(view, at, o.only) <= o.w;
    if (!o.only && fits(as(cols.slice(), false))) return as(cols.slice(), false);
    const whole = [...new Set(past.map(week))].map(w => past.filter(c => week(c) === w)).map(of => ({ key: 'g:' + of[0].parts[0].id, kind: 'past', of })).concat(next.length > 2 ? [{ key: 'g:next', kind: 'next', of: next.slice(1) }] : []);
    const groups = whole.flatMap(g => {
      if (open.includes(g.key)) { for (const c of g.of) opened.set(c, g.key); return []; }
      const i = g.of.indexOf(at);
      return (i < 0 ? [g.of] : [g.of.slice(0, i), g.of.slice(i + 1)]).filter(of => of.length > 1).map(of => ({ k: 'group', key: g.key, kind: g.kind, parts: of.flatMap(c => c.parts), of }));
    });
    const now = cols.findIndex(c => c.key === cols.hereKey), far = g => Math.min(...g.of.map(c => Math.abs(cols.indexOf(c) - now)));
    const shown = () => as(cols.flatMap(c => { const g = groups.find(x => x.fold && x.of.includes(c)); return !g ? [c] : g.of[0] === c ? [g] : []; }), true);
    for (const g of [...groups].sort((a, b) => far(b) - far(a))) { if (fits(shown())) break; g.fold = true; }
    return shown();
  };
  // spare room goes to the two ends, as far as they may grow; then to the chosen column first, then to whole nodes; a group keeps its width
  const tpl = (view, at, only) => `grid-template-columns:${view.z.LW}px ${view.map(c => { const w = room(view, at, c, only), most = Math.round(view.w * (c.k === 'today' ? view.z.ENDS[0] : view.z.ENDS[1]));
    return c.k === 'group' ? `${w}px` : c.k === 'today' || c.k === 'goal' ? (c === at ? `minmax(${w}px, ${view.z.LEAD}fr)` : most > w ? `minmax(${w}px, ${most}px)` : `${w}px`) : `minmax(${w}px, ${c === at || holds(c, only) ? view.z.LEAD : w >= view.z.NEAR ? 2 : 1}fr)`; }).join(' ')}`;
  const split = (bp, sh, p) => { const t = (sh && sh.did && sh.did[p.id]) || bp.steps[p.id]; return typeof t === 'string' ? (([, a, b, rest]) => [`will ${a} ${rest}`, `${b} ${rest}`])(t.match(/^(\S+)\|(\S+) (.*)$/)) : t; };
  const sentence = (bp, sh, p, here) => split(bp, sh, p)[(here[p.id] || 0) >= full(bp, p.id) ? 1 : 0];
  const days = (a, b) => Math.round((Date.parse(`${b} 2026 UTC`) - Date.parse(`${a} 2026 UTC`)) / 864e5);
  const short = p => W.SHORT[p.id] || p.nm;

  // ---- the epic graph: the band across the top, on the columns. Today and the goal are its two ends: each is a
  // pillar from the top of the slate to its foot, with a card at its head, and is pressed anywhere; the goal is
  // the wider and the brighter. Between them every epic is a node: its number on its
  // colour and its title. How it stands is its look alone: solid once landed, washed in a white ring while it is
  // built, outlined when it can start, dashed while it waits. Under the title is only what the look cannot say:
  // for a landed epic the day, where that falls among the other landings, and what it did; for one being built
  // what is being done to it; for one that waits, what it waits on; for either, each of its pins that failed, by name. In a design
  // with many steps a node away from now is its number and a short title, with the rest when the pointer is on
  // it; pressing it chooses its column, where it is whole and its title opens the epic. An opened epic (o.only)
  // is its node grown in place: o.card is what it holds. A folded group is its dates and its epics' numbers.
  // app.js draws an arrow from each epic to every epic that starts after it, solid once the first has landed and
  // dashed while it has not, and fills the bubble at each end with what the road holds beyond that edge.
  function graph(d, cols, view, o) {
    const bp = B.of(d), shown = B.colOf(cols, o.at, o.only), past = cols.filter(c => c.k === 'past'), order = B.order(d);
    const state = p => (cols.done(p) ? 'done' : cols.flying.includes(p) ? 'building' : cols.open(p).length ? 'blocked' : 'waiting');
    // A pin that fails names itself on the epic that broke it, in its own words, one line each. Nothing counts
    // pins: a gold pin holds and a plain one does not yet, on its sheet. Nothing is judged on a sheet nothing captures.
    const broke = p => (bp ? bp.pins.filter(q => q.part === p.id && (q.rev || 1) <= o.rev && !(q.until && o.rev >= q.until) && !(q.offer && o.dropped) && bp.sheets.find(x => x.id === q.sheet).live && verdict(q, cols.here[p.id] || 0) === 'fails') : []).map(q => `<i class="bfail">failed: ${q.say}</i>`);
    const says = (p, grown) => { // grown: its card already says what is being done to it
      const st = state(p), i = past.findIndex(c => c.parts[0] === p), c = past[i], before = past[i - 1], odd = bp ? capsOf(bp, p.id).slice(0, cols.here[p.id] || 0).map(x => x.k) : [];
      // a capture that was not kept, or was taken a new way: which one, since the stations after it show less
      const lost = odd.includes('gap') ? `its ${NTH[odd.indexOf('gap')]} batch kept no capture` : odd.includes('recut') ? `captured a new way since its ${NTH[odd.indexOf('recut')]} batch` : '', step = bp && bp.steps[p.id] ? split(bp, null, p) : null;
      if (p.st === 'tarnish') return [p.failed + dag];
      if (st === 'done') {
        const ahead = order.find(q => order.indexOf(q) < order.indexOf(p) && !past.slice(0, i).some(x => x.parts[0] === q)); // an earlier epic in the plan that had not landed when this one did
        const rel = !c.when ? '' : ahead ? `before ${short(ahead)}` : !before ? (past.length > 1 ? 'first' : '') : !before.when ? '' : c.when === before.when ? `same day as ${short(before.parts[0])}` : (n => `${n} day${n > 1 ? 's' : ''} after ${short(before.parts[0])}`)(days(before.when, c.when));
        return [c.when ? c.when + (c.inv ? dag : '') : '', p.tag && !bp ? p.tag : '', rel, step ? step[1] : '', lost];
      }
      if (st === 'building') return p.st === 'wait' ? ['needs you'] : [grown ? '' : F.stepOf(p), lost];
      return [st === 'blocked' ? `after ${cols.open(p).map(short).join(' and ')}` : '']; // its title says what it will do
    };
    // under one of the field's lenses a node's line is that lens's, as the part's is on the field: where it runs or ran, or what it has cost
    // (a short node has room for the machine's name, or the figure, alone)
    const lensed = (p, sm) => { const h = F.hostOf(p); return o.lens === 'machines' ? (h ? `<i class="mdot" style="--m:${W.HOSTS[h].hue}"></i>${sm ? '' : cols.flying.includes(p) ? 'on ' : 'ran on '}${h}${p.host ? '' : dag}` : sm ? '' : 'not started') : (t => (sm ? t.replace(' tokens', '') : t || 'nothing yet'))(F.costSays(F.costOf(p), o.model)); };
    const line = (p, grown) => (o.lens && !grown ? lensed(p) : says(p, grown).filter(Boolean).join(' · ')) + (cols.done(p) || cols.flying.includes(p) ? broke(p).join('') : ''), tipOf = say => say.replace(/<i class="bfail">/g, ' · ').replace(/<[^>]*>/g, '').replace(/^ · /, '');
    const attrs = (p, cls) => { const t = B.tint(d, p.id); return `class="bn s-${state(p)}${cls}${(bp && (bp.iface || []).includes(p.id)) ? ' iface' : ''}${t.dots ? ' stip' : ''}${!o.only || o.only === p.id ? '' : ' dim'}" data-pid="${p.id}" data-row="${p.id}" data-after="${(p.ups ? p.ups.map(u => u.id) : p.after).join(' ')}" style="--t:${t.hue}"`; };
    const node = (c, p, sm) => { const t = B.tint(d, p.id), say = line(p, o.only === p.id);
      if (o.only === p.id) return `<div ${attrs(p, ' grown')}><i class="tnum">${t.n}</i>${o.card}${say ? `<em>${say}</em>` : ''}</div>`;
      // beside an opened epic, pressing another opens that one in its place
      return `<a ${attrs(p, sm ? ' small' : '')} tabindex="0" ${o.only ? `data-go="epic:${p.id}"` : `data-do="bpat:${c.key}"`} title="${esc(sm ? [p.nm, tipOf(say)].filter(Boolean).join(' · ') : p.why || '')}"><i class="tnum">${t.n}</i><b${sm ? '' : ` data-go="epic:${p.id}"`}>${sm ? short(p) : p.nm}${p.inv ? '⁠' + dag : ''}</b>${sm ? (o.lens && lensed(p, true) ? `<em>${lensed(p, true)}</em>` : '') : say ? `<em>${say}</em>` : ''}</a>`; };
    const reached = cols.hereKey !== 'now' && !cols.some(x => x.k === 'next') && past.length > 0, last = past[past.length - 1];
    const goal = reached ? `reached${last.when ? ` ${last.when}${last.inv ? dag : ''}` : ''}` : ''; // its name, and once it is reached, the day
    const head = c => {
      const on = c === shown ? ' on' : '', here = c.key === cols.hereKey ? ' here' : '';
      if (c.k === 'group') { const a = c.of[0], z = c.of[c.of.length - 1], [, mon, day] = (z.when || '').match(/^(\S+) (\d+)$/) || [];
        const dates = !a.when ? '' : a.when === z.when ? a.when : `${a.when} – ${a.when.startsWith(mon) ? day : z.when}`;
        return `<a class="bch k-group g-${c.kind}" data-do="bpunfold:${c.key}" title="Open these ${c.parts.length}">${dates ? `<b>${dates}${z.inv ? dag : ''}</b>` : c.kind === 'next' ? '<b>later</b>' : ''}<span class="bchips">${c.parts.map(p => `<i ${attrs(p, ' enum')} title="${esc([p.nm, tipOf(line(p))].filter(Boolean).join(' · '))}">${B.tint(d, p.id).n}</i>`).join('')}</span></a>`; }
      // the two ends: the whole column is pressed. Start is the capture before the first epic, and says its day; the goal says when it was reached
      if (c.k === 'today') return `<div class="bch k-today${on}${here}" data-col="today" data-do="bpat:today"><a class="bendc" title="As it stood before the first epic"><b>Start${bp ? ` · ${bp.caps[0].when}${bp.caps[0].inv ? dag : ''}` : ''}</b></a><a class="bub" data-do="bppan:-1" hidden></a></div>`;
      if (c.k === 'goal') return `<div class="bch k-goal${on}${here}" data-col="goal" data-do="bpat:goal"><a class="bendc" title="Everything the blueprints draw"><b>The goal${goal ? ` · ${goal}` : ''}</b></a><a class="bub" data-do="bppan:1" hidden></a>${o.atGoal || ''}</div>`;
      const fold = view.opened.has(c) && view.opened.get(view[view.indexOf(c) - 1]) !== view.opened.get(c) ? `<button class="bfold" data-do="bpunfold:${view.opened.get(c)}">fold</button>` : '';
      return `<div class="bch k-${c.k}${on}${here}${holds(c, o.only) ? ' grown' : ''}" ${o.only ? '' : `data-do="bpat:${c.key}" `}data-col="${c.key}"${view.opened.has(c) ? ` data-group="${view.opened.get(c)}"` : ''}>${fold}${c.parts.map(p => node(c, p, o.only ? p.id !== o.only : room(view, shown, c, o.only) <= view.z.SMALL)).join('')}</div>`;
    };
    return `<div class="bgh${bp ? '' : ' bare'}${view.many ? ' many' : ''}" style="${tpl(view, shown, o.only)}"><span class="bcorner">${o.corner || ''}</span>${view.map(head).join('')}<svg class="bwires"></svg></div>`;
  }

  // ---- the tracks: one for each blueprint, on the same columns. A track is a line from today to the goal, and the
  // line is its progress: solid as far as its last landed station, washed through what is being built, dashed
  // beyond; a sheet nothing captures has a line of its own kind. Its two ends are the whole sheet, small: as it
  // is today, and, larger, as the goal draws it. Where an epic changes the sheet there is a station, and every
  // station is a shadow of that change: the changed part of the sheet, small, solid once landed, washed while
  // it is built and a dashed ghost while it is to come, with the epic's number on it. In the column he chose the
  // station is a close-up of the change at a readable size, with one sentence where the sheet has one of its own.
  // (app.js fits each shadow, close-up and end to its box.) A track with nothing in the chosen column is thin. A
  // track he presses opens in place: the drawing opens under it and every other track is thin. With an epic
  // opened, a track it does not change steps back.
  const touched = (c, sh) => c.parts.filter(p => keyed(sh).some(r => r.by.includes(p.id)));
  function track(bp, d, cols, view, sh, o, opened, panel) {
    const shown = B.colOf(cols, o.at, o.only), inner = c => (c.k === 'group' ? c.of : [c]), has = c => inner(c).some(x => touched(x, sh).length);
    const lastLanded = Math.max(-1, ...view.map((c, i) => (inner(c).some(x => x.k === 'past' && touched(x, sh).length) ? i : -1))), nowAt = view.findIndex(c => c.k === 'now' && has(c));
    const ahead = view.some(c => inner(c).some(x => (x.k === 'now' || x.k === 'next') && touched(x, sh).length));
    // a goal nothing shows is all still to come; a sheet nothing captures has a line of its own
    const seg = i => (sh.kind === 'none' ? 'dash' : !sh.live ? 'drawn' : !ahead || i <= lastLanded ? 'solid' : i <= nowAt ? 'wash' : 'dash');
    const built = p => sh.live && (o.here[p.id] || 0) > 0, set = p => sh.live && (o.here[p.id] || 0) >= full(bp, p.id);
    const chips = (ps, press) => ps.map(p => { const t = B.tint(d, p.id); return `<i class="tnum${built(p) ? '' : ' p'}" data-pid="${p.id}"${press ? ` data-do="bpcell:${sh.id}:${press(p)}"` : ''} style="--t:${t.hue}" title="${esc(p.nm)}">${t.n}</i>`; }).join('');
    const end = shown.k === 'today' || shown.k === 'goal', tall = !end && touched(shown, sh).length > 0, state = opened === sh ? 'open' : opened ? 'fold' : tall ? '' : end ? 'ends' : 'fold';
    const off = o.only && !keyed(sh).some(r => r.by.includes(o.only));
    const draw = (prog, more) => B.sheet(bp, d, sh, { ...o, prog, today: false, z: 1, pin: null, crop: true, ...more });
    const cell = (c, i) => {
      const s = ` s-${seg(i)}`, lit = c === shown ? ' on' : '';
      if (c.k === 'today' || c.k === 'goal') return `<a class="bst end k-${c.k}${s}${lit}" data-do="bpcell:${sh.id}:${c.key}" data-col="${c.key}"><div class="bcrop whole" data-fit="">${sh.kind === 'none' ? '<i class="bq">?</i>' : draw(c.prog, { today: c.k === 'today', thumb: true, whole: true })}</div></a>`;
      const ps = inner(c).flatMap(x => touched(x, sh)), ids = ps.map(p => p.id).join(' ');
      if (!ps.length) return `<i class="bpass${s}${lit}" data-col="${c.key}"></i>`;
      const hue = B.tint(d, ps[0].id).hue, how = ps.every(set) ? 'set' : ps.some(built) ? 'wash' : 'plan';
      if (c.k === 'group' || c !== shown || state === 'fold' || state === 'open') return `<${c.k === 'group' ? 'span' : `a data-do="bpcell:${sh.id}:${c.key}"`} class="bst shd g-${how}${s}${lit}" data-col="${c.key}" data-pids="${ids}" style="--t:${hue}"><div class="bcrop mini" data-fit="${ids}">${draw(inner(c)[inner(c).length - 1].prog, { thumb: true })}</div><span class="bnums">${chips(ps, c.k === 'group' ? p => c.of.find(x => x.parts.includes(p)).key : null)}</span></${c.k === 'group' ? 'span' : 'a'}>`;
      const own = p => (sh.did && sh.did[p.id] ? `<span class="bsay"><i class="tnum${built(p) ? '' : ' p'}" style="--t:${B.tint(d, p.id).hue}">${B.tint(d, p.id).n}</i>${sentence(bp, sh, p, sh.live ? o.here : {})}</span>` : '');
      return `<a class="bst g-${how}${s}${lit}" data-do="bpcell:${sh.id}:${c.key}" data-col="${c.key}" data-pids="${ids}" style="--t:${hue}"><div class="bcrop" data-fit="${ids}">${draw(c.prog)}</div>${ps.map(own).join('') || `<span class="bnums">${chips(ps)}</span>`}</a>`;
    };
    return `<div class="btr${state ? ' ' + state : ''}${off ? ' off' : ''}" data-sheet="${sh.id}" style="${tpl(view, shown, o.only)}"><a class="bl" data-do="${state === 'open' ? 'bpclose' : `bpcell:${sh.id}:${shown.key}`}" data-sheet="${sh.id}">${kindIc(sh.kind, 12)}<b>${sh.nm}</b>${sh.side ? '<em>side effect</em>' : ''}${o.fresh === sh.id ? '<em class="new">new</em>' : ''}</a>${view.map(cell).join('')}</div>${state === 'open' ? panel : ''}`;
  }

  // ---- the blueprint language: every ink, mark, pin and node, in one place. It is what "?" shows on any blueprint
  // and what the drafting model is given, so the two never differ.
  B.LANGUAGE = [
    ['Inks', [['was', 'At the start', 'dim stone, a thin line: what was there before the first epic'], ['goes', 'Goes', 'stone, dotted and struck: there at the start, and an epic removes it'], ['todo', 'The goal', 'bright chalk, dashed, empty: wanted, and no epic has reached it'],
      ['skel', 'A skeleton', 'a solid outline, empty: an interface epic fixed its shape, for a later epic to fill'], ['plan', 'To come', 'an epic’s colour, hatched: what an epic will add and hasn’t yet'], ['wash', 'Built', 'an epic’s colour, washed: built, and that epic hasn’t landed'],
      ['set', 'Landed', 'an epic’s colour, solid: built, and that epic has landed'], ['two', 'Two epics', 'stripes of both colours: two epics changed it, and what the later one made is drawn'], ['wont', 'Won’t be built', 'the thing itself under a red hatch, with why and how that is checked'], ['var', 'Varies', 'grey dots: differs between two captures, so no epic is credited']]],
    ['Marks', [['num', 'An epic’s number', 'fixed when the contract is accepted, and on everything in its colour'], ['pin', 'A pin', 'one thing that must be true, on the thing it is about; numbered from the top left; the large ones matter most'],
      ['pinh', 'A gold pin', 'a judge says it holds. Dashed with a cross: it failed. Dotted with a question mark: the judge couldn’t tell']]],
    ['The epic graph', [['end', 'Start', 'the stone pillar at the left, always in view, with its day: every blueprint as it stood before the first epic. Press it to see them whole'], ['endg', 'The goal', 'the chalk pillar at the right, always in view, and the wider: every blueprint as the goal draws it, in the colours of the epics that add to it. Press it to see them whole'],
      ['ndone', 'Landed', 'a solid node, in the order epics landed, with the day, where that falls among the others, and what it did. A pin of its that failed is named under that'], ['nbuild', 'Building', 'a washed node with a white ring, with what is being done to it'], ['nwait', 'Can start', 'an outlined node: nothing it waits on is unfinished'],
      ['nblock', 'Waits', 'a dashed node, a dashed arrow back to what it waits on, and that epic’s name'], ['arrow', 'An arrow', '“starts after”: solid once the earlier epic has landed'], ['here', 'A white tick', 'on the column where the work is'],
      ['bub', 'A bubble', 'under an end: the epics scrolled out of view beyond it, counted by how they stand, with their numbers. Press it to go there']]],
    ['A track', [['station', 'A station', 'where an epic changes this blueprint: a shadow of the change, with the epic’s number. Solid once landed, washed while it is built, a dashed ghost while it is to come. In the column you chose it is a close-up'],
      ['lsolid', 'A solid line', 'built and landed, as far as its last landed station'], ['lwash', 'A washed line', 'being built now'], ['ldash', 'A dashed line', 'still to come'], ['ldrawn', 'A double line', 'drawn only: nothing captures this sheet yet, so it is never shown as built and its pins can’t be judged'],
      ['group', 'A folded group', 'a week of landings, or the plan’s later layers: its dates and its epics’ numbers. Press it to open it']]],
    ['On a sheet', [['was', 'The start, drawn', 'where the start can’t be captured on the old code, the conversation draws it']]],
  ];
  B.language = w => {
    const d = W.BP_EXAMPLE, o = { w, at: null, here: B.hereOf(d), rev: 1, made: 1, pin: null, open: true, sheet: 'ex' };
    return `<div class="blang">${B.LANGUAGE.map(([h, list]) => `<h5>${h}</h5><dl>${list.map(([k, name, text]) => `<div><dt><i class="i-${k}">${k === 'num' ? '2' : k === 'pin' || k === 'pinh' ? '1' : k === 'bub' ? '3' : ''}</i>${name}</dt><dd>${text}</dd></div>`).join('')}</dl>`).join('')}
      <h5>A worked example</h5><div class="bex">${B.contract(d, o)}</div></div>`;
  };

  // ---- the drafter's own check, before a sheet reaches him: the picture it took of its first draft, what the
  // judge found hard to read or to tell apart, and what was changed. One press down on any sheet that has one.
  function check(bp, d, sh, o) {
    const k = sh.check, z = Math.min(0.6, (o.w - 66) / 2 / widthOf(sh));
    const pic = (cap, more) => `<figure><div class="shot">${B.sheet(bp, d, sh, { ...o, ...more, z, prog: B.full(bp, d), here: {}, today: false, pin: null, thumb: true, whole: true })}</div><figcaption>${cap}</figcaption></figure>`;
    return `<div class="bcheck"><div class="bcpics">${pic('The picture of its first draft', { draft: true })}${pic(`The picture of draft ${k.drafts}, as it reached you`)}</div>
      <div class="bcnotes"><span class="lbl">What the judge found in the first draft${dag}</span>${k.notes.map(([what, text]) => `<p><b>${what}</b>${text}</p>`).join('')}<p class="fixed"><b>Changed</b>${k.fixed}</p><p class="pass"><b>Draft ${k.drafts}</b>Nothing hard to read. Colours tell apart.</p></div></div>`;
  }

  // ---- a change outside every blueprint. Nothing outside the contract changes: that is the default, and nothing
  // is listed. When something does, it needs no judge: it is said here in red, with which epic made it.
  // A change outside the contract: said once, over the foot of the road, with what can be done about it. Where
  // the slate is longer than its pane it is its label alone, which opens it (the pane decides: `pill`).
  function strayed(bp, d, o) {
    const out = (bp.strayed || []).filter(s => (o.here[s.part] || 0) >= s.at && !(o.strays || {})[s.k]), t = s => B.tint(d, s.part);
    return out.length ? `<div class="strays">${out.map(s => `<div class="stray" style="--t:${t(s).hue}"><a class="lbl" data-do="bpban">Changed outside the contract</a><b>${s.say}${dag}</b><em>by <i>${t(s).n}</i>${partOf(d, s.part).nm}</em><span class="sacts"><button data-do="bpstray:${s.k}:fix">Hand it to the planner</button><button data-do="bpstray:${s.k}:keep">Keep it as a side effect</button></span></div>`).join('')}</div>` : '';
  }

  // An epic's mark in its colour: dashed before it starts, washed while it is built, solid once it has landed.
  B.atom = (d, p) => `<svg class="ta st-${p.st}" style="--t:${B.tint(d, p.id).hue}" width="24" height="26" viewBox="-13 -14 26 28"><path class="pl" d="${F.hex(0, 0, 12)}"/>${A.sigilG(p.sig, 14, 1.1)}</svg>`;

  // ---- the written record of a contract: decisions, start order, limits on how, and what no capture checks.
  // It is not on the slate; the pane's "The contract" shows it.
  B.record = d => { const bp = B.of(d); return bp ? [...(bp.record || []), ...(bp.unchecked ? [['What no capture checks', bp.unchecked]] : [])] : []; };

  // ---- a contract, as its epic graph and its blueprints: one slate that fills its pane, with nothing over it or
  // under it. o: { w: room in px, sheet and open (one track is opened),
  // at (the column shown), here (how far each epic has really got), rev (the one shown), made (how many exist),
  // pin, only (the epic opened in place) and card (what its grown node holds), corner (what stands in the slate's
  // top left corner: the pane's title card), atGoal (what stands under the goal's card), zfit (the scale of an
  // opened drawing, once the pane has measured its room), note, strays, fresh, dropped,
  // proposal, unfold (the groups he opened), zoom, looks, checking (its check is open), lens (the field's lens that is on: machines or spend), dock (the title block is in the corner), pic
  // (the sheet is open as a picture; W and H are the window's) }.
  B.contract = (d, o) => {
    const bp = B.of(d), cols = B.columns(d), col = B.colOf(cols, o.at, o.only);
    const slate = `class="bov ${sizeOf(o)}" tabindex="0" style="--tl:${zOf(o).LW}px"`; // it takes the focus, and the arrow keys step it only while it has it
    // a design with no blueprints drawn still has its epics, as their graph
    const view = B.view(cols, o);
    if (!bp) return `<section class="bps"><div ${slate}><div class="bovin" style="min-width:${needs(view, col, o.only) - EDGE}px">${graph(d, cols, view, o)}</div></div></section>`;
    // tracks in order: what an opened epic changes, then what is moving now, then what is still to come, then what is done
    const rank = s => (o.only && keyed(s).some(r => r.by.includes(o.only)) ? -1 : cols.some(c => c.k === 'now' && touched(c, s).length) ? 0 : cols.some(c => c.k === 'next' && touched(c, s).length) ? 1 : 2);
    const shown = B.sheets(d, o).map((s, n) => ({ s, n })).sort((a, b) => rank(a.s) - rank(b.s) || a.n - b.n), sh = o.open ? (shown.find(x => x.s.id === o.sheet) || shown[0]).s : null;
    let panel = '', pic = '';
    if (sh) {
      const s = { ...o, prog: col.prog, today: col.k === 'today' }, most = (o.w - 24) / widthOf(sh), z = o.zoom ? 1 : o.zfit || Math.min(1.5, most); // an opened drawing is as large as the pane's width allows, up to half as large again; the pane then gives it what height is left (zfit)
      const made = sh.revs ? Math.min(o.made, sh.revs.length) : 1; // the revisions his words have made of this sheet so far
      const revs = made > 1 && o.proposal ? `<span class="revs${o.fresh === sh.id ? ' fresh' : ''}"><button data-do="bprev:${o.rev - 1}"${o.rev > 1 ? '' : ' disabled'} aria-label="The revision before">${A.ui('left', 12)}</button>revision ${Math.min(o.rev, made)} of ${made}<button data-do="bprev:${o.rev + 1}"${o.rev < made ? '' : ' disabled'} aria-label="The revision after">${A.ui('right', 12)}</button></span>` : '';
      const said = sh.revs && o.proposal && o.rev > 1 && !s.today ? `<div class="revsay${o.fresh === sh.id ? ' fresh' : ''}"><span class="lbl">Revised</span>${sh.revs[Math.min(o.rev, sh.revs.length) - 1]}</div>` : '';
      const zoom = widthOf(sh) * 0.8 > o.w && sh.kind !== 'none' ? `<button class="zoomb${o.zoom ? ' on' : ''}" data-do="bpzoom" title="${o.zoom ? 'Fit the sheet to the pane' : 'Full size; drag to move'}">${o.zoom ? 'Fit' : 'Full size'}</button>` : '';
      const tools = sh.kind === 'none' ? '' : `${sh.check ? `<button class="zoomb${o.checking ? ' on' : ''}" data-do="bpcheck" title="The drafter’s own pictures and the judge’s notes">How it was checked</button>` : ''}<button class="zoomb" data-do="bppic" title="This sheet as a full-size picture">${A.ui('find', 12)}Picture</button>`;
      const foldb = '<button class="zoomb" data-do="bpclose">Fold it back<kbd>Esc</kbd></button>';
      const pinned = o.note && pinsFor(bp, sh, { ...s, today: false }).find(p => p.n === o.note.pin);
      const note = pinned ? `<form class="pnotebox" style="left:${Math.round(Math.min(Math.max(pinned.at[0] * z - 20, 8), o.w - 378))}px;top:${Math.round(pinned.at[1] * z + 26)}px"><span class="lbl">On pin ${pinned.no} · ${pinned.say}</span><textarea class="inp" rows="2" placeholder="Say what should change">${o.note.text || ''}</textarea><div><button type="button" class="quietb" data-do="bpnote">Cancel</button><button type="button" class="primary" data-do="bpsay"${o.note.text ? '' : ' disabled'}>Send to ${o.note.to}</button></div></form>` : '';
      const restyled = sh.restyled && (o.here[sh.restyled.part] || 0) >= sh.restyled.at && (col.prog[sh.restyled.part] || 0) >= sh.restyled.at;
      const cap = (sh.m ? `<span class="cap">${sh.how}</span>` : '') + (restyled ? `<span class="cap off">Restyled by ${partOf(d, sh.restyled.part).nm}; looks aren’t judged. <button data-do="bplooks">${o.looks ? 'Hide' : 'Show'} the two pictures</button></span>` : '');
      const looks = restyled && o.looks ? `<div class="looks"><figure><div class="shot"></div><figcaption>A picture before · ${bp.caps[0].when}</figcaption></figure><figure><div class="shot"></div><figcaption>A picture after${dag}</figcaption></figure></div>` : '';
      const body = b => (sh.kind === 'none' ? '' : block(bp, d, sh, { ...s, z: b, here: sh.live ? o.here : {} }));
      panel = `<figure class="bp bpanel k-${sh.kind}${o.fresh === sh.id ? ' fresh' : ''}" data-sheet="${sh.id}" data-z="${z.toFixed(3)}" data-most="${Math.min(1.7, most).toFixed(3)}" data-h="${sh.h}" style="width:${o.w - 2}px"><figcaption class="bph"><span class="bpk">${kindIc(sh.kind)}${KIND[sh.kind][0]}${sh.side ? ' · side effect' : ''}</span><b>${sh.nm}${sh.inv ? dag : ''}</b>${revs}${zoom}${tools}${foldb}</figcaption>
        ${cap}${sh.check && o.checking ? check(bp, d, sh, o) : ''}${looks}${said}<div class="bpw${o.zoom ? ' zoomed' : ''}">${B.sheet(bp, d, sh, { ...s, z })}${note}</div>${body(z)}</figure>`;
      // the sheet as a picture: the whole of it, as large as the window allows, with its criteria; a press puts it away
      const pz = o.pic && Math.min(1.6, (o.W - 120) / widthOf(sh), (o.H - 250) / sh.h);
      pic = o.pic ? `<div class="bppic" data-do="bppic"><figure class="bp k-${sh.kind}"><figcaption class="bph"><span class="bpk">${kindIc(sh.kind)}${KIND[sh.kind][0]}</span><b>${sh.nm}${sh.inv ? dag : ''}</b><button class="zoomb" data-do="bppic">Close<kbd>Esc</kbd></button></figcaption><div class="bpw">${B.sheet(bp, d, sh, { ...s, z: pz, pin: null })}</div>${block(bp, d, sh, { ...s, z: 1, here: sh.live ? o.here : {}, pin: null })}</figure></div>` : '';
    }
    return `<section class="bps"><div ${slate}><div class="bovin" style="min-width:${needs(view, col, o.only) - EDGE}px">${graph(d, cols, view, o)}${shown.map(x => track(bp, d, cols, view, x.s, o, sh, panel)).join('')}</div></div>${strayed(bp, d, o)}</section>${pic}`;
  };
  B.sheets = (d, o) => B.of(d).sheets.filter(s => !(s.until && (o.made >= s.until || o.dropped)) && (!s.kept || (o.strays || {})[s.kept] === 'keep'));
})();
