// Round 11, concept "alchemy": everything that is not the field. There is no bar: the project card at the field's
// top left, with what is being built now folding out under it; an opened design or part at the left; a conversation at the
// right; and what floats over the field: tips, popovers, the finder, menus, confirmations, a cluster's menu, what
// Reorganize proposes, and the band that says something needs him. Each returns HTML for app.js to place.
(() => {
  const { A, W, F } = window;
  const P = (window.P = {});
  const dag = '<sup class="dag">†</sup>';
  const codeOf = c => A.code(c.code);
  const convOf = (m, id) => m.convos.find(c => c.id === id);
  const orphan = p => p.st === 'quick' && !p.holder;

  // ------------------------------------------------------------------ small drawings
  const miniAtom = p => `<svg class="ma st-${p.st}${orphan(p) ? ' stalled' : ''}" width="26" height="28" viewBox="-13 -14 26 28"><path class="pl" d="${F.hex(0, 0, 12.5)}"/>${A.sigilG(p.sig, 15, 1.1)}</svg>`;
  const miniDesign = (d, size) => `<svg class="md st-${F.stateOf(d)}${d.conv ? '' : ' loose'}" width="${size}" height="${size}" viewBox="-22 -22 44 44"><circle class="bez" r="20.5"/>${F.rim(d, 18, 0.2)}${A.sigilG(d.sig, 24, (1.5 * 44) / size)}</svg>`;
  const stKick = { gold: 'Landed', quick: 'Building', lead: 'Not started', wait: 'Needs you', mould: 'Proposed', tarnish: 'A live check failed' };
  const live = p => p.st === 'quick' || p.st === 'tarnish';
  // What a part that has not started is waiting for: the parts before it that have not landed.
  const after = p => p.all.filter(u => u.st !== 'gold').map(u => `“${u.nm}”`).join(' and ');
  // What a part's row says: what is being done to it, or the one fact its state needs.
  const partSays = p => (live(p) ? F.stepOf(p) : p.st === 'gold' ? `landed${p.tag ? ' as ' + p.tag : ''}` : p.st === 'wait' ? 'needs you' : p.st === 'mould' ? 'proposed' : after(p) ? `starts after ${after(p)}` : 'not started');
  // The same for a design, in the two or three words a row has room for.
  const listSays = d => { const n = d.parts.length, g = d.parts.filter(q => q.st === 'gold').length, b = d.parts.filter(q => q.st === 'quick' && !orphan(q)).length; return d.parts.some(q => q.st === 'wait') ? '<i class="asks">needs you</i>' : !d.conv ? '' : !n ? 'shaping' : g === n ? `<i class="gold">landed${d.fresh ? ' ' + d.fresh : ''}</i>` : d.parts.some(q => q.st === 'tarnish') ? '<i class="verd">a check failed</i>' : b ? `<i class="run">${b} building</i>` : `${g} of ${n} landed`; };
  // How far along a part being built is: two bars he can trust, tasks done and requirements proven.
  const bars = p => `<div class="bars">${p.tasks[1] ? `<span><i>tasks</i><u><s style="width:${(100 * p.tasks[0]) / p.tasks[1]}%"></s></u><b>${p.tasks[0]} of ${p.tasks[1]}</b></span>` : ''}<span><i>proven</i><u><s style="width:${(100 * p.prog) / p.of}%"></s></u><b>${p.prog} of ${p.of}</b></span></div>`;
  // A piece named in words: its sigil, its name and its state now. Used in replies, in the replay and in the finder.
  const goOf = (m, id) => (convOf(m, id) ? 'conv:' : m.designs.some(x => x.id === id) ? 'design:' : 'epic:') + id;
  const chip = (m, id, tag = 'a') => {
    const c = convOf(m, id), hit = F.partOf(m, id), d = m.designs.find(x => x.id === id), open = `<${tag} data-row="${id}"${tag === 'a' ? ` data-go="${goOf(m, id)}"` : ''} class="pchip`;
    if (c) return `${open}" style="--h:${codeOf(c).hue}">${A.sealSVG(c.code, 18)}<b>${codeOf(c).name}</b></${tag}>`;
    if (d) return `${open} st-${F.stateOf(d)}">${miniDesign(d, 24)}<b>${d.nm}</b><i>${listSays(d) || 'unattached'}</i></${tag}>`;
    return `${open} st-${hit.p.st}">${miniAtom(hit.p)}<b>${hit.p.nm}</b><i>${stKick[hit.p.st].toLowerCase()}</i></${tag}>`;
  };
  const fill = (m, text) => text.replace(/\{([\w-]+)\}/g, (_, id) => chip(m, id));
  // The same sentence in plain words, where there is no room for pieces.
  const plain = (m, text) => text.replace(/\{([\w-]+)\}/g, (_, id) => { const c = convOf(m, id), hit = F.partOf(m, id); return c ? codeOf(c).name : hit ? hit.p.nm : m.designs.find(d => d.id === id).nm; });

  // ------------------------------------------------------------------ meters
  // A machine's four readings, in a fixed order: cpu, memory, disk, net. Each takes its own series colour; at warn
  // or crit its bar and value take the level's. A reading arrives every few seconds and the meter moves to it, so
  // each keeps a trace of its last readings. tick counts the readings that have arrived.
  let tick = 0;
  const level = v => (v >= 90 ? ' crit' : v >= 75 ? ' warn' : '');
  const wob = [6, 1.5, 0.2, 4];
  const seed = t => [...t].reduce((n, ch) => (n * 31 + ch.charCodeAt(0)) % 9973, 7);
  const at = (host, i, t) => { const [, v] = W.HOSTS[host].m[i], k = seed(host) + i * 17; return Math.max(1, Math.min(99, Math.round(v + wob[i] * (Math.sin((t + k) * 1.7) + 0.6 * Math.sin((t + k) * 0.61))))); };
  const trace = (host, i) => Array.from({ length: 20 }, (_, n) => `${n * 2.4},${(13 - (at(host, i, tick - 19 + n) / 100) * 12).toFixed(1)}`).join(' ');
  // What the meters of a host read now: for drawing them, and for moving the ones already drawn.
  P.readings = host => W.HOSTS[host].m.map(([name, , inv, text], i) => { const v = at(host, i, tick); return { name, v, inv, level: level(v), text: text ? `${((parseFloat(text) * v) / W.HOSTS[host].m[i][1]).toFixed(1)} MB/s` : `${v}%`, pts: trace(host, i) }; });
  P.tick = () => ++tick;
  const meters = host => P.readings(host).map((r, i) => `<span class="meter s${i + 1}${r.level}" data-meter="${host}:${i}"><i>${r.name}</i><svg class="tr" width="36" height="14" viewBox="0 0 46 14" preserveAspectRatio="none"><polyline points="${r.pts}"/></svg><u><s style="width:${r.v}%"></s></u><b>${r.text}${r.inv ? dag : ''}</b></span>`).join('');
  // The machine band: the word machine, the host, its four meters.
  // A host that does not answer is drawn down: its name struck, and no meters.
  const hostBand = (host, down) => `<div class="mband${down ? ' down' : ''}"><span class="bwho"><span class="lbl">machine</span>${A.ui('server', 14, 1.8)}<b>${host}</b></span>${down ? '<span class="downw">not answering</span>' : `<span class="meters">${meters(host)}</span>`}</div>`;
  // The account's windows, as counted blocks: a different look from the machine's flowing bars, on the same line.
  const quota = (a, cls = '') => a.g.map(([n, v], i) => `<span class="quota q${i + 1}${level(v)}${cls}"><i>${n}</i><u>${Array.from({ length: 10 }, (_, k) => `<s class="${k < Math.round(v / 10) ? 'on' : ''}"></s>`).join('')}</u><b>${v}%</b></span>`).join('');
  // A conversation's context: five blocks of twenty, its percent, and its tokens of the window. ok under 60, warn under 80.
  const ctxOf = cid => { const [t, w] = (W.HEADS[cid] || W.HEADS['']).ctx, pct = Math.round((100 * t) / w); return { pct, lvl: pct < 60 ? 'ok' : pct < 80 ? 'warn' : 'crit', words: `${Math.round(t / 1000)}k of ${w / 1e6}M` }; };
  const context = (cid, bare) => { const c = ctxOf(cid); return `<span class="ctx l-${c.lvl}" title="context: ${c.words} window">${bare ? '' : '<i>context</i>'}<u>${[1, 2, 3, 4, 5].map(n => `<s class="${n <= Math.max(1, Math.round(c.pct / 20)) ? 'on' : ''}"></s>`).join('')}</u><b>${c.pct}%</b></span>`; };
  // The account band, under the machine band and aligned with it: the account by its mark, name and group; its
  // windows; why this conversation has it; then the conversation's own context and usage.
  const accountBand = cid => {
    const a = W.ACCOUNT, h = W.HEADS[cid] || W.HEADS[''];
    return `<div class="aband" style="--ah:${a.hue}"><span class="bwho"><span class="lbl">account</span><button class="aent" title="Use another account for this directory"><i></i><b>${a.name}${dag}</b><em>${a.group}</em></button></span>
      <span class="meters">${quota(a)}</span><span class="awhy" title="${h.why === 'default' ? 'No pin holds this directory, so it uses the default account' : `Pinned by ${h.why}`}">${h.why === 'default' ? 'default' : `${A.ui('pin', 13, 1.8)}<code>${h.why}</code>`}</span>
      <span class="aright">${context(cid)}<button class="ureadout" title="Usage of this conversation"><i>usage</i><b>${h.usage}${dag}</b></button></span></div>`;
  };

  // ------------------------------------------------------------------ the project card
  // A minimap: the project's field, whole. Each cluster is its cells in its tint; a conversation is a dot in its
  // colour and a design a small brass one; a part being built is a white dot and one that needs him a peach one.
  const HW = F.R * Math.sqrt(3);
  const minimap = (m, w, h) => {
    const pts = F.extent(m), xs = pts.map(q => q[0]), ys = pts.map(q => q[1]), x0 = Math.min(...xs), y0 = Math.min(...ys), k = Math.min((w - 6) / (Math.max(...xs) - x0), (h - 6) / (Math.max(...ys) - y0));
    const ox = (w - k * (Math.max(...xs) - x0)) / 2, oy = (h - k * (Math.max(...ys) - y0)) / 2, at = q => [(ox + k * (q[0] - x0)).toFixed(1), (oy + k * (q[1] - y0)).toFixed(1)], cell = Math.max(1.2, k * HW + 0.4).toFixed(1);
    const dot = (q, r, cls, style = '') => { const [x, y] = at(q); return `<circle class="${cls}" cx="${x}" cy="${y}" r="${r}"${style}/>`; };
    return `<svg class="mini" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}">${m.clusters.map(c => `<path fill="${c.hue}" opacity=".42" d="${c.cells.map(q => { const [x, y] = at(F.px(q)); return `M${x} ${y}h${cell}v${cell}h-${cell}z`; }).join('')}"/>`).join('')}
      ${m.designs.map(d => dot(F.px(d.at), 1.3, F.stateOf(d) === 'gold' ? 'ng' : 'nd')).join('')}${m.convos.map(c => dot(F.px(c.at), 1.9, 'nc', ` fill="${codeOf(c).hue}"`)).join('')}
      ${m.designs.flatMap(d => d.parts.filter(q => q.st === 'quick' || q.st === 'wait').map(q => dot(F.px(F.add(d.at, q.rel)), q.st === 'wait' ? 2.8 : 2, q.st === 'wait' ? 'nw' : 'nb'))).join('')}</svg>`;
  };
  // Another project's minimap, from what this wireframe invents for it: blobs for clusters, dots for building and needs.
  const fakemap = (pr, w, h) => `<svg class="mini" width="${w}" height="${h}" viewBox="0 0 100 66">${pr.map.map(([x, y, rx, ry, hue]) => `<ellipse cx="${x}" cy="${y}" rx="${rx}" ry="${ry}" fill="${hue}" opacity=".42"/>`).join('')}${pr.dots.map(([x, y, kind]) => `<circle class="n${kind}" cx="${x}" cy="${y}" r="${kind === 'w' ? 3.4 : kind === 'b' ? 2.6 : 2}"/>`).join('')}</svg>`;
  const counts = (b, r, n) => `<span class="pcounts"><i class="${b ? 'run' : ''}"><b>${b}</b> building</i><i class="${r ? 'rdy' : ''}"><b>${r}</b> ready</i><i class="${n ? 'asks' : ''}"><b>${n}</b> needs you</i></span>`;
  // The project card, at the field's top left. Closed: the minimap, the directory's name, one line of what the
  // project is; under it, what is being built now, folded or opened out (P.list). Opened: one card per project,
  // this one first, each with a larger minimap, its path, its description and its counts; this one also names the
  // account its directory spends from, which is the only place usage shows outside a conversation.
  P.project = (m, o) => {
    const [cur, ...rest] = W.PROJECTS, a = W.ACCOUNT;
    const head = `<button class="phead" data-do="projects" title="${cur.path}" aria-expanded="${!!o.open}">${minimap(m, 84, 56)}<span class="pw"><b>${cur.name}</b><i>${cur.line}</i></span>${A.ui('down', 14)}</button>`;
    if (!o.open) return `<div class="pcard">${head}${P.list(m, o.list)}</div>`;
    return `<div class="pcard open">${head}<div class="projects">
      <div class="proj cur">${minimap(m, 132, 88)}<span class="pw"><b>${cur.name}</b><code>${cur.path}</code><p>${cur.desc}</p>${counts(F.building(m), F.ready(m).length, m.needs.length)}</span>
        <div class="pacct" title="This directory is pinned to ${a.name}"><span class="lbl">spends from</span><i style="background:${a.hue}"></i><b>${a.name}${dag}</b><em style="color:${a.hue}">${a.group}</em>${quota(a, ' small')}</div></div>
      ${rest.map(pr => `<button class="proj" data-do="project:${pr.name}">${fakemap(pr, 132, 88)}<span class="pw"><b>${pr.name}</b><code>${pr.path}</code><p>${pr.desc}${dag}</p>${counts(...pr.count)}</span></button>`).join('')}</div></div>`;
  };
  // The other corners of the field. Top right: Reorganize. Bottom left: Find, and help for what is on screen.
  P.corners = reorg => `${reorg ? '<button class="hudb reorgb" data-do="reorg">Reorganize…</button>' : ''}<div class="hudbl"><button class="hudb" data-do="find" title="Find a conversation, a design, landed work">${A.ui('find', 14)}Find<kbd>/</kbd></button><button class="hudb helpb" data-do="help" title="What the marks here mean, and the keys">?</button></div>`;
  // Help, on demand: what the marks on this screen mean, and its keys. It is for whatever is open: the field by
  // itself, an opened part, an opened design or proposal, an opened conversation. Nothing else teaches on screen.
  const hexMark = (k, t) => `<span><svg width="18" height="18" viewBox="-10 -10 20 20"><path class="k-${k}" d="${F.hex(0, 0, 8)}"/></svg>${t}</span>`;
  const keys = rows => `<div class="hk">${rows.map(([k, t]) => `<span><kbd>${k}</kbd>${t}</span>`).join('')}</div>`;
  const HELP = {
    field: () => `<section><h4>The field</h4><div class="hm">${[['mould', 'proposed'], ['lead', 'not started'], ['quick', 'building: a bright ring'], ['stall', 'stalled: no step is running'], ['gold', 'landed'], ['tarnish', 'a live check failed'], ['wait', 'needs you']].map(x => hexMark(...x)).join('')}</div>
      <p>Selecting or hovering a piece lights everything connected to it, ringed in its conversation’s colour. A round seal is a conversation; a dashed ring turns round one that is working. A plate is a design, and its rim has one segment for each part. A cord joins a conversation to a design it steers. A rod joins a part to what it starts after. A letter on a piece is the machine it runs on.</p>
      ${keys([['click', 'open a piece'], ['the project card', 'other projects'], ['click empty field', 'create there'], ['drag', 'move a piece, or pan'], ['drag onto a seal', 'tie'], ['right-click', 'menu'], ['wheel', 'zoom'], ['Space', 'next part building'], ['/', 'find'], ['l', 'fold Building now'], ['ma', 'fly to Mars'], ['Alt', 'detail'], ['h', 'machines'], ['$', 'spend'], ['Ctrl Z', 'undo'], ['Esc', 'the whole field']])}</section>`,
    part: () => `<section><h4>A part</h4><div class="hs">${[['Plan', 'the planner writes its tasks'], ['Build', 'an implementer writes each task'], ['Gates', 'commands check the change'], ['Judge', 'a judge proves each requirement'], ['Review', 'reviewers read the whole change'], ['Release', 'release steps tag and ship it']].map(([a, b]) => `<span><b>${a}</b>${b}</span>`).join('')}</div>
      <p>Tasks counts tasks done of those planned. Proven counts requirements a judge has passed. The engine’s record lists every planner turn and task.</p>
      ${keys([['Esc', 'close'], ['rename', 'write your own title'], ['its design, at the top', 'open the design'], ['Steered by', 'open its conversation']])}</section>`,
    design: () => `<section><h4>A design</h4><p>Its parts are listed in start order, each with what it is doing. A proposal lists what each part builds, and starts all of them when you begin it.</p>
      ${keys([['Esc', 'close'], ['a part', 'open it'], ['rename', 'write your own title'], ['Steered by', 'open its conversation']])}</section>`,
    conv: () => `<section><h4>A conversation</h4><p>Its head: what it steers; the machine it runs on, with cpu, memory, disk and net; the account it spends from, with that account’s windows, why this conversation has it, its context and its usage.</p>
      <p>A tool call is one line, coloured by its kind: search, change, run, read, delegate. A line with a result opens to it. Three or more calls in a row fold into one run.</p>
      ${keys([['Esc', 'close'], ['Steers', 'open a design'], ['a tool line', 'open its result'], ['Find', 'search what was said'], ['M, or the row', 'fold or unfurl the header'], ['More', 'new window, mark seen, archive'], ['rename', 'write your own title']])}</section>`,
    reorg: () => `<section><h4>Reorganize</h4><p>Each suggestion is drawn on the field as ghosts and a dashed border.</p>${keys([['Accept', 'move those pieces'], ['Skip', 'drop the suggestion'], ['Esc', 'leave']])}</section>`,
  };
  P.help = which => `<div class="help card"><div class="hh"><span class="lbl">Help</span><button class="x" data-do="help" title="Close (Esc or ?)">${A.ui('close', 16)}</button></div>${which.map(w => HELP[w]()).join('')}<p class="foot">${dag} marks data this wireframe invented.</p></div>`;
  // Something needs him: a band across the top of the field that cannot be missed, with the question and one button.
  P.needs = (m, wide) => m.needs.map(w => `<div class="needsbar"><span class="lbl">Needs you</span><b>${w.q}${dag}</b><span>${wide ? w.sub : ''}</span><button class="primary" data-go="epic:${w.part}">Answer</button></div>`).join('');

  // ------------------------------------------------------------------ the list
  // Under the project card: what is being built now. Folded, it is one line with the count. Opened, each part in
  // flight says what the work on it is doing, who is doing it on which machine, and how far along it is; above
  // them, what needs him and what is ready to begin. Opened out, it also lists every conversation with its designs.
  const nowRow = (m, { d, p }) => `<a class="nrow${orphan(p) ? ' stalled' : ''} st-${p.st}" data-row="${p.id}" data-go="epic:${p.id}" style="--warm:${Math.exp(-p.age / 16).toFixed(3)}">${miniAtom(p)}<b>${p.nm}${p.inv ? dag : ''}</b><span class="live">${F.stepOf(p)}</span><i>${F.whoOf(p)}</i>${bars(p)}<em>part of ${d.nm}</em></a>`;
  P.list = (m, mode) => {
    const now = F.live(m), n = F.building(m);
    const rdy = F.ready(m).length;
    if (mode === 'off') return `<button class="pfold" data-do="list:now" title="What is being built (l)">${A.ui('right', 13)}<b>${n}</b> building${rdy ? `<i>${rdy} ready to begin</i>` : ''}</button>`;
    const order = c => { const [x, y] = F.px(c.at); return Math.round(y / 170) * 1e5 + x; };
    const row = d => `<a class="lr ds st-${F.stateOf(d)}" tabindex="0" data-row="${d.id}" data-go="design:${d.id}">${miniDesign(d, 24)}<b>${d.nm}${d.inv ? dag : ''}</b><i>${listSays(d)}</i></a>`;
    const open = d => F.stateOf(d) !== 'gold' || d.fresh;
    const convs = () => [...m.convos].sort((a, b) => order(a) - order(b)).map(c => {
      const k = codeOf(c), say = c.state === 'failed' ? '<i class="bad">could not start</i>' : `<i>${c.state}</i>`;
      return `<a class="lr cv" tabindex="0" data-row="${c.id}" data-go="conv:${c.id}" style="--h:${k.hue}">${A.sealSVG(c.code, 28)}<span class="l1"><b>${k.name}</b>${say}<span class="htab" title="runs on ${c.host}">${W.HOSTS[c.host].tab}</span></span><span class="l2">${c.title}${c.inv ? dag : ''}</span>${c.now ? `<span class="l3">${c.now}</span>` : ''}</a>` + m.designs.filter(d => d.conv === c.id && open(d)).map(row).join('');
    }).join('');
    const loose = m.designs.filter(d => !d.conv), shelved = m.shelf.length + m.older;
    const hosts = Object.entries(W.HOSTS).map(([h, v]) => `<span class="hl${level(v.m[0][1])}" data-host="${h}"><span class="htab">${v.tab}</span>${h}</span>`).join('');
    const ready = F.ready(m).map(d => { const c = convOf(m, d.conv); return `<a class="rrow" data-go="design:${d.id}" data-row="${d.id}">${miniDesign(d, 26)}<b>${d.nm}</b><span>${d.parts.filter(q => q.st === 'mould').length} parts proposed${c ? ` by ${codeOf(c).name}` : ''}</span><i>Read it${A.ui('right', 13)}</i></a>`; }).join('');
    const since = m.far ? '' : `<a class="sincerow" data-do="since"><span class="lbl">Since ${W.SINCE.when}${dag}</span><span>${plain(m, W.SINCE.events[0].say)}</span><b>${W.SINCE.events.length - 1} more</b></a>`;
    const all = mode === 'all';
    return `<div class="list ${mode}"><div class="lhd"><button class="pfold on" data-do="list:off" title="Fold">${A.ui('down', 13)}<span class="lbl">Building now</span><b>${n}</b></button><i class="grow"></i><button data-do="list:${all ? 'now' : 'all'}" title="${all ? 'Only what is building' : 'Every conversation and its designs'} (l)">${all ? 'Fewer' : `All ${m.convos.length} conversations`}${A.ui(all ? 'left' : 'down', 13)}</button></div>
      ${ready ? `<div class="readys"><div class="lh">Ready to begin<b>${F.ready(m).length}</b></div>${ready}</div>` : ''}
      <div class="nows">${now.length ? now.map(x => nowRow(m, x)).join('') : '<p class="foot">Nothing is building.</p>'}</div>${since}
      ${all ? `<div class="rows"><div class="lh">Conversations<b>${m.convos.length}</b></div>${convs()}${loose.length ? `<div class="lh">Unattached<b>${loose.length}</b></div>${loose.map(row).join('')}` : ''}</div>
      <button class="shelf" data-do="find" title="Find landed work">${A.ui('find', 14)}<span>Landed and put away${dag}</span><b>${shelved.toLocaleString('en')}</b></button><div class="lf" title="The machines this project's work runs on">${hosts}</div>` : ''}</div>`;
  };

  // ------------------------------------------------------------------ a picture of the future: a parchment plate
  // Sepia ink on a light page, pinned at a tilt under a wax seal. Nothing live in this product is light or inked.
  const PEN = 'fill="none" stroke="#3b2a1a" stroke-linecap="round" stroke-linejoin="round"', INK = PEN + ' stroke-width="1.6"';
  const inkPart = (name, cx, cy, s) => `<g ${PEN} transform="translate(${cx - s / 2} ${cy - s / 2}) scale(${s / 48})" stroke-width="${(1.6 * 48) / s}">${A.PART[name]}</g>`;
  const hand = (x, y, t, cls = '') => `<text class="hand ${cls}" x="${x}" y="${y}">${t}</text>`;
  // Work with no interface: today beside the day it lands.
  function plateBehaviour() {
    const half = (x, head, lines, says) => `<text class="head" x="${x + 115}" y="22">${head}</text>` + [0, 1, 2].map(i => inkPart('flask', x + 62, 64 + i * 50, 30) + hand(x + 42, 69 + i * 50, 'epic ' + 'ABC'[i], 'end') + inkPart('towerO', x + 192, 64 + i * 50, 34)).join('') + inkPart('moon', x + 192, 67, 12) + lines + hand(x + 115, 212, says[0], 'mid') + hand(x + 115, 230, says[1], 'mid');
    return `<svg class="ink" viewBox="0 0 460 244">`
      + half(0, 'today', `<path ${INK} d="M78 64h92M78 114h30V74M78 164h44V74"/><path class="rub" d="M138 54l16 20M154 54l-16 20"/>${hand(224, 42, 'a host that fell behind', 'end')}`, ['one pass visits every epic,', 'so all three stop at the silent host'])
      + `<path ${INK} stroke-dasharray="2 6" d="M230 12v222"/>`
      + half(230, 'when this lands', `<path ${INK} d="M308 64h36"/>${inkPart('hourglass', 354, 64, 16)}<path ${INK} stroke-dasharray="3 4" d="M366 64h34"/><path ${INK} d="M308 114h92M391 107l9 7-9 7M308 164h92M391 157l9 7-9 7"/>`, ['only epic A waits, and it wakes', 'when its host answers']) + '</svg>';
  }
  // Work with an interface: the page it will draw, in ink, exactly as the contract has it.
  function plateHead() {
    const box = (x, y, w, h) => `<rect ${INK} x="${x}" y="${y}" width="${w}" height="${h}" rx="3"/>`;
    const meter = (x, y, lab) => `${hand(x, y, lab)}<path ${INK} d="M${x} ${y + 9}h44"/><path ${PEN} stroke-width="4" d="M${x} ${y + 9}h${lab.length * 4}"/>`;
    return `<svg class="ink" viewBox="0 0 460 292">` + box(10, 30, 440, 232) + `<path ${INK} d="M10 66h440M10 152h440"/>`
      + hand(24, 53, 'title') + `<path ${PEN} stroke-width="3" d="M62 49h170"/>`
      + hand(24, 92, 'machine') + box(24, 104, 104, 28) + hand(76, 123, 'vermissian', 'mid') + meter(148, 114, 'load') + meter(206, 114, 'memory')
      + hand(24, 178, 'account') + `<circle ${INK} cx="31" cy="204" r="6"/>` + box(44, 190, 172, 28) + hand(130, 209, 'the account · its group', 'mid') + box(392, 190, 48, 28) + hand(416, 209, 'pin', 'mid')
      + meter(24, 240, '5h') + meter(88, 240, '7d') + meter(152, 240, 'Fable')
      + `<path ${INK} d="M416 218v56"/>` + hand(450, 287, 'click: pin the directory', 'end') + '</svg>';
  }
  const plate = (kind, proposed) => `<figure class="plan"><figcaption><b>A picture of the future</b><span>not built yet · from the contract you ${proposed ? 'are offered' : 'accepted'}</span></figcaption>${kind === 'head' ? plateHead() : plateBehaviour()}<div class="waxseal"><span>not<br>built<br>yet</span></div></figure>`;
  const PICT = {
    three: 'towerO@13,27,22 cross@13,8,8 towerO@35,27,22 cross@35,8,8 towerO@57,27,22 cross@57,8,8 flask@85,26,22 arrowR@85,6,12',
    update: 'towerO@24,25,40 arrowDown@24,28,16 flask@70,26,26 cross@70,27,32', decline: 'scrollO@22,24,34 cross@23,23,11 arrowsLR@70,24,30',
    version: 'link@22,24,34 arrowR@48,24,14 link@74,24,34 spark@88,8,11', doc: 'book@48,24,42',
    meters: 'towerO@22,25,36 marks4@66,25,34', acct: 'coin@20,24,34 dots3@66,24,34', fallback: 'coin@18,24,30 cross@18,24,13 arrowR@48,24,15 coin@78,24,30',
    pinundo: 'pin@26,23,36 ouroboros@68,24,32', noread: 'towerO@28,25,38 moon@28,29,13 cross@70,24,18', money: 'coin@24,24,34 tag@72,24,32 cross@72,24,38',
  };
  // The Ask: the difference, the choices as the actions they start, the recommendation last. A click carries one out.
  const askBlock = (pid, ask, c) => `<section class="askp"><h4><b>${ask.q}${dag}</b><span>${A.sealSVG(c.code, 18)}asked by ${codeOf(c).name}</span></h4>
    <div class="diff"><div><span>${ask.a.when}</span><b>${ask.a.what}</b></div><div><span>${ask.b.when}</span><b>${ask.b.what}</b></div></div>
    <div class="choices">${ask.choices.map((ch, i) => `<div><button data-do="choose:${pid}:${i}">${ch.act}</button><p>${ch.then}</p></div>`).join('')}</div>
    <p class="rec"><b>${ask.rec[0]}</b> ${ask.rec[1]}</p></section>`;

  // A title, with the way to change it. His own title sticks until he hands it back to the model.
  const titled = (tag, id, text, x, edit) => (edit === id
    ? `<div class="retitle"><input class="inp" value="${text.replace(/"/g, '&quot;')}" aria-label="Its title"><button class="primary" data-do="titled:${id}">Save</button></div>`
    : `<${tag}>${text}${x.inv ? dag : ''}<button class="ren" data-do="retitle:${id}" title="${x.mine ? 'Your title' : 'Titled by a model'}">${x.mine ? 'yours · rename' : 'rename'}</button>${x.mine ? `<button class="ren" data-do="titled:${id}:" title="Let the model title it">hand back</button>` : ''}</${tag}>`);

  // ------------------------------------------------------------------ an opened part, an opened design
  // The engine's stages, in the order a part passes through them, and which roles work in each.
  const STAGES = [['Plan', ['planner']], ['Build', ['implementer']], ['Gates', ['gate', 'integrate']], ['Judge', ['judge']], ['Review', ['reviewer']], ['Release', ['release']]];
  // What is being done to a part right now: the step in plain words, who is doing it and where, the stage it is
  // in, and how far along. The engine's own record (planner turns, tasks) is one press down.
  const nowBlock = (m, d, p, w) => {
    const at = STAGES.findIndex(st => st[1].includes(p.holder)), c = convOf(m, d.conv);
    const rec = w.turns ? `<details class="eng"><summary>The engine’s record<span>${w.turns.length} planner turns · ${w.tasks.length} tasks</span></summary>
      <ol class="turns2">${w.turns.map(t => `<li><b>turn ${t[0]}</b><i class="t-${t[1]}">${t[1]}</i><span>${t[2]}</span></li>`).join('')}</ol>
      <ol class="tasks">${w.tasks.map((t, i) => `<li class="${i < p.tasks[0] ? 'done' : i === p.tasks[0] ? 'on' : ''}"><b>T${i + 1}</b><span>${t}</span><i>${i < p.tasks[0] ? 'done' : i === p.tasks[0] ? 'building' : 'waiting'}</i></li>`).join('')}</ol></details>` : '';
    return `<section class="nowb${orphan(p) ? ' stalled' : ''}"><div class="lbl">Now</div><b class="step">${F.stepOf(p)}</b><div class="who">${F.whoOf(p)}</div>
      <div class="stages">${STAGES.map((st, i) => `<span class="${i < at ? 'done' : i === at ? 'on' : ''}">${st[0]}</span>`).join('')}</div>${bars(p)}${hostBand(p.host)}${rec}
      ${orphan(p) ? `<div class="row2"><span class="hint"><span>${c ? `${codeOf(c).name} was told.${dag}` : ''}</span></span><button class="quietb" data-do="beat:${p.id}:planner">Hand it to the planner</button></div>` : ''}</section>`;
  };
  // What a part or design is linked to, at the top of its pane: the conversation that steers it, with its code,
  // state and title. One click opens that conversation in the other pane. A design with none offers to start one.
  // The mark the two panes share when what is open at the left is steered by the conversation open at the right.
  const mk = words => `<span class="mk">${A.ui('link', 13, 2.2)}${words}</span>`;
  // open: the conversation open at the right, if one is. With none, the row offers to open its conversation. With
  // its own conversation open, the two panes match: the row is lit in that conversation's colour and carries the
  // shared mark. With another open, nothing is lit, and the row offers to open its own in that one's place.
  const steeredBy = (m, d, about, open) => {
    const c = convOf(m, d.conv);
    if (!c) return `<div class="link none"><span class="lbl">No conversation steers it</span><button class="primary" data-do="begin:${d.id}">Start a conversation about this</button></div>`;
    const k = codeOf(c), match = open === c.id, other = open && !match;
    return `<a class="link${match ? ' match' : other ? ' other' : ''}" data-go="conv:${c.id}" data-row="${c.id}" style="--h:${k.hue}"><span class="lbl">Steered by</span>${A.sealSVG(c.code, 30)}<span class="lt"><em>${k.name}</em><i>${c.state === 'failed' ? 'could not start' : c.state}</i><b>${c.title}</b></span><button class="go ask" data-do="askabout:${c.id}:${about}" title="${match ? 'Attach this to what you say' : `Open ${k.name} with this attached to what you say`}">Ask about this</button>${match ? mk('open on the right') : `<span class="go">${other ? `Open ${k.name} instead` : 'Open'}${A.ui('right', 14)}</span>`}</a>`;
  };
  // A pane is one column at every width: its head across the top (what it is, what it is linked to, its
  // description), then its content underneath.
  const pane = (cls, bar, head, body) => `<div class="pane work ${cls}"><div class="phd">${bar}<button class="x" data-do="closeleft" title="Close (Esc)">${A.ui('close', 18)}</button></div><div class="whead">${head}</div>${body.trim() ? `<div class="wbody">${body}</div>` : ''}</div>`;
  P.work = (m, pid, edit, open) => {
    const { d, p } = F.partOf(m, pid), c = convOf(m, d.conv), w = W.WORK[pid] || {}, ask = F.askOf(p), card = p.st === 'mould' && W.ACCEPT.card[pid];
    const stand = p.st === 'mould' ? `Proposed on ${W.ACCEPT.when}.` : p.st === 'tarnish' ? `${p.failed}${dag}` : p.st === 'gold' ? `Landed${p.tag ? ' as ' + p.tag : ''}.` : !live(p) && after(p) ? `Starts after ${after(p)}.` : '';
    const next = !live(p) ? [] : p.holder === 'release' ? [['What is next', 'It lands when the release is tagged.']] : [['What is next', w.next], ['What would bring it to you', w.brings && w.brings + (w.bringsInv ? dag : '')]].filter(r => r[1]);
    const head = `<div class="wh"><div class="big st-${p.st}" data-fly="${p.id}">${A.sigilSVG(p.sig, 54)}</div><div><div class="kick st-${p.st}">${orphan(p) ? `Stalled${dag}` : stKick[p.st]}</div>${titled('h2', p.id, p.nm, p, edit)}</div></div>
      ${steeredBy(m, d, p.id, open)}${stand ? `<p class="stand">${stand}</p>` : ''}<p class="lede">${p.why}</p>${p.real && p.real !== p.nm && p.real !== p.why ? `<p class="named">Named: ${p.real}</p>` : ''}`;
    const body = `${ask ? askBlock(pid, ask, c) : ''}${live(p) ? nowBlock(m, d, p, w) : ''}
      ${next.length ? `<dl>${next.map(r => `<div><dt>${r[0]}</dt><dd>${r[1]}</dd></div>`).join('')}</dl>` : ''}`
      + (card ? `<section class="gets"><h4 class="sec">What gets built</h4><ul>${card.map(t => `<li>${t}</li>`).join('')}</ul></section>${w.plate ? plate(w.plate, true) : ''}` : '')
      + (w.says ? `<h4 class="sec">The contract</h4>${w.says.map(t => `<p>${t}</p>`).join('')}<div class="why"><span>why</span>${w.why}</div>${card ? '' : plate(w.plate)}
      <section class="proofs"><h4>How you will know<span>${w.proofs.length} requirements</span></h4><div class="pr2">${w.proofs.map((q, i) => `<div class="pf"><span class="num">R${i + 1}</span><svg class="pict" width="96" height="48" viewBox="0 0 96 48" style="--w:1.6"><g class="sgk">${A.sigil(PICT[q.pic])}</g></svg><p>${q.say}</p><span class="pst">${A.ui('knot', 12)}not proven yet</span></div>`).join('')}</div></section>` : '');
    return pane(`st-${p.st}`, `<a class="backrow" data-go="design:${d.id}" data-row="${d.id}">${A.ui('left', 14)}${d.nm}</a>`, head, body);
  };
  // An opened design, at the left: what it is and which conversation steers it; then its parts in start order with
  // what each is doing, or, for a proposal, one button that starts them all and what each part builds.
  P.design = (m, did, edit, open) => {
    const d = m.designs.find(x => x.id === did), st = F.stateOf(d), g = d.parts.filter(q => q.st === 'gold').length, order = [...d.parts].sort((a, b) => a.tier - b.tier || a.rel[1] - b.rel[1]);
    const offer = d.parts.filter(q => q.st === 'mould').length, building = d.parts.some(q => q.st === 'quick');
    const gets = offer ? `<button class="primary beginb" data-do="accept">Let’s begin<span>starts all ${offer}</span></button><section class="gets all"><h4 class="sec">What gets built<span>${offer} parts, in start order</span></h4>${order.map((q, i) => `<a class="get" data-row="${q.id}" data-go="epic:${q.id}"><span class="num">${i + 1}</span><b>${q.nm}</b><ul>${(W.ACCEPT.card[q.id] || []).map(t => `<li>${t}</li>`).join('')}</ul></a>${(W.WORK[q.id] || {}).plate ? plate(W.WORK[q.id].plate, true) : ''}`).join('')}</section>` : '';
    const rows = d.parts.length ? `<section class="parts"><h4 class="sec">Its parts<span>in start order</span></h4>${order.map(q => `<a class="pr st-${q.st}${orphan(q) ? ' stalled' : ''}" data-row="${q.id}" data-go="epic:${q.id}">${miniAtom(q)}<b>${q.nm}${q.inv ? dag : ''}</b><i>${partSays(q)}</i>${live(q) ? `<em>${F.whoOf(q)} · ${F.progOf(q)}</em>` : ''}</a>`).join('')}</section>` : '';
    const stand = offer ? `Proposed on ${W.ACCEPT.when}.` : !d.parts.length ? `No contract yet${d.shaping ? `: ${d.shaping}` : ''}.` : g === d.parts.length ? `All ${g} parts landed${d.fresh ? ' ' + d.fresh : ''}.` : `${g} of ${d.parts.length} parts landed.`;
    const head = `<div class="wh"><div class="big des" data-fly="${d.id}">${miniDesign(d, 58)}</div><div><div class="kick st-${st === 'gold' ? 'gold' : building ? 'quick' : 'lead'}">${offer ? 'A proposal · ready to begin' : `A design · ${!d.parts.length ? 'shaping' : st === 'gold' ? 'landed' : building ? 'building' : 'not building'}`}</div>${titled('h2', d.id, d.nm, d, edit)}</div></div>
      ${steeredBy(m, d, d.id, open)}<p class="stand">${stand}</p><p class="lede">${d.why}</p>${d.real && d.real !== d.nm && d.real !== d.why ? `<p class="named">Named: ${d.real}</p>` : ''}`;
    return pane(`dsn st-${st}`, '<i></i>', head, gets || rows);
  };

  // ------------------------------------------------------------------ the conversation
  // Markdown, as a reply writes it: paragraphs, headings, lists, tables, bold, emphasis and inline code. A piece
  // named {id} is drawn as that piece.
  const esc = t => t.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
  const inline = (m, t) => fill(m, esc(t)).replace(/`([^`]+)`/g, '<code>$1</code>').replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>').replace(/\*([^*]+)\*/g, '<em>$1</em>');
  const md = (m, text) => text.split(/\n\n+/).map(block => {
    const lines = block.split('\n'), out = [];
    for (let i = 0; i < lines.length;) {
      const l = lines[i], run = re => { const got = []; while (i < lines.length && re.test(lines[i])) got.push(lines[i++]); return got; };
      if (/^#+ /.test(l)) { out.push(`<h5>${inline(m, l.replace(/^#+ /, ''))}</h5>`); i++; }
      else if (/^\|/.test(l)) { const rows = run(/^\|/).filter(r => !/^\|[-| ]+\|$/.test(r)).map(r => r.split('|').slice(1, -1)); out.push(`<table>${rows.map((r, n) => `<tr>${r.map(c => `<t${n ? 'd' : 'h'}>${inline(m, c.trim())}</t${n ? 'd' : 'h'}>`).join('')}</tr>`).join('')}</table>`); }
      else if (/^- /.test(l)) out.push(`<ul>${run(/^- /).map(r => `<li>${inline(m, r.slice(2))}</li>`).join('')}</ul>`);
      else if (/^\d+\. /.test(l)) out.push(`<ol>${run(/^\d+\. /).map(r => `<li>${inline(m, r.replace(/^\d+\. /, ''))}</li>`).join('')}</ol>`);
      else out.push(`<p>${inline(m, run(/^(?!#+ |\||- |\d+\. )/).join(' '))}</p>`);
    }
    return out.join('');
  }).join('');
  // Code, in the system's syntax colours: comments, strings, numbers, keywords, calls and types.
  const KEYS = new Set('func return if else for range switch case default package import var const type struct interface nil true false defer go map chan break continue'.split(' '));
  const syntax = t => esc(t).replace(/(\/\/.*$)|(&quot;(?:[^&]|&(?!quot;))*&quot;|`[^`]*`)|\b(\d+)\b|\b([A-Za-z_]\w*)(?=\()|\b([A-Za-z_]\w*)\b/gm, (all, com, str, num, fn, word) => (com ? `<span class="y-c">${com}</span>` : str ? `<span class="y-s">${str}</span>` : num ? `<span class="y-n">${num}</span>` : fn ? (KEYS.has(fn) ? `<span class="y-k">${fn}</span>` : `<span class="y-f">${fn}</span>`) : KEYS.has(word) ? `<span class="y-k">${word}</span>` : /^[A-Z]/.test(word) ? `<span class="y-t">${word}</span>` : word));
  // The kinds of tool, each with its icon and its series colour: search, change, run, read, delegate; else the engine's.
  const KIND = { Bash: ['shell', 3], Read: ['doc', 4], Edit: ['edit', 2], Write: ['edit', 2], Grep: ['find', 1], Glob: ['find', 1], ToolSearch: ['find', 1], Agent: ['agent', 5] };
  // One tool call, as a line: its icon, its tool, its input; what it added and removed; a cross if it failed; that it
  // is running. A call with a result opens to it. A long result shows its first lines and offers the rest.
  const toolLine = (m, it, key, open, all) => {
    const [icon, series] = KIND[it.tool] || ['gear', 0], opens = it.result !== undefined || it.diff;
    const end = `${it.add !== undefined ? `<span class="pm"><b class="plus">+${it.add}</b> <b class="minus">−${it.rem}</b></span>` : ''}${it.err ? '<span class="fail">✗</span>' : ''}${it.running ? '<span class="rmark">running</span>' : ''}${it.done ? `<span class="dmark">finished · ${it.done}</span>` : ''}`;
    const line = `<${opens ? `button data-do="unfold:${key}" aria-expanded="${!!open}"` : 'div'} class="line tool k${series}${it.running ? ' running' : ''}${it.err ? ' err' : ''}">${A.ui(icon, 14, 1.8)}<b>${it.tool}</b>${it.who ? `<em>${it.who}</em>` : ''}<span class="in">${esc(it.input)}</span>${end}${opens ? A.ui(open ? 'down' : 'right', 12) : ''}</${opens ? 'button' : 'div'}>`;
    if (!opens || !open) return line;
    if (it.diff) return `${line}<pre class="opened dif">${it.diff.map(([sign, l]) => `<span class="d${sign === '+' ? 'a' : sign === '-' ? 'r' : 'c'}"><i>${sign}</i>${it.code ? syntax(l) : esc(l)}</span>`).join('')}</pre>`;
    const lines = it.result.split('\n'), clip = it.clip || 12, cut = lines.length > clip && !all, shown = (cut ? lines.slice(0, clip) : lines).join('\n');
    return `${line}<pre class="opened${it.err ? ' err' : ''}${it.code ? ' src' : ''}">${it.code ? syntax(shown) : esc(shown)}</pre>${lines.length > clip ? `<button class="allb" data-do="showall:${key}">${cut ? `Show all ${lines.length} lines` : 'Show less'}${A.ui(cut ? 'down' : 'left', 12)}</button>` : ''}`;
  };
  // What was said, one row each: the time in the gutter, then the item. Three or more calls in a row are one run
  // line that opens to a line per call. o.open and o.all hold what he has opened and shown in full.
  const count = calls => Object.entries(calls.reduce((n, c) => ({ ...n, [c.tool]: (n[c.tool] || 0) + 1 }), {})).map(([t, n]) => `${t} ${n}`).join(' · ');
  const row = (m, t, i, o) => {
    const key = `${o.cid}:${i}`, open = k => (k in o.open ? o.open[k] : undefined), gut = `<span class="gut">${t.t || ''}</span>`;
    const it = t.k ? t : t.who === 'you' ? { k: 'you', text: t.text, inv: t.inv } : t.who === 'tool' ? { k: 'tool', tool: t.text.split(' · ')[0], input: t.text.split(' · ').slice(1).join(' · ') } : { k: 'reply', md: t.text, strip: t.strip, inv: t.inv };
    if (it.k === 'day') return `<div class="t rule"><span>${it.text}</span></div>`;
    if (it.k === 'new') return '<div class="t rule new"><span>new since you looked</span></div>';
    if (it.k === 'you') return `<div class="t" data-turn="${i}">${gut}<div class="block you"><div class="bh">${it.phone ? `<span class="from" tabindex="0" data-tip="from your phone" aria-label="from your phone">${A.ui('phone', 14, 1.8)}</span>` : A.ui('person', 14, 1.8)}<b>YOU</b></div><p>${esc(it.text)}${it.inv ? dag : ''}</p></div></div>`;
    // a question the conversation asks: its options as buttons, each with its key. It is the conversation's own
    // and is drawn calm, in the conversation's colour; it is not a thing that needs him.
    if (it.k === 'ask') return `<div class="t">${gut}<div class="block asks"><div class="bh">${A.sealSVG(convOf(m, o.cid).code, 16)}<b>ASKS</b></div><p>${esc(it.q)}${it.inv ? dag : ''}</p><div class="opts">${it.options.map((op, n) => `<button data-do="reply:${o.cid}:${n}"><kbd>${n + 1}</kbd><span><b>${op[0]}</b>${op[1] ? `<i>${op[1]}</i>` : ''}</span></button>`).join('')}</div></div></div>`;
    if (it.k === 'think') return `<div class="t">${gut}<div class="line thinking">${A.ui('think', 12)}thinking</div></div>`;
    if (it.k === 'tool') return `<div class="t">${gut}<div class="body">${toolLine(m, it, key, open(key) ?? it.open, o.all[key])}</div></div>`;
    if (it.k === 'run') { const shown = open(key) ?? it.open, live = it.calls.some(c => c.running); return `<div class="t">${gut}<div class="body"><button class="line run${live ? ' running' : ''}" data-do="unfold:${key}" aria-expanded="${!!shown}"><b>${it.calls.length} tool calls</b><span class="in">${count(it.calls)}</span>${live ? '<span class="rmark">running</span>' : ''}<span class="trail">${it.calls.map(c => `<i class="${c.err ? 'failed' : c.running ? 'running' : 'ok'}"></i>`).join('')}</span>${A.ui(shown ? 'down' : 'right', 12)}</button>${shown ? `<div class="calls">${it.calls.map((c, n) => toolLine(m, c, `${key}.${n}`, open(`${key}.${n}`) ?? c.open, o.all[`${key}.${n}`])).join('')}</div>` : ''}</div></div>`; }
    return `<div class="t" data-turn="${i}">${gut}<div class="reply${it.live ? ' live' : ''}">${it.strip ? `<div class="strip">${it.strip.map(id => chip(m, id)).join('')}</div>` : ''}${md(m, it.md).replace(/<\/p>$/, `${it.inv ? dag : ''}${it.live ? '<i class="caret"></i>' : ''}</p>`)}</div></div>`;
  };
  // A conversation, at the right. Its head, on its own ground: the title row with what it is doing now, Find and More;
  // what it steers; its description; the machine band; the account band. Folded, all under the title row closes up, and
  // the row gains the context, what it steers and any meter gone red. Under the head, what was said; then what runs under it,
  // its state, and the composer. o: about (a piece he asked about), turns, edit, fold, more, open, all.
  P.talk = (m, cid, o) => {
    const c = convOf(m, cid), k = codeOf(c), h = W.HEADS[cid] || W.HEADS[''], working = c.state === 'working', wait = m.needs.find(w => w.conv === cid);
    const turns = o.turns || (wait ? W.NEEDS.talk : W.TRANSCRIPT[cid]) || [], say = c.state === 'failed' ? 'could not start' : c.state;
    const steers = m.designs.filter(d => d.conv === cid), ref = o.about && (F.partOf(m, o.about) || { p: m.designs.find(d => d.id === o.about) }).p;
    // o.left: what is open at the left, as { did, part }. Its design's block is the match: lit, with the shared mark.
    const links = steers.length ? `<div class="links"><span class="lbl">Steers</span>${steers.map(d => { const match = o.left && o.left.did === d.id; return `<a class="link ds st-${F.stateOf(d)}${match ? ' match' : ''}" data-go="design:${d.id}" data-row="${d.id}">${miniDesign(d, 26)}<span class="lt"><b>${d.nm}${d.inv ? dag : ''}</b><i>${listSays(d) || 'shaping'}</i></span>${match ? mk(o.left.part ? 'its part is open on the left' : 'open on the left') : `<span class="go">Open${A.ui('left', 14)}</span>`}</a>`; }).join('')}</div>` : '';
    const menu = o.more ? `<div class="hmenu card" role="menu">${[['Open in a new window', ''], ['Find in this conversation', '/', 'find'], [o.fold ? 'Unfurl the header' : 'Fold the header', 'M', 'foldhead'], ['Mark seen', 'x'], ['Archive', ''], ['Keys', '?', 'help']].map(([t, key, act]) => `<button role="menuitem" data-do="${act || 'more'}">${t}${key ? `<kbd>${key}</kbd>` : ''}</button>`).join('')}</div>` : '';
    const runs = working && h.runs ? `<div class="alines">${h.runs.map(r => `<div class="aline">${A.ui('agent', 14, 1.8)}<b>${r.who}</b><span>${r.what}</span><i>${r.clock}</i>${A.ui('right', 12)}</div>`).join('')}</div>` : '';
    // In the row the head folds to: the context; "steers N", lit with the shared mark when the pane at the left is
    // one of them; and a red chip for each meter that has gone red. They show only while it is folded.
    const matched = o.left && steers.some(d => d.id === o.left.did);
    const compact = `<span class="compact">${context(cid, true)}${steers.length ? `<span class="schip${matched ? ' match' : ''}" title="${matched ? 'What is open on the left is one of them' : steers.map(d => d.nm).join(' · ')}">${matched ? A.ui('link', 12, 2.2) : ''}steers ${steers.length}</span>` : ''}${c.state === 'failed' ? '' : P.readings(c.host).map((r, i) => `<span class="rchip" data-red="${c.host}:${i}"${r.level === ' crit' ? '' : ' hidden'}>${r.name} <b>${r.text}</b></span>`).join('')}</span>`;
    return `<div class="pane talk${o.fold ? ' folded' : ''}${o.narrow ? ' slim' : ''}${working ? ' working' : ''}" style="--h:${k.hue}">
      <div class="chead">
        <div class="crow"><div class="sealwrap" data-fly="${c.id}">${A.sealSVG(c.code, 44)}<i class="spin"></i></div>
          <div class="tt"><div class="code"><span class="cs"><b>${k.name}${dag}</b><span class="st s-${c.state}">${say}${working ? '<i class="dots"><s></s><s></s><s></s></i>' : ''}</span></span><span class="cd">${working && h.doing ? `<span class="doing">${h.doing}</span>` : ''}<span class="place" title="Its directory">~/Personal/orrery</span></span></div>${titled('h3', c.id, c.title, c, o.edit)}</div>
          ${compact}
          <div class="acts"><button class="hbtn chev" data-do="foldhead" title="Fold or unfurl the header (M)" aria-expanded="${!o.fold}">${A.ui('down', 16)}</button><button class="hbtn" data-do="find" title="Find in this conversation">${A.ui('find', 14)}Find<kbd>/</kbd></button><button class="hbtn${o.more ? ' on' : ''}" data-do="more" title="More: a new window, fold the header, archive, keys" aria-expanded="${!!o.more}">${A.ui('more', 16, 3)}More</button><button class="x" data-do="closeright" title="Close (Esc)">${A.ui('close', 18)}</button>${menu}</div></div>
        ${c.state === 'failed' ? `<p class="note" role="alert">It couldn’t start: ${c.host} didn’t respond.</p>` : ''}
        <div class="cfull">${links}<p class="about">${c.now}${c.label !== c.title ? `<span>Named: ${c.label}</span>` : ''}</p>${hostBand(c.host, c.state === 'failed')}${accountBand(cid)}</div>
      </div>
      <div class="turns">${turns.map((t, i) => row(m, t, i, { cid, open: o.open, all: o.all })).join('')}</div>
      <footer>${runs}${wait ? `<a class="waitband" data-go="epic:${wait.part}"><span><b>${wait.q}${dag}</b></span><i>Answer${A.ui('right', 14, 2.4)}</i></a>` : ''}
        ${working ? `<div class="sline"><i class="dotl"></i><span>working</span><button class="quietb" title="Stop this turn (Esc)">Interrupt<kbd>Esc</kbd></button></div>` : ''}
        <div class="composer">${ref ? `<span class="ref"><i>About</i>${A.sigilSVG(ref.sig, 16)}<b>${ref.nm}</b><button data-do="unabout" title="Remove" aria-label="Remove what this is about">${A.ui('close', 12)}</button></span>` : ''}<input class="ph" placeholder="Say something to ${k.name}" value="${esc(o.draft || '')}" aria-label="Say something to ${k.name}"><button class="send" title="Send (Enter)">${A.ui('send', 16, 2.4)}</button></div></footer>
    </div>`;
  };

  // ------------------------------------------------------------------ over the field
  // What a piece says for itself while the pointer rests on it: what it is, and how it stands. Content only: the
  // gestures are said once, in help.
  const says = (m, kind, id) => {
    if (kind === 'centre') return `<div class="tk">Orrery</div><b>What changed since you last looked</b>`;
    if (kind === 'seal') { const c = convOf(m, id), k = codeOf(c); return `<div class="tk"><em>${k.name}</em> · ${c.state === 'failed' ? 'could not start' : c.state} · on ${c.host}</div><b>${c.title}</b><p>${c.now}</p>`; }
    if (kind === 'knot') return '';
    if (kind === 'design') { const d = m.designs.find(x => x.id === id), line = F.lineOf(d) || (d.parts.length ? 'landed' : ''); return `<div class="tk">a design${line ? ' · ' + line : ''}</div><b>${d.nm}</b>${d.why ? `<p>${d.why}</p>` : ''}${d.parts.length ? `<div class="pips">${d.parts.map(p => `<i class="st-${p.st}"></i>`).join('')}</div>` : ''}`; }
    const { d, p } = F.partOf(m, id);
    return `<div class="tk st-${p.st}">${orphan(p) ? `Stalled${dag}` : stKick[p.st]} · part of ${d.nm}</div><b>${p.nm}</b>${live(p) ? `<p class="step">${F.stepOf(p)}</p><p class="named">${F.whoOf(p)}</p>${bars(p)}` : `${p.why ? `<p>${p.why}</p>` : ''}${p.st === 'gold' || after(p) ? `<p class="named">${partSays(p)}</p>` : ''}`}`;
  };
  P.tip = (m, kind, id) => `<div class="tip"${kind === 'seal' ? ` style="--h:${codeOf(convOf(m, id)).hue}"` : ''}>${says(m, kind, id)}</div>`;
  // Creating from empty field. First two choices, beside a dotted line to the nearest conversation: ask that
  // conversation for a design here, or start a new conversation here. Then one line of what he wants, from which a
  // model drafts a title and a description. He may edit both. Nothing is created without both.
  P.create = (m, o) => {
    const c = convOf(m, o.cid), k = codeOf(c), conv = o.mode === 'conv';
    if (!o.mode) return `<div class="pop card choose"><button data-do="popmode:design" style="--h:${k.hue}">${A.sealSVG(c.code, 26)}<span>Ask ${k.name} for a design here</span></button><button data-do="popmode:conv"><i class="plus">${A.ui('plus', 16)}</i><span>Start a new conversation here</span></button></div>`;
    const seal = x => x + (o.hue === null ? '' : '@' + o.hue);
    const pick = conv ? `<div class="picks"><span class="lbl">symbol</span><button class="any${o.sym ? '' : ' on'}" data-do="sym:" title="Random">${A.ui('dice', 16, 1.8)}</button>${o.codes.map(x => `<button class="${o.sym === x ? 'on' : ''}" data-do="sym:${x}" title="${A.code(x).name}">${A.sealSVG(seal(x), 26)}</button>`).join('')}</div>
      <div class="picks"><span class="lbl">colour</span><button class="any${o.hue === null ? ' on' : ''}" data-do="hue:" title="Random">${A.ui('dice', 16, 1.8)}</button>${A.HUES.map((h, i) => `<button class="sw${o.hue === i ? ' on' : ''}" data-do="hue:${i}" style="--h:${h}" title="Colour ${i + 1}"><i></i></button>`).join('')}</div>` : '';
    const need = v => (v.trim() ? '' : ' need'), ok = o.title.trim() && o.desc.trim();
    const draft = o.step === 'draft' ? `<label><span class="lbl">Title</span><input class="inp ti${need(o.title)}" placeholder="Required" value="${esc(o.title)}"></label>
      <label><span class="lbl">Description</span><textarea class="inp de${need(o.desc)}" rows="3" placeholder="Required: what it is and why">${esc(o.desc)}</textarea></label>` : '';
    return `<div class="pop card make"><div class="lbl">${conv ? (o.about ? 'A conversation for this design' : 'A new conversation') : `A design, asked of <em style="color:${k.hue}">${k.name}</em>`}</div>${pick}
      ${o.about ? '' : `<input class="inp ask" placeholder="${conv ? 'What is it about?' : 'What should it build?'}" value="${esc(o.text)}">`}${draft}
      <div class="row2">${o.step === 'draft' ? `<span class="hint">drafted by ${conv ? 'Haiku' : k.name}${dag}</span><button class="primary" data-do="create"${ok ? '' : ' disabled'}>${conv ? 'Start' : 'Create'}</button>` : `<i class="grow"></i><button class="primary" data-do="draft"${o.text.trim() ? '' : ' disabled'}>Draft</button>`}</div></div>`;
  };
  // The centre answers: what changed since he last looked, replayed on the plate, then told. Each piece named lights.
  P.since = m => `<div class="since card"><div class="lbl">Since you last looked · ${W.SINCE.when}${dag}</div>${W.SINCE.events.map((e, i) => `<p data-row="${e.id}" data-turn="${i}">${fill(m, e.say)}</p>`).join('')}</div>`;
  // The finder: every conversation, design and part by name, and landed work that has been put away.
  P.found = (m, q) => {
    const has = s => s.toLowerCase().includes(q.toLowerCase()), rows = [];
    if (!q) return '';
    // a row: the piece and its title whole, then as much of its description as fits
    const row = (id, text, what, title) => rows.push(`<a class="fr" data-go="${goOf(m, id)}"><span class="fw">${chip(m, id, 'span')}${title ? `<b>${title}</b>` : ''}</span><span>${text}</span><i>${what}</i></a>`);
    for (const c of m.convos) if (has(c.title) || has(c.label) || has(codeOf(c).name)) row(c.id, c.now, 'a conversation', c.title);
    const says = x => has(x.nm) || has(x.why) || has(x.real || '');
    for (const d of m.designs) { if (says(d)) row(d.id, d.why, 'a design'); else for (const q of d.parts) if (says(q)) row(q.id, q.why, 'a part'); }
    for (const r of m.shelf) if (has(W.TITLES[r.id]) || has(r.title)) rows.push(`<a class="fr away"><svg class="ma st-gold" width="26" height="28" viewBox="-13 -14 26 28"><path class="pl" d="${F.hex(0, 0, 12.5)}"/>${A.sigilG(A.sigilFor(r.title), 15, 1.1)}</svg><span>${W.TITLES[r.id]}</span><i>landed${r.parts[0] && r.parts[0].tag ? ' as ' + r.parts[0].tag : ''} · put away${dag}</i></a>`);
    return rows.slice(0, 8).join('') + (rows.length > 8 ? `<p class="foot">${rows.length - 8} more</p>` : rows.length ? '' : '<p class="foot">Nothing found.</p>');
  };
  P.find = (m, q) => `<div class="find card"><div class="frow">${A.ui('find', 18)}<input class="inp" placeholder="A title, a description or a code" value="${q}"></div><div class="res">${P.found(m, q)}</div></div>`;
  // A piece's menu: everything a drag does, without dragging.
  P.menu = (m, kind, id, tying) => {
    const d = kind === 'design' && m.designs.find(x => x.id === id), c = d ? convOf(m, d.conv) : convOf(m, id), name = d ? d.nm : kind === 'seal' ? codeOf(c).name : F.partOf(m, id).p.nm;
    if (tying) return `<div class="menu card" role="menu"><div class="lbl">Tie ${name} to</div>${m.convos.filter(x => x.id !== d.conv).map(x => `<button role="menuitem" data-do="tieask:${id}:${x.id}">${A.sealSVG(x.code, 22)}<span>${x.title}</span><i>${codeOf(x).name}</i></button>`).join('')}</div>`;
    return `<div class="menu card" role="menu"><div class="lbl">${name}</div><button role="menuitem" data-do="open:${kind}:${id}">${A.ui('right', 15)}Open</button>${kind === 'part' ? '' : `<button role="menuitem" data-do="move:${kind}:${id}">${A.ui('move', 15)}Move with the arrow keys</button>`}${d ? `<button role="menuitem" data-do="tieto:${id}">${A.ui('knot', 15)}Tie to…</button>${c ? `<button role="menuitem" data-do="untie:${id}">${A.ui('close', 15)}Untie from ${codeOf(c).name}</button>` : ''}` : ''}</div>`;
  };
  // Tying says what moves before it moves anything.
  P.confirm = (m, did, cid) => {
    const d = m.designs.find(x => x.id === did), to = codeOf(convOf(m, cid)), from = d.conv && codeOf(convOf(m, d.conv)), run = d.parts.filter(p => p.st === 'quick' || p.st === 'wait');
    return `<div class="confirm card" style="--h:${to.hue}"><b>Tie “${d.nm}” to ${to.name}?</b><p>${to.name} will steer it${run.length ? `, including ${run.map(p => `“${p.nm}”`).join(' and ')}, which ${run.length > 1 ? 'are' : 'is'} building` : ''}.${from ? ` ${from.name} keeps its other work.` : ''}</p><div class="row2"><button class="quietb" data-do="cancel">${from ? `Leave it with ${from.name}` : 'Leave it'}</button><button class="primary" data-do="tieyes">Tie it to ${to.name}</button></div></div>`;
  };
  // A cluster's name, touched: rename it, recolour it, or give the naming back to the model. For those who want
  // to file things by hand, pieces can be added to it from here: each is set down inside it.
  P.cmenu = (m, k, adding) => {
    if (adding) { const out = [...m.convos.filter(c => !k.has.has(c.id)).map(c => [c.id, A.sealSVG(c.code, 22), c.title, codeOf(c).name]), ...m.designs.filter(d => !d.conv && !k.has.has(d.id)).map(d => [d.id, miniDesign(d, 22), d.nm, 'unattached'])]; return `<div class="menu card" role="menu"><div class="lbl">Add to ${k.name}</div>${out.map(o => `<button role="menuitem" data-do="cadd:${k.key}:${o[0]}">${o[1]}<span>${o[2]}</span><i>${o[3]}</i></button>`).join('')}</div>`; }
    return `<div class="cmenu card" style="--h:${k.hue}"><div class="lbl">A cluster · ${k.mine.name ? 'named by you' : `named by Haiku${dag}`}</div><input class="inp" value="${k.name.replace(/<.*$/, '')}" aria-label="Its name"><div class="swatches">${W.CLUSTER_HUES.map(h => `<button class="${h === k.hue ? 'on' : ''}" style="--h:${h}" data-do="chue:${k.key}:${h}" title="Its colour"></button>`).join('')}</div><div class="row2"><button class="quietb" data-do="cpick:${k.key}">${A.ui('plus', 14)}Add a piece…</button>${k.mine.name ? `<button class="quietb" data-do="cname:${k.key}:">Let Haiku name it</button>` : ''}<button class="primary" data-do="cname:${k.key}">Rename</button></div></div>`;
  };
  // What Reorganize proposes, at the left while he decides. Nothing has moved: each proposal is drawn in
  // the field as ghosts and a dashed border, and is his to accept or skip.
  P.reorg = (m, open) => `<div class="pane reorg"><div class="ph"><span class="lbl">Reorganize</span><span class="cnt">proposed by Haiku${dag}</span></div>${open.length ? open.map(r => `<section data-row="${Object.keys(r.moves)[0]}"><b>${r.name}</b><p>${r.why}</p><i>Moves ${Object.keys(r.moves).map(id => (convOf(m, id) ? codeOf(convOf(m, id)).name : m.designs.find(d => d.id === id).nm)).join(' and ')}.</i><div class="row2"><button class="quietb" data-do="rskip:${r.id}">Skip</button><button class="primary" data-do="raccept:${r.id}">Accept</button></div></section>`).join('') : '<p class="foot">Nothing more to suggest.</p>'}
    <div class="row2 end"><button class="quietb" data-do="rnone">${open.length ? 'None' : 'Done'}</button></div></div>`;
  P.toast = t => `<div class="toast">${A.ui('check', 15)}<span>${t}</span><button data-do="undo">${A.ui('undo', 14)}Undo</button><kbd>Ctrl Z</kbd></div>`;
  // A line of guidance over the field. low: at its foot, when the top of the field must stay in view (a piece is being moved).
  P.hud = (html, low) => `<div class="hud${low ? ' low' : ''}">${html}</div>`;
  // The machines lens: who runs what, and what is queued behind them.
  P.lens = (m, which) => {
    if (which === 'spend') return `<div class="lensbar"><b>Spend</b><span>per piece, today; not yet recorded per part${dag}</span></div>`;
    const runs = h => m.convos.filter(c => c.host === h).length + m.designs.flatMap(d => d.parts).filter(p => p.st === 'quick' && p.host === h).length, queued = m.designs.flatMap(d => d.parts).filter(p => p.queued).length;
    return `<div class="lensbar"><b>Machines</b>${Object.entries(W.HOSTS).map(([n, h]) => `<span><i style="background:${h.hue}"></i>${n} · ${runs(n)} run${h.m[0][1] >= 90 ? ` · <em class="crit">cpu ${h.m[0][1]}%</em>` : ''}</span>`).join('')}<span>${queued} queued${dag}</span></div>`;
  };
})();
