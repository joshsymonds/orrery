// Round 11, the alchemical field on a phone: everything that is not the field. The home list, a piece's
// card, the Ask, a proposal, a conversation and its lineage, what changed, finding, making, moving and tying, and
// the Android notification. Each returns HTML for app.js to place in a sheet, the conversation layer or the shade.
// V.H is the route home is at now (home, field, accept or scale) and V.W the width of the glass; app.js sets both
// before it draws.
(() => {
  const { A, W, K, F, B } = window;
  const V = (window.V = {});
  const dag = '<sup class="dag">†</sup>';
  const code = c => A.code(c.code);
  const esc = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;');

  // ------------------------------------------------------------------ small drawings
  // The interface icons the desk's set (A.ui) does not have.
  const ICON = {
    up: '<path d="M6 14.5l6-6 6 6"/>', whole: '<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/>',
    cluster: '<path d="M12 2.5l3.6 2.1v4.1L12 10.8 8.4 8.7V4.6zM6.6 12.4l3.6 2.1v4.1l-3.6 2.1L3 18.6v-4.1zM17.4 12.4l3.6 2.1v4.1l-3.6 2.1-3.6-2.1v-4.1z"/>', pen: '<path d="M4 20l1-4.2L16 4.8l3.2 3.2L8.2 19zM13.6 7.2l3.2 3.2"/>',
    lineage: '<circle cx="12" cy="5" r="2.5"/><path d="M12 7.5V12M6 19v-4h12v4"/><circle cx="6" cy="19" r="1.4"/><circle cx="18" cy="19" r="1.4"/>',
    box: '<path d="M4.5 9h15v10.5h-15zM3 4.5h18V9H3zM10 13h4"/>', help: '<circle cx="12" cy="12" r="9"/><path d="M9.6 9.6a2.5 2.5 0 1 1 3.7 2.2c-.8.5-1.3 1-1.3 2M12 17h.01"/>',
    spot: '<circle cx="12" cy="12" r="6.5"/><path d="M12 2.5v4M12 17.5v4M2.5 12h4M17.5 12h4"/><circle cx="12" cy="12" r="1.2"/>',
  };
  const ic = (name, size = 20, sw = 2) => (ICON[name] ? `<svg class="ic" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${sw}" stroke-linecap="round" stroke-linejoin="round">${ICON[name]}</svg>` : A.ui(name, size, sw));
  const miniAtom = (p, size = 28) => `<svg class="ma st-${p.st}${F.orphan(p) ? ' stalled' : ''}" width="${size}" height="${size}" viewBox="-14 -14 28 28" style="--warm:${F.warmth(p)}"><path class="pl" d="${F.hex(0, 0, 12.5)}"/>${A.sigilG(p.sig, 15, (1.1 * 28) / size)}</svg>`;
  const miniDesign = (d, size) => `<svg class="md st-${F.stateOf(d)}${d.conv ? '' : ' loose'}" width="${size}" height="${size}" viewBox="-22 -22 44 44"><circle class="bez" r="20.5"/>${F.rim(d, 18, 0.2)}${A.sigilG(d.sig, 24, (1.5 * 44) / size)}</svg>`;
  const mark = size => `<svg width="${size}" height="${size}" viewBox="-37 -37 74 74">${A.markG(36)}</svg>`;
  const swatch = (tint, size = 22) => `<svg class="sw" width="${size}" height="${size}" viewBox="-12 -12 24 24" style="--c:${tint}"><path d="${F.hex(0, 0, 10.5)}"/></svg>`;
  const htab = host => `<span class="htab">${W.HOSTS[host].tab}</span>`;
  const big = (hit, size) => (hit.kind === 'seal' ? A.sealSVG(hit.c.code, size) : hit.kind === 'design' ? miniDesign(hit.d, size) : `<span class="big st-${hit.p.st}" style="width:${size}px;height:${size}px;--warm:${F.warmth(hit.p)}">${A.sigilSVG(hit.p.sig, size * 0.72)}</span>`);

  // ------------------------------------------------------------------ words
  // The words for a state are the desk's (../alchemy/panels.js), so a piece says the same thing on both.
  const stKick = { gold: 'Landed', quick: 'Building', lead: 'Not started', wait: 'Needs you', mould: 'Proposed' };
  const says = c => (c.asks ? 'needs you' : c.state === 'failed' ? 'could not start' : c.state);
  // What a part that has not started is waiting for: the parts before it that have not landed.
  const after = p => p.all.filter(u => u.st !== 'gold').map(u => `“${u.nm}”`).join(' and ');
  // What a part's row says: what is being done to it, or the one fact its state needs.
  const partSays = p => (p.st === 'quick' ? F.stepOf(p) : p.st === 'gold' ? `landed${p.tag ? ' as ' + p.tag : ''}` : p.st === 'wait' ? '<i class="asks">needs you</i>' : p.st === 'mould' ? 'proposed' : after(p) ? `starts after ${after(p)}` : 'not started');
  // The same for a design, in the two or three words a row has room for.
  const listSays = d => {
    const n = d.parts.length, g = d.parts.filter(p => p.st === 'gold').length, b = d.parts.filter(p => p.st === 'quick' && !F.orphan(p)).length;
    return d.parts.some(p => p.st === 'wait') ? '<i class="asks">needs you</i>' : d.parts.some(p => p.st === 'mould') ? 'ready to begin' : !d.conv ? 'no conversation' : !n ? 'shaping' : g === n ? `<i class="gold">landed${d.fresh ? ' ' + d.fresh : ''}</i>` : b ? `<i class="run">${b} building</i>` : `${g} of ${n} landed`;
  };
  // How a part stands, and a design, as a sentence under its kind, where its kind does not already say it.
  const standOf = p => (p.st === 'mould' ? `Proposed on ${W.ACCEPT.when}.` : p.st === 'gold' ? `Landed${p.tag ? ' as ' + p.tag : ''}.` : p.st === 'lead' && after(p) ? `Starts after ${after(p)}.` : '');
  const designStand = d => {
    const n = d.parts.length, g = d.parts.filter(p => p.st === 'gold').length;
    return d.parts.some(p => p.st === 'wait') ? F.lineOf(d) : F.ready({ designs: [d] }).length ? `Proposed on ${W.ACCEPT.when}.` : !n ? (d.conv ? `No contract yet${d.shaping ? `: ${d.shaping}` : ''}.` : 'No contract and no conversation.') : g === n ? `${n > 1 ? `All ${g} parts` : 'Its one part'} landed${d.fresh ? ' ' + d.fresh : ''}.` : `${g} of ${n} part${n > 1 ? 's' : ''} landed.`;
  };
  // What kind of thing a design's card is, and how it stands in a word.
  const designKind = d => (F.ready({ designs: [d] }).length ? 'A proposal · ready to begin' : !d.conv ? 'A design' : `A design · ${!d.parts.length ? 'shaping' : F.stateOf(d) === 'gold' ? 'landed' : d.parts.some(p => p.st === 'quick') ? 'building' : 'not building'}`);
  // How far along a part being built is: two bars he can trust, tasks done and requirements proven.
  const bar = (name, n, of) => `<span><i>${name}</i><u><s style="width:${(100 * n) / of}%"></s></u><b>${n} of ${of}</b></span>`;
  const bars = p => `<span class="bars">${p.tasks[1] ? bar('tasks', ...p.tasks) : ''}${bar('proven', p.prog, p.of)}</span>`;

  // ------------------------------------------------------------------ meters
  // The desk's meters (../alchemy/panels.js), so a machine reads the same on both. A machine's four readings, in a
  // fixed order: cpu, memory, disk, net. Each takes its own series colour; at warn or crit its bar, trace and value
  // take the level's. A reading arrives every few seconds and the meter moves to it, so each keeps a trace of its
  // last readings. tick counts the readings that have arrived.
  let tick = 0;
  const level = v => (v >= 90 ? ' l-crit' : v >= 75 ? ' l-warn' : '');
  const wob = [6, 1.5, 0.2, 4];
  const seed = t => [...t].reduce((n, ch) => (n * 31 + ch.charCodeAt(0)) % 9973, 7);
  const at = (host, i, t) => { const [, v] = W.HOSTS[host].m[i], k = seed(host) + i * 17; return Math.max(1, Math.min(99, Math.round(v + wob[i] * (Math.sin((t + k) * 1.7) + 0.6 * Math.sin((t + k) * 0.61))))); };
  const trace = (host, i) => Array.from({ length: 20 }, (_, n) => `${n * 2.4},${(13 - (at(host, i, tick - 19 + n) / 100) * 12).toFixed(1)}`).join(' ');
  // What the meters of a host read now: for drawing them, and for moving the ones already drawn. num is the figure
  // and unit what it is counted in, where that is not percent.
  V.readings = host => W.HOSTS[host].m.map(([name, , inv, text], i) => { const v = at(host, i, tick); return { name, v, inv, level: level(v), num: text ? ((parseFloat(text) * v) / W.HOSTS[host].m[i][1]).toFixed(1) : `${v}%`, unit: text ? text.split(' ')[1] : '', pts: trace(host, i) }; });
  V.tick = () => ++tick;
  // A meter: its name and its figure, and under them its trace and its bar.
  const meters = host => V.readings(host).map((r, i) => `<span class="meter s${i + 1}${r.level}" data-meter="${host}:${i}"><i>${r.name}</i><b><span>${r.num}</span>${r.unit ? `<small>${r.unit}</small>` : ''}${r.inv ? dag : ''}</b><svg class="tr" height="14" viewBox="0 0 46 14" preserveAspectRatio="none"><polyline points="${r.pts}"/></svg><u><s style="width:${r.v}%"></s></u></span>`).join('');
  // What has gone red on a conversation's machine, for the row at its head: a chip for each meter at 90% or over.
  // A machine that does not answer has no readings; the note under the row says so.
  V.alerts = (m, cid) => {
    const c = m.convos.find(x => x.id === cid);
    return c.state === 'failed' ? '' : V.readings(c.host).filter(r => r.level === ' l-crit').map(r => `<span class="alert">${r.name} ${r.num}${r.unit ? ' ' + r.unit : ''}${r.inv ? dag : ''}</span>`).join('');
  };
  // The machine band: the word machine and the host, then its four meters across.
  // A host that does not answer is drawn down: its name struck, and no meters.
  const hostBand = (host, down) => `<div class="mband${down ? ' down' : ''}"><div class="bwho"><span class="lbl">machine</span>${ic('server', 14, 1.8)}<b>${host}</b>${down ? '<span class="downw">not answering</span>' : ''}</div>${down ? '' : `<div class="meters">${meters(host)}</div>`}</div>`;
  // The account's windows, as counted blocks: a different look from the machine's flowing bars.
  const quota = a => a.g.map(([n, v], i) => `<span class="quota q${i + 1}${level(v)}"><i>${n}</i><u>${Array.from({ length: 10 }, (_, k) => `<s class="${k < Math.round(v / 10) ? 'on' : ''}"></s>`).join('')}</u><b>${v}%</b></span>`).join('');
  // A conversation's context: five blocks of twenty and its percent. ok under 60, warn under 80. whole: after the
  // word context, and followed by its tokens of the window, which the desk keeps in a tip.
  const context = (cid, whole) => {
    const [t, w] = (W.HEADS[cid] || W.HEADS['']).ctx, pct = Math.round((100 * t) / w);
    return `<span class="ctx l-${pct < 60 ? 'ok' : pct < 80 ? 'warn' : 'crit'}">${whole ? '<i>context</i>' : ''}<u>${[1, 2, 3, 4, 5].map(n => `<s class="${n <= Math.max(1, Math.round(pct / 20)) ? 'on' : ''}"></s>`).join('')}</u><b>${pct}%</b>${whole ? `<em>${Math.round(t / 1000)}k of ${w / 1e6}M${dag}</em>` : ''}</span>`;
  };
  // The account band, under the machine band: the account by its mark, name and group, and why this conversation
  // has it; its windows; then the conversation's own context and usage.
  const accountBand = cid => {
    const a = W.ACCOUNT, h = W.HEADS[cid] || W.HEADS[''];
    return `<div class="aband" style="--ah:${a.hue}"><div class="bwho"><span class="lbl">account</span><i class="adot"></i><b>${a.name}${dag}</b><em>${a.group}</em><span class="awhy">${h.why === 'default' ? 'default' : `${ic('pin', 13, 1.8)}<code>${h.why}</code>`}</span></div>
      <div class="meters">${quota(a)}</div><div class="own">${context(cid, true)}<span class="ureadout"><i>usage</i><b>${h.usage}${dag}</b></span></div></div>`;
  };
  // A piece named in words: its sigil, its name and its state now. A reply, the telling of what changed and the
  // lineage strip are all made of these. go: where pressing it leads; with none it is drawn inside a larger button.
  // now: a part being built also says what the work on it is doing, and who is doing it.
  const chip = (m, id, go, now) => {
    const hit = F.find(m, id), tag = go ? `a data-go="${openGo(m, id, go)}"` : 'span', end = go ? 'a' : 'span', p = hit.p, told = now && p && p.st === 'quick';
    if (hit.kind === 'seal') return `<${tag} class="chip cv" style="--h:${code(hit.c).hue}">${A.sealSVG(hit.c.code, 22)}<b>${code(hit.c).name}</b></${end}>`;
    if (hit.kind === 'design') return `<${tag} class="chip st-${F.stateOf(hit.d)}">${miniDesign(hit.d, 26)}<b>${hit.d.nm}</b><i>${listSays(hit.d)}</i></${end}>`;
    return `<${tag} class="chip part st-${p.st}${told ? ' now' : ''}" style="--warm:${F.warmth(p)}">${miniAtom(p, 26)}<b>${p.nm}</b><i>${told ? `<em>${F.stepOf(p)}</em> ${F.whoOf(p)}` : stKick[p.st].toLowerCase()}</i></${end}>`;
  };
  const pieceOf = (m, id) => { const hit = F.find(m, id); return hit.kind === 'seal' ? hit.c : hit.p || hit.d; };
  // One tap opens: a conversation's screen, or a design's or a part's card. base: the screen the card rises over.
  // Where a named piece leads: a conversation to itself; a part or a design to its card. Over a conversation that
  // does not steer it, a part or a design is only looked at (V.peek): a piece and a conversation are open together
  // only when that conversation steers the piece.
  V.steered = (m, id, base) => !base.startsWith('conv:') || F.find(m, id).d.conv === base.split(':')[1];
  const openGo = (m, id, base) => (m.convos.some(c => c.id === id) ? 'conv:' + id : `${base}/${V.steered(m, id, base) ? 'card' : 'peek'}:${id}`);
  const fill = (m, text) => text.replace(/\{([\w-]+)\}/g, (_, id) => chip(m, id));
  const plain = (m, text) => text.replace(/\{([\w-]+)\}/g, (_, id) => { const hit = F.find(m, id); return hit.kind === 'seal' ? code(hit.c).name : (hit.p || hit.d).nm; });
  // A part's Ask, by the part's id: the desk's. The phone adds, to each choice, what it costs and whether it can be
  // undone.
  V.askOf = (m, key) => ({ ...W.WORK[key].ask, choices: W.WORK[key].ask.choices.map((c, i) => ({ ...c, ...K.COSTS[key][i] })), conv: F.partOf(m, key).d.conv });

  // ------------------------------------------------------------------ what floats over the field
  // A "?" opens help for the screen he is on, and leads back to it. back: the over to return to.
  const helpBtn = (base, back, cls) => `<a class="${cls}" data-go="${base}/help:${back}" aria-label="Help for this screen"><b>?</b></a>`;
  // The project, and how much is being built in his other projects; then the whole plate, Reorganize and help.
  // over: what the sheet holds now, which is what help is asked about.
  // A minimap (the desk's): the project's field, whole. Each cluster is its cells in its tint; a conversation is a
  // dot in its colour and a design a small brass one; a part being built is a white dot and one that needs him a
  // peach one.
  const minimap = (m, w, h) => {
    const HW = W.R * Math.sqrt(3), pts = F.extent(m), xs = pts.map(q => q[0]), ys = pts.map(q => q[1]), x0 = Math.min(...xs), y0 = Math.min(...ys), k = Math.min((w - 6) / (Math.max(...xs) - x0), (h - 6) / (Math.max(...ys) - y0));
    const ox = (w - k * (Math.max(...xs) - x0)) / 2, oy = (h - k * (Math.max(...ys) - y0)) / 2, at = q => [(ox + k * (q[0] - x0)).toFixed(1), (oy + k * (q[1] - y0)).toFixed(1)], cell = Math.max(1.2, k * HW + 0.4).toFixed(1);
    const dot = (q, r, cls, style = '') => { const [x, y] = at(q); return `<circle class="${cls}" cx="${x}" cy="${y}" r="${r}"${style}/>`; };
    return `<svg class="mini" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}">${m.clusters.map(c => `<path fill="${c.hue}" opacity=".42" d="${c.cells.map(q => { const [x, y] = at(F.px(q)); return `M${x} ${y}h${cell}v${cell}h-${cell}z`; }).join('')}"/>`).join('')}
      ${m.designs.map(d => dot(F.px(d.at), 1.3, F.stateOf(d) === 'gold' ? 'ng' : 'nd')).join('')}${m.convos.map(c => dot(F.px(c.at), 1.9, 'nc', ` fill="${code(c).hue}"`)).join('')}
      ${m.designs.flatMap(d => d.parts.filter(q => q.st === 'quick' || q.st === 'wait').map(q => dot(F.px(F.add(d.at, q.rel)), q.st === 'wait' ? 2.8 : 2, q.st === 'wait' ? 'nw' : 'nb'))).join('')}</svg>`;
  };
  // Another project's minimap, from what the shared world invents for it: blobs for clusters, dots for conversations,
  // building and needs.
  const fakemap = (pr, w, h) => `<svg class="mini" width="${w}" height="${h}" viewBox="0 0 100 66">${pr.map.map(([x, y, rx, ry, hue]) => `<ellipse cx="${x}" cy="${y}" rx="${rx}" ry="${ry}" fill="${hue}" opacity=".42"/>`).join('')}${pr.dots.map(([x, y, kind]) => `<circle class="n${kind}" cx="${x}" cy="${y}" r="${kind === 'w' ? 3.4 : kind === 'b' ? 2.6 : 2}"/>`).join('')}</svg>`;
  const counts = (b, r, n) => `<span class="pcounts"><i class="${b ? 'run' : ''}"><b>${b}</b> building</i><i class="${r ? 'rdy' : ''}"><b>${r}</b> ready</i><i class="${n ? 'asks' : ''}"><b>${n}</b> needs you</i></span>`;
  // The top of the field. Left: the project card, which is also the switch: the minimap, the directory's name and one
  // line of what the project is (the desk's card). A scene that is a replay or invented says so in that line's place.
  // Right: the whole plate, Reorganize, help.
  V.top = (m, over) => {
    const cur = W.PROJECTS[0], scene = { accept: `a replay of ${W.ACCEPT.when}`, many: 'a replay of Nov 23', scale: `at scale${dag}`, needs: `invented${dag}` }[V.H] || (W.MOMENTS[V.H] && W.MOMENTS[V.H].say);
    return `<button class="proj" data-go="${V.H}/projects" aria-label="${cur.name}: the projects">${minimap(m, 60, 40)}<span class="pw"><b>${cur.name}</b><i>${scene || cur.line}</i></span>${ic('down', 14)}</button><span class="tools"><button class="round" data-do="whole" aria-label="Show the whole plate">${ic('whole', 20)}</button><button class="round" data-go="${V.H}/reorg" aria-label="Reorganize: ask for suggested clusters">${ic('cluster', 22, 1.7)}</button>${helpBtn(V.H, over, 'round')}</span>`;
  };
  // The dock, under the thumb: find anything, and the one control that makes something.
  V.dock = () => `<button class="findbar" data-go="${V.H}/find">${ic('find', 20)}<span>Find a conversation or work</span></button><button class="newb" data-go="${V.H}/here" aria-label="Ask for a design, or start a conversation">${ic('plus', 24, 2.4)}</button>`;
  // A marker at the field's edge for a piece that is out of view (the desk's): the piece's own mark in a ring, in
  // its colour, with an arrow pointing the way, and beside it the piece's title, whole. No piece is ever a mark alone.
  // It stands for something that needs him, or for the piece whose sheet is open, where its trail then ends. x, y:
  // the middle of its mark. left: its title stands at the mark's left. act: what a press does (the field goes
  // there). tint: its colour. label: what the press does, in words, for a reader of the tree.
  V.edge = (m, id, at, act, tint, label) => {
    const hit = F.find(m, id), name = F.title(pieceOf(m, id));
    return `<button class="edge${at.left ? ' lt' : ''}" ${act} style="left:${at.x.toFixed(0)}px;top:${at.y.toFixed(0)}px;--c:${tint}" aria-label="${label}: ${name}"><span class="em"><i style="transform:rotate(${at.turn.toFixed(0)}deg)"></i>${hit.kind === 'seal' ? A.sealSVG(hit.c.code, 24) : hit.kind === 'design' ? miniDesign(hit.d, 26) : miniAtom(hit.p, 24)}</span><b>${name}</b></button>`;
  };

  // ------------------------------------------------------------------ home: what is being built, then every conversation
  // What needs him, as a row: the question in full, the full title of the part it is about, then who asks and what
  // disagrees. It is the one solid peach thing on the screen.
  const meta = (m, w) => `<em>${code(m.convos.find(k => k.id === w.conv)).name}</em> · ${w.sub}`;
  const needRow = (m, w) => { const c = m.convos.find(k => k.id === w.conv); return `<a class="wrow" data-go="${V.H}/ask:${w.key}" style="--h:${code(c).hue}">${A.sealSVG(c.code, 36)}<span class="wt"><b>${w.q}${dag}</b><span>${F.partOf(m, w.part).p.nm}</span><i>${meta(m, w)}</i></span>${ic('right', 18)}</a>`; };
  // A proposal that is ready to begin, as a calm row: the design, its title, how many parts are proposed and by
  // whom. It opens the proposal.
  const readyRow = (m, d, go) => `<a class="ready" ${go}>${miniDesign(d, 36)}<span class="wt"><b>${d.nm}</b><i>${d.parts.length} parts proposed by ${code(m.convos.find(k => k.id === d.conv)).name}</i></span><em>Read it${ic('right', 16)}</em></a>`;
  // A part being built, as a row: its full title; what the work on it is doing; who is doing it, on which machine,
  // and when it last moved; and how far along it is. One that has stalled says so, and goes cold.
  const nowRow = ({ d, p }, go) => `<a class="brow${F.orphan(p) ? ' stalled' : ''}" data-go="${go}" style="--warm:${F.warmth(p)}">${miniAtom(p, 32)}<span><b>${p.nm}${p.inv ? dag : ''}</b><i class="live">${F.stepOf(p)}</i><i>${F.whoOf(p)}</i>${bars(p)}<em>part of ${d.nm}</em></span></a>`;
  // A design's row: its full title, never cut, and its state.
  const designRow = d => `<a class="ls st-${F.stateOf(d)}" data-go="${V.H}/card:${d.id}">${miniDesign(d, 30)}<b>${d.nm}${d.inv ? dag : ''}</b><i>${listSays(d)}</i></a>`;
  const fieldOrder = c => { const [x, y] = F.px(c.at); return Math.round(y / 170) * 1e5 + x; };
  // One row for each conversation, in the order the seals sit in the field: its code and state, its full title
  // (two lines if it needs them, never cut), and its description in two lines. Under it, unless it is asked for
  // alone, its designs that are not settled and stand with it.
  // (A design that stands in another cluster than its conversation is listed where it stands.)
  const home = (m, id) => m.clusters.find(cl => cl.has.has(id));
  const together = (m, d) => m.convos.some(c => c.id === d.conv) && home(m, d.id) === home(m, d.conv);
  const convRow = (m, c, alone) => {
    const k = code(c);
    return `<a class="lr" data-go="conv:${c.id}" data-row="${c.id}" style="--h:${k.hue}">${A.sealSVG(c.code, 40)}<span class="l1"><b>${k.name}</b><i${c.asks ? ' class="asks"' : c.state === 'failed' ? ' class="bad"' : ''}>${says(c)}</i>${htab(c.host)}</span><span class="l2">${c.title}${c.inv ? dag : ''}</span>${c.now ? `<span class="l3">${c.now}</span>` : ''}</a>`
      + (alone ? '' : m.designs.filter(d => d.conv === c.id && together(m, d) && (F.stateOf(d) !== 'gold' || d.fresh)).map(designRow).join(''));
  };
  // The list is the field read out: each cluster in the order it sits, under a head in its tint, then the pieces
  // that stand alone. Nothing is filtered away, so there is no filter to forget.
  const inCluster = (m, cl) => ({ convs: m.convos.filter(c => cl.has.has(c.id)).sort((a, b) => fieldOrder(a) - fieldOrder(b)), rest: m.designs.filter(d => cl.has.has(d.id) && !together(m, d)) });
  const building = (m, cl) => { const n = F.live(m).filter(x => cl.has.has(x.d.id) && !F.orphan(x.p)).length; return n ? `<i class="run">${n} building</i>` : ''; };
  const groupOf = (m, cl) => {
    const { convs, rest } = inCluster(m, cl), b = building(m, cl);
    return `<a class="gh" data-go="${V.H}/cluster:${cl.key}" style="--c:${cl.hue}">${swatch(cl.hue)}<b>${cl.name}</b><i>${convs.length ? `${convs.length} conversation${convs.length > 1 ? 's' : ''}` : `${rest.length} designs`}${b ? ' · ' + b : ''}</i>${cl.needs ? '<em>needs you</em>' : ''}${ic('right', 16)}</a>` + convs.map(c => convRow(m, c)).join('') + rest.map(designRow).join('');
  };
  // A framed cluster's pieces, told in full: each conversation with its description, and under it every design that
  // stands with it, each with its own.
  const toldRow = d => `<a class="ls told st-${F.stateOf(d)}" data-go="${V.H}/card:${d.id}">${miniDesign(d, 30)}<span><b>${d.nm}${d.inv ? dag : ''}</b>${d.why ? `<i>${d.why}</i>` : ''}</span></a>`;
  const groupRows = (m, cl) => { const { convs, rest } = inCluster(m, cl); return convs.map(c => convRow(m, c, true) + m.designs.filter(d => d.conv === c.id && together(m, d)).map(toldRow).join('')).join('') + rest.map(toldRow).join(''); };
  V.home = m => {
    const n = m.needs.length, now = F.live(m), ready = F.ready(m), away = m.shelf.length + m.older, ev = W.SINCE.events;
    const groups = m.clusters, inOne = id => groups.some(cl => cl.has.has(id));
    const alone = [...m.convos].filter(c => !inOne(c.id)).sort((a, b) => fieldOrder(a) - fieldOrder(b)), loose = m.designs.filter(d => !inOne(d.id) && !together(m, d));
    const hosts = Object.entries(W.HOSTS).map(([name, h]) => `<span class="hl${level(h.m[0][1])}">${htab(name)}${name}${level(h.m[0][1]) ? ` · cpu ${h.m[0][1]}%` : ''}</span>`).join('');
    return `<div class="home">
      ${n ? `<section class="tray"><div class="lbl">Needs you<b>${n}</b></div>${m.needs.map(w => needRow(m, w)).join('')}</section>` : ''}
      ${ready.length ? `<section class="readys"><div class="lbl">Ready to begin<b>${ready.length}</b></div>${ready.map(d => readyRow(m, d, `data-go="${V.H}/card:${d.id}"`)).join('')}</section>` : ''}
      <section class="nows"><div class="lbl">Building now<b>${F.building(m)}</b></div>${now.length ? now.map(x => nowRow(x, `${V.H}/card:${x.p.id}`)).join('') : '<p class="quiet">Nothing is building.</p>'}</section>
      ${m.far ? '' : m.looked ? `<a class="since seen" data-go="${V.H}/since:0"><u></u><span><i>You’re up to date.</i></span><em>Replay ${ev.length}</em></a>` : `<a class="since" data-go="${V.H}/since:0"><u></u><span><b>Since ${W.SINCE.when}${dag}</b><i>${plain(m, ev[0].say)}</i></span><em>${ev.length} to step through</em></a>`}
      <div class="lbl">Conversations<b>${m.convos.length} in ${groups.length} clusters</b></div>${groups.map(cl => groupOf(m, cl)).join('')}
      ${alone.length || loose.length ? `<div class="gh none"><b>On their own</b><i>${alone.length + loose.length} pieces</i></div>${alone.map(c => convRow(m, c)).join('')}${loose.map(designRow).join('')}` : ''}
      <a class="wfrow reorg" data-go="${V.H}/reorg">${ic('cluster', 20, 1.7)}<span>Ask Haiku to suggest clusters</span></a>
      <div class="hostsfoot">${hosts}</div>
      ${away ? `<a class="wfrow away" data-go="${V.H}/find"><span>${away.toLocaleString('en')} landed and put away${dag} · find them by name</span></a>` : ''}
      <a class="wfrow" data-go="${V.H}/scenes"><span>${dag} wireframe: the other scenes</span></a>
    </div>`;
  };
  // The strip the sheet is folded to when the field has the whole screen: how much is being built and what the
  // newest of that work is doing; or, while a proposal is ready to begin, that, calmly, and its title.
  V.strip = m => {
    const now = F.live(m), ready = F.ready(m);
    return `<button class="strip" data-go="${V.H === 'field' ? 'home' : V.H}">${ready.length ? `<span class="readyc"><b>${ready.length}</b>ready to begin</span><i>${ready[0].nm}</i>` : `<span class="built"><b>${F.building(m)}</b>building</span><i>${now.length ? `<b>${now[0].p.nm}</b>${F.stepOf(now[0].p)}` : `${m.convos.length} conversations · ${m.designs.length} designs`}</i>`}${ic('up', 18)}</button>`;
  };
  // The rare thing, over the field when the list is folded away: the question, and the one press that opens it.
  V.urgent = m => m.needs.map(w => `<a class="needband" data-go="${V.H}/ask:${w.key}"><span><b>Needs you</b>${w.q}${dag}</span><em>Answer</em></a>`).join('');
  // What changed since he last looked, as a replay he steps through. One change at a time: the field flies to the
  // piece and plays what happened to it once; the sheet says it in a sentence. Back, Next, play it again, or open
  // the piece. Done marks him as having looked.
  V.since = (m, n) => {
    const ev = W.SINCE.events, e = ev[n];
    return `<div class="pad"><div class="lbl"><span>Since you last looked · ${W.SINCE.when}${dag}</span><b>${n + 1} of ${ev.length}</b></div>
      <p class="evs">${fill(m, e.say)}</p>
      <footer class="acts">${n ? `<a class="btn sq" data-go="${V.H}/since:${n - 1}" aria-label="The change before">${ic('left', 22)}</a>` : ''}<a class="btn sq" data-do="again" aria-label="Play it again">${ic('play', 20)}</a><a class="btn" data-go="${openGo(m, e.id, V.H)}">Open</a>${n < ev.length - 1 ? `<a class="btn pri" data-go="${V.H}/since:${n + 1}">Next</a>` : '<a class="btn pri" data-do="looked">Done</a>'}</footer></div>`;
  };

  // ------------------------------------------------------------------ a cluster: its name is his to change
  // Reached by its name on the field or its head in the list. Its name and who gave it; its tint; its pieces, each
  // with its title and description; and, for the tidy-minded, a way to add a piece to it. mode: none, "name" (he is typing a name) or "add".
  V.cluster = (m, arg) => {
    const [key, mode] = arg.split(':'), cl = m.clusters.find(c => c.has.has(key)), x = `${helpBtn(V.H, 'cluster:' + key, 'x')}<a class="x" data-go="${V.H}" aria-label="Close">${ic('close', 20)}</a>`;
    const convs = cl.ids.filter(id => m.convos.some(c => c.id === id)).length, works = cl.has.size - convs, head = `<header>${swatch(cl.hue, 44)}<div><div class="kick">A cluster<span> · named by ${cl.mine ? 'you' : 'Haiku' + dag}</span></div><h3>${cl.name}</h3></div>${x}</header>`;
    if (mode === 'name') return `<div class="about">${head}<input class="inp name" value="${esc(cl.name)}" autocomplete="off" aria-label="This cluster's name">
      <footer class="acts">${cl.mine ? `<a class="btn" data-do="haiku:${key}">Let Haiku name it</a>` : ''}<a class="btn pri" data-go="${V.H}/cluster:${key}">Done</a></footer><div class="kbd">keyboard</div></div>`;
    if (mode === 'add') {
      // what can join: a conversation, which brings its designs, or an unattached design. Nearest first
      const far = id => { const [px, py] = F.placeOf(m, id); return Math.hypot(px - cl.mid[0], py - cl.mid[1]); };
      const others = [...m.convos.map(c => c.id), ...m.designs.filter(d => !d.conv).map(d => d.id)].filter(id => !cl.has.has(id)).sort((a, b) => far(a) - far(b)).slice(0, 6);
      return `<div class="pad"><div class="lbl"><span>Add to ${cl.name}</span><b>nearest first</b></div>${others.map(id => { const hit = F.find(m, id); return `<a class="mrow" data-do="into:${key}:${id}"${hit.kind === 'seal' ? ` style="--h:${code(hit.c).hue}"` : ''}>${big(hit, 36)}<span><b>${F.title(pieceOf(m, id))}</b>${hit.kind === 'seal' ? `<i class="code">${code(hit.c).name}</i>` : ''}</span></a>`; }).join('')}</div>`;
    }
    return `<div class="about">${head}
      ${facts([`${convs} conversation${convs === 1 ? '' : 's'}`, `${works} design${works === 1 ? '' : 's'}`, building(m, cl), cl.needs ? '<i class="asks">needs you</i>' : ''])}
      <div class="tints">${W.CLUSTER_HUES.map((t, i) => `<button class="${t === cl.hue ? 'on' : ''}" data-do="tint:${key}:${i}" style="--c:${t}" aria-label="Tint ${i + 1}">${swatch(t, 30)}</button>`).join('')}</div>
      <div class="tells">${groupRows(m, cl)}</div>
      <footer class="acts stick"><a class="btn pri" data-go="${V.H}/cluster:${key}:name">${ic('pen', 18)}Rename</a><a class="btn" data-go="${V.H}/cluster:${key}:add">${ic('plus', 18)}Add a piece</a></footer></div>`;
  };
  // ------------------------------------------------------------------ reorganize: a suggestion, never a move
  // Each suggested cluster is a row with its own switch. The field above draws exactly what the switched-on rows
  // would do: where each piece would stand, a line from where it stands now, and the borders and names that would
  // result. sug: every suggestion; on: the ids switched on; plan: what those would make.
  V.reorg = (m, sug, on, plan) => {
    const moved = p => Object.keys(p.moves).map(id => { const hit = F.find(m, id); return hit.kind === 'seal' ? code(hit.c).name : hit.d.nm; }).join(', ').replace(/, ([^,]*)$/, ' and $1'), n = sug.filter(p => on.has(p.id)).length;
    if (!sug.length) return `<div class="pad"><div class="lbl"><span>Haiku has nothing to suggest${dag}</span></div><p class="says">These ${m.clusters.length} clusters already hold together.</p><footer class="acts"><a class="btn pri" data-go="${V.H}">Done</a></footer></div>`;
    return `<div class="pad"><div class="lbl"><span>Haiku suggests${dag}</span><b>${Object.keys(plan.at).length} pieces would move</b></div>
      ${sug.map(p => `<div class="rrow${on.has(p.id) ? ' on' : ''}" style="--c:${p.hue}"><button class="tog" data-do="pick2:${p.id}" aria-pressed="${on.has(p.id)}" aria-label="${p.name}: ${on.has(p.id) ? 'leave it out' : 'take it'}">${on.has(p.id) ? ic('check', 20, 2.6) : ''}</button><a data-do="look:${p.id}">${swatch(p.hue)}<span><b>${p.name}</b><i>${p.why} Moves ${moved(p)}.</i></span></a></div>`).join('')}
      <footer class="acts stick"><a class="btn" data-go="${V.H}">Not now</a>${n ? `<a class="btn pri" data-do="reorganize">Accept ${n === sug.length ? (n > 1 ? `both` : 'it') : `${n} of ${sug.length}`}</a>` : '<span class="btn off">Accept none</span>'}</footer></div>`;
  };
  // The real name, as it was given: one press away, under the description.
  const named = real => `<p class="named"><span>Named</span> ${real}</p>`;
  const facts = rows => `<div class="facts">${rows.filter(Boolean).map(r => `<span>${r}</span>`).join('')}</div>`;

  // ------------------------------------------------------------------ a contract, as its blueprints
  // The drawing is the desk's (blueprint.js, with what each sheet shows in sheets.js), and so are its words and its
  // rules: the phone calls the same code with the same data, so the two views cannot differ in what a sheet says.
  // What is the phone's is the room. The folio is one row to swipe. Every control is a finger wide. And a sheet is
  // read at full size, through a window that slides sideways under a small map of the whole sheet (app.js draws
  // the map, and the frame on it that says where the window is); "Fit" shows the sheet whole and small in its place.
  // bp: where he is in the blueprints (app.js keeps it). only: a part, for its share of the sheets.
  V.blueprints = (m, d, base, bp, only) => {
    const offer = F.ready({ designs: [d] }).length, c = m.convos.find(x => x.id === d.conv);
    const o = { ...bp, w: V.W - 34, at: bp.at ?? (B.of(d) ? B.atOf(d) : 0), rev: offer ? Math.min(bp.rev, bp.made) : 9, made: offer ? bp.made : 9, only, proposal: !!offer, keyLast: !!offer, note: bp.note && { ...bp.note, to: offer && c ? code(c).name : 'the planner' } };
    // (the desk's rows lead to its panes; here they lead to cards)
    return `<div class="bpc">${B.contract(d, o, p => partSays(p).replace(/<[^>]*>/g, '')).replace(/data-go="epic:([\w-]+)"/g, (_, id) => `data-go="${base}/card:${id}"`)}</div>`;
  };
  // How many goals of a proposal have nothing to show they are done. While one stands the proposal cannot be begun.
  V.blocked = (d, bp) => (B.of(d) ? B.sheets(d, bp).filter(sh => sh.kind === 'none').length : 0);

  // ------------------------------------------------------------------ a card: a part or a design, as a full-screen sheet
  // One tap opens it, from the field, a row or a chip. Its title, its description where one was written, and its
  // real name where that differs. A part being built then says what is being done to it now. Then what is next,
  // what would bring it to him, the contract in plain sentences, the why, the picture of the future and how he
  // will know.
  // The foot of a card: Ask about this, which opens its conversation with this piece on the composer's about line;
  // the way back to where the piece stands in the field; and more. begin: on a proposal, the press that begins it;
  // asking is then the quieter of the two.
  const cardFoot = (c, id, base, first = '', more = '', begin = '') => `<footer class="acts stick">${c ? `<a class="btn${begin ? '' : ' pri'}" data-go="conv:${c.id}:${id}">Ask about this</a>` : first}${begin || (base === V.H ? `<a class="btn sq" data-go="${V.H}/at:${id}" aria-label="Show it on the field">${ic('spot', 22)}</a>${more}` : '')}</footer>`;
  // The engine's stages, in the order a part passes through them, and which roles work in each (the desk's).
  const STAGES = [['Plan', ['planner']], ['Build', ['implementer']], ['Gates', ['gate', 'integrate']], ['Judge', ['judge']], ['Review', ['reviewer']], ['Release', ['release']]];
  // What is being done to a part right now: the step in plain words, who is doing it and where, the stage it is
  // in, and how far along. The engine's own record (planner turns, tasks) is one press down. A stalled part says
  // who was told, and offers the one thing he could do about it.
  const nowBlock = (p, w, c) => {
    const at = STAGES.findIndex(st => st[1].includes(p.holder)), lost = F.orphan(p), state = i => (i < p.tasks[0] ? 'done' : i === p.tasks[0] ? 'building' : 'waiting');
    const rec = w.turns ? `<details class="eng"><summary><b>The engine’s record</b><span>${w.turns.length} planner turns · ${w.tasks.length} tasks</span></summary>
      <ol>${w.turns.map(t => `<li><b>turn ${t[0]}</b><span>${t[2]}</span><i>${t[1]}</i></li>`).join('')}</ol>
      <ol>${w.tasks.map((t, i) => `<li class="${state(i)}"><b>T${i + 1}</b><span>${t}</span><i>${state(i)}</i></li>`).join('')}</ol></details>` : '';
    return `<section class="nowb${lost ? ' stalled' : ''}" style="--warm:${F.warmth(p)}"><div class="lbl">Now</div><b class="step">${F.stepOf(p)}</b><div class="who">${F.whoOf(p)}${c && !lost ? ` · ${code(c).name} steers it` : ''}</div>
      <div class="stages">${STAGES.map((st, i) => `<span class="${i < at ? 'done' : i === at ? 'on' : ''}">${st[0]}</span>`).join('')}</div>${bars(p)}${hostBand(p.host)}${rec}
      ${lost ? `<div class="hand"><span>${c ? `${code(c).name} was told.${dag}` : ''}</span><a class="btn" data-do="hand:${p.id}">Hand it to the planner</a></div>` : ''}</section>`;
  };
  // A part's row: its mark, its full title, never cut, over what its state needs said, then its description on one
  // line. One being built says what is being done to it, then who is doing it and how far along it is. on: it is
  // the part whose card this list stands on; its row is boxed, and a press on it folds the list. d: its design,
  // where the row stands beside that design's blueprints and so wears the part's colour.
  const partRow = (p, base, on, d) => `<a class="pr st-${p.st}${F.orphan(p) ? ' stalled' : ''}${on ? ' on' : ''}" ${on ? 'data-do="parts"' : `data-go="${base}/card:${p.id}"`} style="--warm:${F.warmth(p)}">${d ? B.atom(d, p) : miniAtom(p, 32)}<span><b>${p.nm}</b><i${p.st === 'quick' ? ' class="live"' : ''}>${partSays(p)}</i>${p.st === 'quick' ? `<i>${F.whoOf(p)} · ${F.progOf(p)}</i>` : ''}${p.why ? `<i class="pd">${p.why}</i>` : ''}</span></a>`;
  // A part's card stands under its design (the desk's condensed design), at the card's top. The design's row: its
  // plate, what it is and how it stands, and its title, whole; a press opens the design's card. Then, for a design
  // of more than one part, the line that says where this part stands, "Part N of M, in start order", and "All M
  // parts": a press folds the list of the design's parts open under the line, and shut. Every part in the list has
  // its mark, its title, its state and its description; a press on one opens it.
  const above = (d, p, base, open) => {
    const order = B.order(d);
    return `<nav class="above"><a class="ad" data-go="${base}/card:${d.id}">${miniDesign(d, 34)}<span><u class="kick st-${F.stateOf(d)}">${designKind(d)}</u><b>${d.nm}${d.inv ? dag : ''}</b><i>${designStand(d)}</i></span>${ic('right', 16)}</a>${order.length > 1 ? `<button class="ap" data-do="parts" aria-expanded="${!!open}"><span>Part <b>${order.indexOf(p) + 1}</b> of ${order.length}, in start order</span><em>All ${order.length} parts${ic(open ? 'up' : 'down', 14)}</em></button>${open ? `<div class="prs">${order.map(q => partRow(q, base, q === p, d)).join('')}</div>` : ''}` : ''}</nav>`;
  };

  const askLine = (need, base) => `<a class="askline" data-go="${base}/ask:${need.key}">${ic('right', 16, 2.4)}<span><b>It needs you: ${need.q}${dag}</b> Answer</span></a>`;
  // A calm line that leads somewhere: to a proposal that is ready, or back to an answer he gave.
  const calmLine = (go, b, rest) => `<a class="calmline" data-go="${go}">${ic('right', 16, 2.4)}<span><b>${b}</b> ${rest}</span></a>`;
  // The conversation that steers a design or a part, near the top of its card: its seal, code, state and title, as
  // one plain link that opens it, with nothing in its composer. A design that has none offers to start one.
  const steers = (c, id) => (c ? `<a class="conn" data-go="conv:${c.id}" style="--h:${code(c).hue}">${A.sealSVG(c.code, 40)}<span><u>Steered by</u><b>${code(c).name}</b><i${c.asks ? ' class="asks"' : ''}>${says(c)}</i><em>${c.title}</em></span><s>Open${ic('right', 16)}</s></a>`
    : `<a class="conn none" data-do="pluck:${id}">${ic('plus', 22)}<span><u>No conversation steers it</u><em>Start a conversation about this</em></span>${ic('right', 16)}</a>`);
  V.card = (m, id, base, o) => {
    const hit = F.find(m, id), c = hit.c, d = hit.d, x = `${helpBtn(base, 'card:' + id, 'x')}<a class="x" data-go="${base}" aria-label="Close">${ic('close', 20)}</a>`;
    const cl = m.clusters.find(q => q.has.has(d.id)), inCl = cl ? ` · in <u style="color:${cl.hue}">${cl.name}</u>` : '', real = x => (x.real && x.real !== x.nm && x.real !== x.why ? named(x.real) : '');
    const toast = o.toast ? `<div class="ctoast">${V.toast(o.toast)}</div>` : '';
    if (hit.kind === 'design') {
      // a design's card is its contract, as blueprints. A proposal puts them before its parts, over the one press
      // that begins all of it; a goal with nothing to show it is done stops that press, and the button says so.
      // Once it is building the parts come first, as the key to the colours.
      const offer = F.ready({ designs: [d] }).length, blocked = offer ? V.blocked(d, o.bp) : 0, n = d.parts.length;
      const begin = !offer ? '' : blocked ? `<span class="btn pri two off"><b>Let’s begin</b><i>${blocked} goal has nothing to show it’s done</i></span>` : `<a class="btn pri two" data-do="begin:${id}"><b>Let’s begin</b><i>starts all ${n}, in start order</i></a>`;
      return `<div class="card"><header>${miniDesign(d, 64)}<div><div class="kick st-${F.stateOf(d)}">${designKind(d)}${d.inv ? dag : ''}<span>${offer ? '' : inCl}</span></div><div class="stand">${designStand(d)}</div></div>${x}</header><h2>${d.nm}</h2>${steers(c, id)}
        ${d.why ? `<p class="sub">${d.why}</p>` : ''}${B.of(d) ? '' : real(d)}${n ? V.blueprints(m, d, base, o.bp) : ''}${toast}
        ${cardFoot(c, id, base, `<a class="btn pri" data-do="pluck:${id}">Start a conversation</a>`, `<a class="btn sq" data-go="${V.H}/menu:${id}" aria-label="Move or tie">${ic('more', 22, 3.4)}</a>`, begin)}</div>`;
    }
    // a part's card stands under its design. Its head says what is being done to it now; then its share of the
    // blueprints: the sheets it changes, with every other part's regions and pins stepped back; then its stages,
    // its machine and the engine's record
    const p = hit.p, w = W.WORK[id] || {}, need = m.needs.find(q => q.part === id), live = p.st === 'quick';
    const next = !live ? [] : p.holder === 'release' ? [['What is next', 'It lands when the release is tagged.']] : [['What is next', w.next], ['What would bring it to you', w.brings && w.brings + (w.bringsInv ? dag : '')]].filter(r => r[1]);
    const answered = !need && id in m.answered && V.askOf(m, id).choices[m.answered[id]];
    return `<div class="card">${above(d, p, base, o.parts)}<header><span class="big st-${p.st} tinted" style="width:64px;height:64px;--warm:${F.warmth(p)};--t:${B.tint(d, p.id).hue}">${A.sigilSVG(p.sig, 46)}</span><div><div class="kick st-${p.st}">${F.orphan(p) ? `Stalled${dag}` : stKick[p.st]}${p.inv ? dag : ''}<span>${inCl}</span></div>${standOf(p) ? `<div class="stand">${standOf(p)}</div>` : ''}</div>${x}</header>
      <h2>${p.nm}</h2>${steers(c, id)}${live ? `<p class="pdoing"><b>${F.stepOf(p)}</b><span>${F.whoOf(p)} · ${F.progOf(p)}</span></p>` : ''}${p.why ? `<p class="sub">${p.why}</p>` : ''}
      ${need ? askLine(need, base) : answered ? calmLine(`${base}/ask:${id}`, `You answered: ${answered.act}.`, answered.final ? 'See it' : 'See it, or undo') : ''}${V.blueprints(m, d, base, o.bp, id)}${live ? nowBlock(p, w, c) : ''}
      ${next.length ? `<dl>${next.map(r => `<div><dt>${r[0]}</dt><dd>${r[1]}</dd></div>`).join('')}</dl>` : ''}${real(p)}${toast}
      ${cardFoot(c, id, base)}</div>`;
  };
  // A piece named in another conversation's transcript, looked at from its chip (the desk's peek): what it is, how
  // it stands, and which conversation steers it. It is read and put away; it opens nothing.
  V.peek = (m, id, base) => {
    const hit = F.find(m, id), d = hit.d, p = hit.p, c = hit.c, live = p && p.st === 'quick';
    const what = p ? `<div class="kick st-${p.st}">${F.orphan(p) ? `Stalled${dag}` : stKick[p.st]}<span> · part of ${d.nm}</span></div><b>${p.nm}</b>${live ? `<p class="step">${F.stepOf(p)}</p><p class="quiet">${F.whoOf(p)} · ${F.progOf(p)}</p>` : `<p>${p.why}</p>${standOf(p) ? `<p class="quiet">${standOf(p)}</p>` : ''}`}`
      : `<div class="kick st-${F.stateOf(d)}">${designKind(d)}</div><b>${d.nm}</b>${d.why ? `<p>${d.why}</p>` : ''}<p class="quiet">${designStand(d)}</p>`;
    return `<div class="pad peek"><div class="lbl"><span>A look</span><a class="x" data-go="${base}" aria-label="Put it away">${ic('close', 20)}</a></div><div class="pk">${p ? B.atom(d, p) : miniDesign(d, 34)}<div>${what}</div></div>
      <p class="by">${c ? `${A.sealSVG(c.code, 22)}<span>Steered by <em style="color:${code(c).hue}">${code(c).name}</em>, not by this conversation.</span>` : '<span>No conversation steers it.</span>'}</p></div>`;
  };


  // ------------------------------------------------------------------ the Ask: the difference, the choices as actions, the recommendation last
  // done: the choice he made, when he has made one. The sheet then says what happens now and, where it can be put
  // back, offers Undo. What needs him is an act that may not be undoable; each choice says which.
  V.ask = (m, key, base, done) => {
    const a = V.askOf(m, key), c = m.convos.find(x => x.id === a.conv), k = code(c), { p } = F.partOf(m, key);
    const head = `<header style="--h:${k.hue}">${A.sealSVG(c.code, 30)}<span>Asked by <em>${k.name}</em> · ${p.nm}</span></header>`;
    if (done !== undefined) {
      const ch = a.choices[done];
      return `<div class="ask done">${head}<h3>${ic('check', 22, 2.6)}${ch.act}</h3><p class="nowline">${ch.done}</p><p class="undoline">${ch.undo}</p>
        <footer class="acts">${ch.final ? '' : `<a class="btn" data-do="unanswer:${key}">${ic('undo', 18)}Undo</a>`}<a class="btn pri" data-go="${base}">Done</a></footer></div>`;
    }
    return `<div class="ask">${head}<h3>${a.q}${dag}</h3>
      <div class="diff"><div><span>${a.a.when}</span><b>${a.a.what}</b></div><div><span>${a.b.when}</span><b>${a.b.what}</b></div></div>
      <div class="choices">${a.choices.map((ch, i) => `<button class="choice" data-do="answer:${key}:${i}"><b>${ch.act}</b><span class="then">${ch.then}</span><span class="cost">${ch.undo}</span></button>`).join('')}</div>
      <p class="rec"><b>${a.rec[0]}</b> ${a.rec[1]}</p></div>`;
  };
  // What the sheet says once he has begun a proposal: what is being built now, and how to put it back.
  V.begun = (m, id, base) => {
    const { d, c } = F.find(m, id), k = code(c), quick = d.parts.filter(p => p.st === 'quick');
    return `<div class="ask done"><header style="--h:${k.hue}">${A.sealSVG(c.code, 30)}<span><em>${k.name}</em> · ${d.nm}</span></header><h3>${ic('check', 22, 2.6)}Begun</h3>
      <p class="nowline">${quick.map(p => `“${p.nm}”`).join(' and ')} ${quick.length > 1 ? 'are' : 'is'} building now, and the rest start in order.</p><p class="undoline">Undo until a part lands.</p>
      <footer class="acts"><a class="btn" data-do="unbegin:${id}">${ic('undo', 18)}Undo</a><a class="btn pri" data-go="${base}">Done</a></footer></div>`;
  };

  // ------------------------------------------------------------------ a conversation, full screen
  // Its colour, its code, its full title and its description never leave the head. Straight under them, what it
  // steers, as live pieces: each design, and each part that has not landed, as it stands now and one press from its card. A part
  // being built says there what the work on it is doing. It speaks in the same pieces: a reply names work as chips,
  // then says a few sentences.
  // (a design with a part being built, or one that needs him, comes first; the rest in the order they stand)
  const astir = d => d.parts.some(p => p.st === 'quick' || p.st === 'wait');
  const lineageIds = (m, cid) => m.designs.filter(d => d.conv === cid).sort((a, b) => astir(b) - astir(a) || F.px(a.at)[0] - F.px(b.at)[0]).flatMap(d => [d.id, ...F.standing(d).filter(p => p.st !== 'gold').map(p => p.id)]);
  // Markdown, as a reply writes it (the desk's reader): paragraphs, headings, lists, tables, bold, emphasis and
  // inline code. A piece named {id} is drawn as that piece. A table is the width of the page, and its cells wrap.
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
  const syntax = t => esc(t).replace(/(\/\/.*$)|(&quot;(?:[^&]|&(?!quot;))*&quot;|`[^`]*`)|\b(\d+)\b|\b([A-Za-z_]\w*)(?=\()|\b([A-Za-z_]\w*)\b/gm, (_, com, str, num, fn, word) => (com ? `<span class="y-c">${com}</span>` : str ? `<span class="y-s">${str}</span>` : num ? `<span class="y-n">${num}</span>` : fn ? (KEYS.has(fn) ? `<span class="y-k">${fn}</span>` : `<span class="y-f">${fn}</span>`) : KEYS.has(word) ? `<span class="y-k">${word}</span>` : /^[A-Z]/.test(word) ? `<span class="y-t">${word}</span>` : word));
  // The kinds of tool, each with its icon and its series colour: search, change, run, read, delegate; else the engine's.
  const KIND = { Bash: ['shell', 3], Read: ['doc', 4], Edit: ['edit', 2], Write: ['edit', 2], Grep: ['find', 1], Glob: ['find', 1], ToolSearch: ['find', 1], Agent: ['agent', 5] };
  // One tool call, as a line a finger can press: its icon, its tool, its input cut to the line; what it added and
  // removed; a cross if it failed; that it is running. A call with a result opens to it, and an edit to its diff. A
  // long result shows its first lines and offers the rest.
  const toolLine = (it, key, open, all) => {
    const [icon, series] = KIND[it.tool] || ['gear', 0], opens = it.result !== undefined || it.diff;
    const end = `${it.add !== undefined ? `<span class="pm"><b class="plus">+${it.add}</b> <b class="minus">−${it.rem}</b></span>` : ''}${it.err ? '<span class="fail">✗</span>' : ''}${it.running ? '<span class="rmark">running</span>' : ''}${it.done ? `<span class="dmark">finished · ${it.done}</span>` : ''}`;
    const line = `<${opens ? `button data-do="unfold:${key}" aria-expanded="${!!open}"` : 'div'} class="line tool k${series}${it.running ? ' running' : ''}${it.err ? ' err' : ''}">${ic(icon, 14, 1.8)}<b>${it.tool}</b>${it.who ? `<em>${it.who}</em>` : ''}<span class="in">${esc(it.input)}</span>${end}${opens ? ic(open ? 'down' : 'right', 12) : ''}</${opens ? 'button' : 'div'}>`;
    if (!opens || !open) return line;
    if (it.diff) return `${line}<pre class="opened dif">${it.diff.map(([sign, l]) => `<span class="d${sign === '+' ? 'a' : sign === '-' ? 'r' : 'c'}"><i>${sign}</i>${it.code ? syntax(l) : esc(l)}</span>`).join('')}</pre>`;
    const lines = it.result.split('\n'), clip = it.clip || 12, cut = lines.length > clip && !all, shown = (cut ? lines.slice(0, clip) : lines).join('\n');
    return `${line}<pre class="opened${it.err ? ' err' : ''}${it.code ? ' src' : ''}">${it.code ? syntax(shown) : esc(shown)}</pre>${lines.length > clip ? `<button class="allb" data-do="showall:${key}">${cut ? `Show all ${lines.length} lines` : 'Show less'}${ic(cut ? 'down' : 'up', 14)}</button>` : ''}`;
  };
  const count = calls => Object.entries(calls.reduce((n, c) => ({ ...n, [c.tool]: (n[c.tool] || 0) + 1 }), {})).map(([t, n]) => `${t} ${n}`).join(' · ');
  // What was said, one item each, like for like with today's phone: a rule for a day and for what is new; his words
  // as a block with his rail and the time; a reply as plain Markdown; thinking and each tool call as a line; three or
  // more calls in a row as one run line that opens to a line per call; a question it asks, as a block with its
  // options; a blueprint it attached, as a card of the drawing. Words he sent from his phone say so beside YOU,
  // under the phone's icon, and words he said about a pin name the pin. Every piece a reply names stands in a strip above its words, where a finger can press it; in the words it
  // is only drawn. o.open and o.all hold what he has opened and shown in full.
  const said = (m, cid, base, t, i, o) => {
    const key = `${cid}:${i}`, open = k => (k in o.open ? o.open[k] : undefined), time = t.t ? `<time>${t.t}</time>` : '';
    // what he says when he starts a conversation, and what a conversation that needs him said, are kept as who and text
    const it = t.k ? t : t.who === 'you' ? { k: 'you', text: t.text, inv: t.inv } : { k: 'reply', md: t.text, strip: t.strip, inv: t.inv };
    if (it.k === 'day') return `<div class="rule"><span>${it.text}</span></div>`;
    if (it.k === 'new') return '<div class="rule new"><span>new since you looked</span></div>';
    if (it.k === 'you') return `<div class="block you" data-turn="${i}"><div class="bh">${ic(it.phone ? 'phone' : 'person', 14, 1.8)}<b>YOU</b>${it.phone ? '<span>· from your phone</span>' : ''}${it.pin ? `<span>· on ${it.pin}</span>` : ''}${time}</div><p>${esc(it.text)}${it.inv ? dag : ''}</p></div>`;
    if (it.k === 'ask') return `<div class="block qn"><div class="bh">${A.sealSVG(m.convos.find(c => c.id === cid).code, 16)}<b>ASKS</b>${time}</div><p>${esc(it.q)}${it.inv ? dag : ''}</p><div class="opts">${it.options.map((op, n) => `<button data-do="reply:${n}"><b>${op[0]}</b>${op[1] ? `<i>${op[1]}</i>` : ''}</button>`).join('')}</div></div>`;
    if (it.k === 'think') return `<div class="line thinking">${ic('think', 12)}thinking</div>`;
    // a blueprint the conversation attached, or a revision of one: a small card of the drawing, which opens the
    // design's card at that sheet
    if (it.k === 'art') { const d = m.designs.find(x => x.id === it.design), bp = B.of(d), sh = bp.sheets.find(x => x.id === it.sheet); return `<a class="artc" data-do="bpopen:${d.id}:${sh.id}:${it.rev}"><div class="fth">${B.sheet(bp, d, sh, { z: (V.W - 30) / (sh.tw ? sh.tw + 40 : 900), layer: 'now', at: 0, rev: it.rev, pin: null, thumb: true })}</div><span><i>${it.rev > 1 ? `revision ${it.rev}` : 'a blueprint'}</i><b>${sh.nm}</b><em>Open${ic('right', 14)}</em></span></a>`; }
    if (it.k === 'tool') return `<div class="body">${toolLine(it, i, open(key) ?? it.open, o.all[key])}</div>`;
    if (it.k === 'run') {
      const shown = open(key) ?? it.open, live = it.calls.some(c => c.running);
      return `<div class="body"><button class="line runl${live ? ' running' : ''}" data-do="unfold:${i}" aria-expanded="${!!shown}"><b>${it.calls.length} tool calls</b><span class="in">${count(it.calls)}</span>${live ? '<span class="rmark">running</span>' : ''}<span class="dots3">${it.calls.map(c => `<i class="${c.err ? 'failed' : c.running ? 'running' : 'ok'}"></i>`).join('')}</span>${ic(shown ? 'down' : 'right', 12)}</button>${shown ? `<div class="calls">${it.calls.map((c, n) => toolLine(c, `${i}.${n}`, open(`${key}.${n}`) ?? c.open, o.all[`${key}.${n}`])).join('')}</div>` : ''}</div>`;
    }
    const named = [...new Set([...(it.strip || []), ...[...it.md.matchAll(/\{([\w-]+)\}/g)].map(x => x[1])])];
    return `<div class="reply${it.live ? ' live' : ''}" data-turn="${i}">${named.length ? `<div class="chips">${named.map(id => chip(m, id, base)).join('')}</div>` : ''}${md(m, it.md).replace(/<\/p>$/, `${it.inv ? dag : ''}${it.live ? '<i class="caret"></i>' : ''}</p>`)}</div>`;
  };
  // A conversation, full screen. Its head is one row and takes no more height than that: the way back, its seal (an
  // arc turns round it while it works), its code, its state, its context, its title, how many designs it steers, a
  // red chip for anything on its machine that has gone red, and More; under the row, why it could not start, if it
  // could not. A press on the row pulls the whole head down over what was said, as a sheet: what it is doing now
  // and its directory; its description; what it steers, as chips; the machine band; the account band. A touch
  // outside the sheet,
  // or a second press on the row, puts it back. Under the head, on the page's ground, what was said. Then the dock:
  // what runs under it, what needs him or is ready, its state with Interrupt, what he asked about (only when Ask
  // about this brought him here), and the composer.
  // o: ref (the piece he asked about), turns, head (the whole head is down), seen, open, all.
  V.conv = (m, cid, o) => {
    const c = m.convos.find(x => x.id === cid), k = code(c), base = 'conv:' + cid + (o.ref ? ':' + o.ref : ''), ids = lineageIds(m, cid), ref = o.ref && F.find(m, o.ref), h = W.HEADS[cid] || W.HEADS[''];
    const working = c.state === 'working', down = c.state === 'failed', need = m.needs.find(w => w.conv === cid), ready = F.ready(m).find(d => d.conv === cid), n = m.needs.length;
    const turns = (o.turns || (need ? W.NEEDS.talk : W.TRANSCRIPT[cid]) || []).filter(t => !(o.seen && t.k === 'new'));
    const steered = m.designs.filter(d => d.conv === cid).length, red = V.alerts(m, cid);
    return `<div class="talk${working ? ' working' : ''}" style="--h:${k.hue}">
      <div class="chead">
        <div class="crow"><a class="back" data-go="${V.H}" aria-label="Back to the field">${ic('left', 22)}</a>
          <div class="headrow" role="button" data-go="${o.head ? base : base + '/head'}" aria-expanded="${!!o.head}" aria-label="${o.head ? 'Put the head back' : 'The whole head: its description, what it steers, its machine and its account'}"><span class="sealwrap">${A.sealSVG(c.code, 40)}<i class="spin"></i></span>
            <div class="tt"><div class="code"><b>${k.name}${dag}</b><span class="st${c.asks ? ' asks' : ` s-${c.state}`}">${says(c)}${working && !c.asks ? '<i class="wd"><s></s><s></s><s></s></i>' : ''}</span>${context(cid)}${ic(o.head ? 'up' : 'down', 14)}</div><h3>${c.title}${c.inv ? dag : ''}</h3>
              ${steered || red ? `<div class="hchips">${steered ? `<span class="sn">steers ${steered}</span>` : ''}<span class="alerts">${red}</span></div>` : ''}</div></div>
          ${n ? `<a class="loud" data-go="${V.H}" aria-label="${n} need${n > 1 ? '' : 's'} you"><b>${n}</b></a>` : ''}<a class="x" data-go="${base}/more" aria-label="More">${ic('more', 22, 3.4)}</a></div>
        ${down ? `<p class="cnote" role="alert">It couldn’t start: ${c.host} didn’t respond.</p>` : ''}
        <div class="hpanel"${o.head ? '' : ' hidden'}><div class="pwhere">${working && h.doing ? `<span class="doing">${h.doing}</span>` : ''}<span class="place">~/Personal/orrery</span></div>
          ${c.now ? `<p class="cdesc">${c.now}</p>` : ''}${c.label !== c.title ? named(c.label) : ''}
          <nav class="lin" aria-label="What ${k.name} steers">${ids.length ? '<span class="lbl">Steers</span>' : ''}${ids.length ? ids.map(id => chip(m, id, base, true)).join('') : '<span class="quiet">It steers no work yet.</span>'}</nav>
          ${hostBand(c.host, down)}${accountBand(cid)}</div>
      </div>
      ${o.head ? '<div class="hveil" aria-label="Put the head back"></div>' : ''}
      <div class="turns">${turns.map((t, i) => said(m, cid, base, t, i, o)).join('')}</div>
      <footer>${working && h.runs ? h.runs.map(r => `<div class="aline">${ic('agent', 14, 1.8)}<b>${r.who}</b><i>${r.clock}</i><span>${r.what}</span></div>`).join('') : ''}
        ${need ? `<a class="waitband" data-go="${base}/ask:${need.key}">${ic('right', 16, 2.4)}<span><b>It needs you: ${need.q}${dag}</b> Answer</span></a>` : ready ? `<div class="calmband">${calmLine(`${base}/card:${ready.id}`, `“${ready.nm}” is ready to begin.`, 'Read it')}</div>` : ''}
        ${working ? '<div class="sline"><i class="dotl"></i><span>working</span><button><span>Interrupt</span></button></div>' : ''}
        ${ref ? `<div class="aboutl"><i>About</i>${ref.kind === 'design' ? miniDesign(ref.d, 22) : A.sigilSVG(ref.p.sig, 18)}<b>${(ref.p || ref.d).nm}</b><a class="x" data-go="conv:${cid}" aria-label="Not about this">${ic('close', 18)}</a></div>` : ''}
        <div class="composer"><a class="linb" data-go="${base}/lineage" aria-label="${k.name}'s lineage">${ic('lineage', 22)}</a><div class="field"><span class="ph">Say something to ${k.name}</span></div><button class="send" aria-label="Send">${ic('send', 18, 2.4)}</button></div></footer>
    </div>`;
  };
  // More, from a conversation's head: what today's head keeps there, and help.
  V.more = (m, cid, base) => `<div class="pad"><div class="lbl">${code(m.convos.find(x => x.id === cid)).name}</div>${mrow(`data-go="${base}"`, 'find', 'Find in this conversation')}${mrow('data-do="seen"', 'check', 'Mark seen')}${mrow(`data-go="${base}"`, 'box', 'Archive')}${mrow(`data-go="${base}/help:conv"`, 'help', 'Help')}</div>`;
  // The lineage sheet: the conversation's description in full and its real name; its designs, and under each its
  // parts with their states (a landed design keeps to one line); the way to move its seal; and the account it
  // spends from.
  V.lineage = (m, cid, base) => {
    const c = m.convos.find(x => x.id === cid), k = code(c), ds = m.designs.filter(d => d.conv === cid).sort((a, b) => F.px(a.at)[0] - F.px(b.at)[0]);
    const block = d => `<section class="ib"><a class="ih" data-go="${base}/card:${d.id}">${miniDesign(d, 40)}<span><b>${d.nm}${d.inv ? dag : ''}</b><i class="st-${F.stateOf(d)}">${F.lineOf(d) || 'landed'}</i></span>${ic('right', 16)}</a>`
      + (F.stateOf(d) === 'gold' ? `<div class="pr quiet">${d.parts.length} part${d.parts.length > 1 ? 's' : ''} landed${d.parts.some(p => p.tag) ? ', newest ' + d.parts.map(p => p.tag).filter(Boolean).sort().pop() : ''}.</div>` : B.order(d).map(p => partRow(p, base)).join('') + (d.parts.length ? '' : '<div class="pr quiet">No contract yet.</div>')) + '</section>';
    return `<div class="pad" style="--h:${k.hue}">${c.now ? `<p class="sub">${c.now}</p>` : ''}${named(c.label)}<div class="lbl"><span><em>${k.name}</em> steers</span><b>${ds.length ? `${ds.length} design${ds.length > 1 ? 's' : ''}` : 'no work yet'}</b></div>${ds.map(block).join('')}
      ${mrow(`data-go="${V.H}/move:${cid}"`, 'move', `Move ${k.name} on the field…`)}</div>`;
  };

  // ------------------------------------------------------------------ moving and tying, by name
  const mrow = (go, icon, b) => `<a class="mrow" ${go}>${ic(icon, 22)}<span><b>${b}</b></span></a>`;
  V.menu = (m, id) => {
    const hit = F.find(m, id), c = hit.c, design = hit.kind === 'design';
    return `<div class="pad"><div class="lbl">${design ? hit.d.nm : code(c).name}</div>
      ${design ? mrow(`data-go="${V.H}/tie:${id}"`, 'knot', c ? 'Tie to another conversation…' : 'Tie to a conversation…') : ''}
      ${design && c ? mrow(`data-do="tie:${id}:"`, 'close', `Untie from ${code(c).name}`) : ''}
      ${mrow(`data-go="${V.H}/move:${id}"`, 'move', 'Move to another place…')}</div>`;
  };
  // Tying is two presses: the conversation, then a confirmation that says what moves before anything does.
  V.tie = (m, arg) => {
    const [id, cid] = arg.split(':'), { d, c: from } = F.find(m, id), to = m.convos.find(c => c.id === cid), running = d.parts.filter(p => p.st === 'quick' || p.st === 'wait');
    if (to) return `<div class="pad"><div class="lbl">Tie “${d.nm}” to ${code(to).name}?</div><p class="says">${code(to).name} will steer it${running.length ? `, including ${running.map(p => `“${p.nm}”`).join(' and ')}, which ${running.length > 1 ? 'are' : 'is'} building` : ''}.${from ? ` ${code(from).name} keeps its other work.` : ''}</p>
      <footer class="acts"><a class="btn" data-go="${V.H}/tie:${id}">Back</a><a class="btn pri" data-do="tie:${id}:${cid}">Tie it to ${code(to).name}</a></footer></div>`;
    return `<div class="pad"><div class="lbl">Tie ${d.nm} to</div>${[...m.convos].sort((a, b) => fieldOrder(a) - fieldOrder(b)).map(c => `<a class="mrow${c.id === d.conv ? ' on' : ''}" ${c.id === d.conv ? '' : `data-go="${V.H}/tie:${id}:${c.id}"`} style="--h:${code(c).hue}">${A.sealSVG(c.code, 36)}<span><b>${c.title}</b><i class="code">${code(c).name}</i></span>${c.id === d.conv ? '<em>steers it now</em>' : ''}</a>`).join('')}</div>`;
  };
  // While he chooses a place: what he is placing, the cluster it would join when he came from one, and the one
  // press that puts it there.
  V.placing = (name, chosen, into) => `<div class="placing"><div><b>${chosen ? `Put ${name} here?` : `Tap a place for ${name}`}</b>${chosen && into ? `<i>It joins ${into}.</i>` : ''}</div><a class="btn" data-do="unplace">Cancel</a>${chosen ? '<a class="btn pri" data-do="place">Put it here</a>' : ''}</div>`;
  // The line that stays after something he did, until he does something else: what happened, and Undo.
  V.toast = text => `<div class="toast"><span>${text}</span><a class="btn" data-do="undo">${ic('undo', 18)}Undo</a></div>`;

  // ------------------------------------------------------------------ finding: a code is a key
  // With nothing typed: every seal, in the order they sit in the field, one press each. Typed: conversations by
  // code, title or real name, then work on the plate by title or real name, then work that landed and was put away. The best match is nearest the
  // thumb, just above the field he types in.
  V.find = (m, q) => {
    const input = `<div class="findin">${ic('find', 20)}<input class="inp" placeholder="A code, a name, a tag" value="${esc(q)}" autocomplete="off"><a class="x" data-go="${V.H}" aria-label="Close">${ic('close', 20)}</a></div><div class="kbd">keyboard</div>`;
    if (!q) return `<div class="find"><div class="grid">${[...m.convos].sort((a, b) => fieldOrder(a) - fieldOrder(b)).map(c => `<a class="gs${c.asks ? ' asks' : ''}" data-go="conv:${c.id}" style="--h:${code(c).hue}">${A.sealSVG(c.code, 40)}<b>${code(c).name}</b></a>`).join('')}</div>${input}</div>`;
    // a name that starts with what he typed is best, then a word in it; a title or a tag counts only once he has typed three letters
    const s = q.toLowerCase(), at = w => (w || '').toLowerCase().indexOf(s), word = (w, i) => /[\s,&-]/.test(w[i - 1]);
    const score = (name, ...more) => Math.max(at(name) === 0 ? 100 : at(name) > 0 && word(name, at(name)) ? 60 : at(name) > 0 && s.length > 2 ? 30 : 0, ...more.map(w => (s.length > 2 && at(w) >= 0 ? (at(w) === 0 || word(w, at(w)) ? 40 : 22) : 0)));
    const hits = [
      ...m.convos.map(c => ({ n: score(code(c).name, c.title, c.label) + 20, html: `<a class="fr" data-go="conv:${c.id}" style="--h:${code(c).hue}">${A.sealSVG(c.code, 36)}<span><b>${c.title}</b><i class="code">${code(c).name}</i></span><em>${says(c)}</em></a>` })),
      ...m.designs.map(d => ({ n: score(d.nm, d.real) + 10, html: `<a class="fr" data-go="${V.H}/card:${d.id}">${miniDesign(d, 36)}<span><b>${d.nm}</b>${d.why ? `<i>${d.why}</i>` : ''}</span><em>${listSays(d)}</em></a>` })),
      ...m.designs.flatMap(d => (F.stateOf(d) === 'gold' && d.parts.length === 1 ? [] : d.parts.map(p => ({ n: score(p.nm, p.real, p.tag), html: `<a class="fr" data-go="${V.H}/card:${p.id}">${miniAtom(p, 32)}<span><b>${p.nm}</b><i>${p.tag && p.tag.toLowerCase().includes(s) ? p.tag + ' · ' : ''}part of ${d.nm}</i></span><em>${stKick[p.st].toLowerCase()}</em></a>` })))),
      ...m.shelf.map(r => { const tags = r.parts.map(p => p.tag).filter(Boolean); return { n: score(r.title, ...tags) - 5, html: `<div class="fr away"><span class="big sm">${A.sigilSVG(A.sigilFor(r.title), 20)}</span><span><b>${r.title}</b><i>landed and put away${dag}${tags.length ? ' · ' + tags[tags.length - 1] : ''}</i></span></div>` }; }),
    ].filter(h => h.n > 20).sort((a, b) => b.n - a.n).slice(0, 7);
    return `<div class="find">${hits.length ? `<div class="hits">${hits.reverse().map(h => h.html).join('')}</div>` : `<p class="foot none">Nothing in this project is called “${esc(q)}”.</p>`}${input}</div>`;
  };

  // ------------------------------------------------------------------ making something, at a place
  // From "+" or a hold on empty field. Two offers, and no more words than their names: ask the nearest
  // conversation for a design here (a dotted line on the field runs to its seal), or start a new conversation here.
  V.here = near => `<div class="pad"><a class="mrow" data-go="${V.H}/design" style="--h:${code(near).hue}">${A.sealSVG(near.code, 36)}<span><b>Ask ${code(near).name} for a design here</b></span></a><a class="mrow" data-go="${V.H}/new">${ic('plus', 22)}<span><b>Start a new conversation here</b></span></a></div>`;
  // Nothing is made without a title and a description. He types one line; Draft has a model write both from it;
  // both are his to change, and neither may be empty: until then the button that makes the thing is off. The words
  // and the steps are the desk's. o: what he typed, the step he is at, the title and description, and, for a
  // conversation, the symbol and colour he chose (none: left to chance). by: who drafts.
  const off = ok => (ok ? '' : ' off');
  const drafting = (o, by, ask, act, label) => `${o.from ? '' : `<input class="inp what" placeholder="${ask}" value="${esc(o.text)}" autocomplete="off">`}
    ${o.step ? `<label class="fl"><span class="lbl">Title</span><input class="inp title" value="${esc(o.title)}" placeholder="Required" autocomplete="off"></label>
    <label class="fl"><span class="lbl">Description</span><textarea class="inp why" rows="3" placeholder="Required: what it is and why">${esc(o.why)}</textarea></label>
    <div class="row2"><span class="hint">drafted by ${by}${dag}</span><a class="btn pri make${off(o.title.trim() && o.why.trim())}" data-do="${act}">${label}</a></div>`
    : `<div class="row2"><i></i><a class="btn pri make${off(o.text.trim())}" data-do="draft">Draft</a></div>`}<div class="kbd">keyboard</div>`;
  // codes: symbols not yet given.
  V.fresh = (o, codes) => { const seal = k => k + (o.hue === null ? '' : '@' + o.hue); return `<div class="fresh"><div class="lbl">${o.from ? 'A conversation for this design' : 'A new conversation'}</div>
    <div class="codes"><span class="lbl">symbol</span><button class="any${o.sym ? '' : ' on'}" data-do="sym:" aria-label="Any symbol">${ic('dice', 20, 1.8)}</button>${codes.map(k => `<button class="${o.sym === k ? 'on' : ''}" data-do="sym:${k}" aria-label="${A.code(k).name}">${A.sealSVG(seal(k), 30)}</button>`).join('')}</div>
    <div class="codes"><span class="lbl">colour</span><button class="any${o.hue === null ? ' on' : ''}" data-do="hue:" aria-label="Any colour">${ic('dice', 20, 1.8)}</button>${A.HUES.map((h, i) => `<button class="sw${o.hue === i ? ' on' : ''}" data-do="hue:${i}" style="--h:${h}" aria-label="Colour ${i + 1}"><i></i></button>`).join('')}</div>
    ${drafting(o, 'Haiku', 'What is it about?', 'start', 'Start')}</div>`; };
  V.design = (o, near) => `<div class="fresh"><div class="lbl"><span>A design, asked of <em style="color:${code(near).hue}">${code(near).name}</em></span></div>${drafting(o, code(near).name, 'What should it build?', 'lay', 'Create')}</div>`;

  // ------------------------------------------------------------------ help, on demand
  // Nothing on any screen teaches itself. "?" opens what the marks on this screen mean and what a finger does here.
  const HELP = {
    field: m => ({ title: 'The field', marks: [
      [A.sealSVG(m.convos[0].code, 28), 'A conversation, by its colour and symbol. A dashed ring: it’s working. A red cross: it couldn’t start.'],
      [miniDesign(m.designs.find(d => d.parts.length > 1), 30), 'A design. Its rim has a segment for each part. A cord ties it to the conversation that steers it.'],
      [miniAtom({ st: 'mould', sig: 'flask@24,24,44' }), 'A part that is proposed.'], [miniAtom({ st: 'lead', sig: 'flask@24,24,44' }), 'Not started.'],
      [miniAtom({ st: 'quick', sig: 'flask@24,24,44', holder: 'implementer', age: 0 }), 'Building. It’s brightest just after it moves.'], [miniAtom({ st: 'quick', sig: 'flask@24,24,44', holder: '', age: 40 }), 'Stalled: no step is running.'],
      [miniAtom({ st: 'gold', sig: 'flask@24,24,44' }), 'Landed.'], [miniAtom({ st: 'wait', sig: 'flask@24,24,44' }), 'Needs you. Nothing else is this colour.'],
      [swatch(m.clusters[0].hue, 26), 'A cluster: pieces that stand near each other, under one name.'], [`<b class="hd">${dag}</b>`, 'Invented for this drawing.'],
    ], does: [['Drag', 'Look around.'], ['Pinch', 'Zoom. Nearer, pieces say more.'], ['Tap a piece', 'Open it.'], ['Tap a cluster’s name', 'Rename it, recolour it, add to it.'], ['Tap the centre mark', 'What changed since you looked.'],
      ['Hold a conversation or a design', 'Move it, or tie it to another conversation.'], ['Hold empty field', 'Ask for a design there, or start a conversation.'], ['Drag the sheet’s handle', 'Fold the list away, or open it whole.']] }),
    card: () => ({ title: 'A card', marks: [['<span class="hs on">Build</span>', 'The stage a part is in, of the 6 it passes through.'], ['<span class="hbar"><s></s></span>', 'tasks: built, of those planned. proven: requirements proven, of those in the contract.'], ['<span class="hchip">Part 2 of 4</span>', 'Where a part stands in its design, under the design’s own row. Tap it for all the parts, by title.'],
      ['<span class="hink i-was"></span>', 'On a blueprint: what is there now.'], ['<span class="hink i-todo"></span>', 'What will be.'], ['<span class="hink i-set" style="--t:#6aa5ff"></span>', 'What a part has changed, in that part’s colour: a wash while it is built, solid once it lands.'], ['<span class="hink i-wont"></span>', 'What won’t be built.'],
      ['<span class="pin maj"><b>1</b></span>', 'Something that must be true, on the thing it is about. Gold with a tick once a judge says it holds.']], wide: true,
      does: [['Swipe sideways', 'The next part, in start order.'], ['Tap a part’s row', 'Open that part.'], ['Slide a sheet', 'Read it at full size. The map over it shows where you are; tap the map to go there.'], ['Tap a pin, or its words', 'Go to it, and say what should change.'], ['Before, Blueprint, Now', 'What is there, what will be, and what has been built so far.'], [ic('spot', 20), 'Show it on the field.'], [ic('more', 20, 3.4), 'Move the design, or tie it.'], ['Drag the handle down', 'Close.']] }),
    conv: () => ({ title: 'A conversation', marks: [['<span class="sn">steers 3</span>', 'How many designs it steers. They are in its head, and in its lineage.'], ['<span class="ctx l-ok"><u><s class="on"></s><s class="on"></s><s></s><s></s><s></s></u></span>', 'How full its context is. Yellow from 60%, red from 80%.'], ['<span class="alert">cpu 96%</span>', 'Something on its machine is at 90% or over.'],
      ['<span class="hchip">chip</span>', 'A design or a part it steers, as it stands now. One being built says what the work is doing.'], ['<span class="htool"></span>', 'A tool call. Its colour is its kind: search, change, run, read, delegate.']], wide: true,
      does: [['Tap the head', 'Pull it down whole: the description, what it steers, the machine, the account.'], ['Touch outside it', 'Put it back.'], ['Tap a tool line', 'Its result. A change opens to its diff.'], ['Tap a chip', 'Open that piece.'], [ic('more', 20, 3.4), 'Find, mark seen, archive.'], [ic('lineage', 20), 'Everything it steers.'], [ic('left', 20), 'Back to the field.']] }),
    cluster: () => ({ title: 'A cluster', marks: [[swatch(W.CLUSTER_HUES[0], 26), 'Its tint, on the field and in the list.']], does: [['Tap a tint', 'Recolour it.'], ['Rename', 'Your name stays until you hand it back to Haiku.'], ['Add a piece', 'Set a conversation or a design down inside it.']] }),
    reorg: () => ({ title: 'Reorganize', marks: [['<span class="hring"></span>', 'Where a piece would stand. A dotted line runs from where it stands now.'], ['<span class="hring sq"></span>', 'The cluster that would result.']], does: [['Tap a switch', 'Take that suggestion, or leave it out.'], ['Tap a row', 'Look at it on the field.'], ['Accept', 'Move the pieces. Undo puts them back.']] }),
    since: () => ({ title: 'What changed', marks: [['<span class="hring w"></span>', 'Work moved.'], ['<span class="hring r"></span>', 'A conversation couldn’t start.']], does: [['Next, or swipe sideways', 'The next change.'], [ic('play', 20), 'Play it again.'], ['Open', 'The piece it happened to.']] }),
    here: () => ({ title: 'Making something here', marks: [['<span class="hring"></span>', 'Where it would stand.'], ['<span class="hline"></span>', 'The nearest conversation, which would be asked.']], does: [['Hold empty field', 'Choose another place.'], ['Draft', 'A model writes the title and the description from your line. Change either. Neither can be empty.']] }),
  };
  // arg: the over he asked from, which is where closing returns him ("" on the field, "conv" in a conversation).
  V.help = (m, arg, base) => {
    const ctx = arg.split(':')[0], h = HELP[HELP[ctx] ? ctx : { new: 'here', design: 'here' }[ctx] || 'field'](m);
    return `<div class="pad help${h.wide ? ' wide' : ''}"><div class="lbl"><span>Help · ${h.title}</span><a class="x" data-go="${!arg || arg === 'conv' ? base : `${base}/${arg}`}" aria-label="Close">${ic('close', 20)}</a></div>
      <h4>Marks</h4>${h.marks.map(([pic, text]) => `<div class="hm"><span class="hp">${pic}</span><span>${text}</span></div>`).join('')}
      <h4>What a finger does</h4>${h.does.map(([what, text]) => `<div class="hm"><b>${what}</b><span>${text}</span></div>`).join('')}</div>`;
  };

  // ------------------------------------------------------------------ the project switch, and the wireframe's own index
  // The projects (the desk's list): one card each, this one first, with its minimap, its name, its path, what it is,
  // and how much in it is building, ready and needing him. This one also names the account its directory spends
  // from, which is the only place usage shows outside a conversation.
  V.projects = m => {
    const [cur, ...rest] = W.PROJECTS, a = W.ACCOUNT;
    return `<div class="pad"><div class="lbl">Projects</div>
      <div class="pj cur">${minimap(m, 96, 64)}<span class="pw"><b>${cur.name}</b><code>${cur.path}</code><p>${cur.desc}</p>${counts(F.building(m), F.ready(m).length, m.needs.length)}</span>
        <div class="pacct" style="--ah:${a.hue}"><span class="lbl">spends from</span><i class="adot"></i><b>${a.name}${dag}</b><em>${a.group}</em><span class="meters">${quota(a)}</span></div></div>
      ${rest.map(pr => `<div class="pj">${fakemap(pr, 96, 64)}<span class="pw"><b>${pr.name}</b><code>${pr.path}</code><p>${pr.desc}${dag}</p>${counts(...pr.count)}</span></div>`).join('')}</div>`;
  };
  V.SCENES = [['home', 'Home: what is being built, the clusters, the field above'], ['field', 'The field, whole screen'], ['home/card:fleet-skew-engine', 'A part being built, one tap from the field'], ['conv:d8cfd49a', 'A conversation: Mars, working, and what it said'], ['conv:d8cfd49a/head', 'Its whole head, pulled down: description, Steers, machine, account'], ['conv:2b205aae', 'A conversation on a machine at its limit: Water'], ['conv:55642ea1', 'A conversation asks a question of its own: Venus'], ['conv:712d8a34', 'A conversation that could not start'], ['conv:d8cfd49a:fleet-skew-engine', 'A conversation, asked about a part'],
    ['many', 'Five parts being built, one of them stalled'], ['many/card:orrery-stage-android-held', 'A stalled part'], ['needs', 'The rare day: a part cannot go on without him'], ['needs/ask:fleet-skew-engine', 'Its Ask'], ['notify', 'Android: the notification, that day only'],
    ['widget', 'Android: the home-screen widget'], ['widget:needs', 'The widget on the rare day'], ['tile', 'Android: the quick-settings tile'], ['tile:needs', 'The tile on the rare day'], ['widget:accept', 'The widget with a proposal ready'], ['accept', 'A proposal ready to begin, as on Nov 26'], ['accept/card:accounts-round9', 'Its contract, as blueprints'], ['mid/card:accounts-round9', 'The same contract, part built: the sheets fill in'], ['mid/card:accounts-round9-web-head', 'A part’s share of the blueprints'], ['measure/card:deck-payoff', 'A contract that is a number to measure'], ['scenario/card:login-gate', 'A contract that is a scenario, with a goal nothing shows is done'], ['conv:00e75975', 'A conversation that names a part another steers: a look'], ['conv:7c0c46d4', 'A conversation that attached blueprints'], ['accept/card:accounts-round9', 'The proposal card'], ['home/card:accounts-round9', 'A design’s card'],
    ['home/cluster:d8cfd49a', 'A cluster: rename, recolour, add'], ['home/reorg', 'Reorganize: Haiku suggests, he accepts'], ['home/since:0', 'Since he looked: a replay in steps'], ['home/find', 'Find: every seal'], ['home/here', 'Making something: a design, or a conversation'], ['home/help:', 'Help, on demand'], ['home/menu:limit-forecast', 'Move to… and Tie to…'],
    ['scale', 'Thirty conversations, a hundred designs'], ['scale/find:gate', 'At scale: finding']];
  V.scenes = () => `<div class="pad"><div class="lbl">Wireframe scenes${dag}</div>${V.SCENES.map(([go, t]) => `<a class="mrow slim" data-go="${go}"><span><b>${t}</b></span></a>`).join('')}</div>`;

  // ------------------------------------------------------------------ Android's own surfaces
  // Drawn as the system draws them, in the system's type and shapes, so none is taken for Orrery's screen.
  const sysbar = n => `<div class="sbar"><span>${n.time}</span><span>5G ▮▮▮ 82%</span></div>`;
  // The notification. Orrery sends one only on the day a part cannot go on without him, and it grows. Collapsed:
  // the question and why it is his. Expanded: the difference, each choice with whether it can be undone, and the
  // recommendation. It answers nothing: what needs him may not be undoable, so its one action opens the Ask.
  // phase: closed or open.
  V.shade = (m, phase) => {
    const n = K.NOTICE, w = m.asked[0], a = V.askOf(m, w.key), c = m.convos.find(x => x.id === a.conv);
    const head = `<div class="nh"><span class="napp">${mark(18)}</span><span>${n.app} · ${n.time}</span><button class="nexp" data-go="notify${phase === 'closed' ? ':open' : ''}" aria-label="${phase === 'closed' ? 'Expand' : 'Collapse'}">${ic(phase === 'closed' ? 'down' : 'up', 16, 2.4)}</button></div>`;
    const more = phase === 'open' ? `<div class="nbig"><p>${a.a.when}: ${a.a.what}. ${a.b.when}: ${a.b.what}.</p>${a.choices.map(ch => `<p><b>${ch.act}.</b> ${ch.then} ${ch.undo}</p>`).join('')}<p>${a.rec[0]} ${a.rec[1]}</p></div><div class="na"><button data-do="openask:${w.key}">Open</button></div>` : '';
    return `${sysbar(n)}<div class="clock"><b>${n.time}</b><span>Wed, Dec 2</span></div>
      <div class="note" data-do="openask:${w.key}">${head}<div class="nrow"><div class="ntext"><div class="nt">${a.q}</div><div class="nx">${w.sub}</div>${more}</div>${A.sealSVG(c.code, 44)}</div></div>
      <p class="wfnote">${dag} The Android notification shade, on the rare day a part can’t go on without you. Orrery sends no other notification. The arrow grows it. It answers nothing from here: Open, or its body, opens the Ask in the app.</p>`;
  };
  // The home-screen widget: what is being built now, outside the app. A row opens that part's card; the count
  // opens home. On the rare day, what needs him comes first, in peach, and opens its Ask. A widget cannot be
  // swiped or held, so it answers nothing: it only opens.
  V.widget = m => {
    const n = K.NOTICE, now = F.live(m).filter(x => !F.orphan(x.p)), need = m.needs.length, apps = k => `<div class="apps">${Array.from({ length: k }, () => '<i></i>').join('')}</div>`;
    const count = need ? `<span class="loud"><b>${need}</b>need${need > 1 ? '' : 's'} you</span>` : `<span class="built"><b>${now.length}</b>building</span>`;
    const ask = w => { const c = m.convos.find(x => x.id === w.conv); return `<a class="wgrow need" data-do="openask:${w.key}" style="--h:${code(c).hue}">${A.sealSVG(c.code, 34)}<span><b>${w.q}</b><i>${meta(m, w)}</i></span></a>`; };
    const ready = F.ready(m), begin = d => readyRow(m, d, `data-do="opencard:${d.id}"`).replace('class="ready"', 'class="wgrow"');
    const row = ({ p }) => `<a class="wgrow" data-do="opencard:${p.id}" style="--warm:${F.warmth(p)}">${miniAtom(p, 30)}<span><b>${p.nm}</b><i><em>${F.stepOf(p)}</em> · ${F.whoOf(p)}</i></span></a>`;
    return `${sysbar(n)}<div class="launcher">${apps(4)}
      <div class="wg"><a class="wghead" data-do="openhome">${mark(22)}<b>orrery</b>${count}</a>${m.needs.map(ask).join('')}${ready.map(begin).join('')}${now.slice(0, 3 - need - ready.length).map(row).join('')}
        <a class="wgsince" data-do="opensince"><u></u>Since ${W.SINCE.when}: ${W.SINCE.events.length} changes</a></div>
      <div class="wgrow2">${apps(2)}<a class="wg small" data-do="openhome">${mark(26)}${count}</a></div>${apps(4)}</div>
      <p class="wfnote">${dag} An Android home screen, with the widget at two sizes. A row opens that part’s card in the app, and the count opens home.${need ? ' The peach row opens its Ask.' : ready.length ? ' The first row opens the proposal.' : ''}</p>`;
  };
  // The quick-settings tile: how much is being built, or that a proposal is ready, as its second line. It is lit
  // only while something needs him, and a press then opens that Ask; on any other day a press opens home, or the
  // proposal. The system colours a tile, so it is not peach.
  V.tile = m => {
    const n = K.NOTICE, w = m.needs[0], r = F.ready(m), tile = (label, sub, on, act = '') => `<a class="qs${on ? ' on' : ''}"${act}><i></i><span><b>${label}</b>${sub ? `<em>${sub}</em>` : ''}</span></a>`;
    return `${sysbar(n)}<div class="qsp"><div class="bright"><i></i></div><div class="qsg">${tile('Internet', 'home', true)}${tile('Bluetooth', '', false)}${tile('Do Not Disturb', '', false)}${tile('Flashlight', '', false)}
      ${tile('Orrery', w ? '1 needs you' : r.length ? `${r.length} ready to begin` : `${F.building(m)} building`, !!w, ` data-do="${w ? 'openask:' + w.key : r.length ? 'opencard:' + r[0].id : 'openhome'}"`)}${tile('Battery Saver', '', false)}</div></div>
      <p class="wfnote">${dag} Android quick settings. The Orrery tile says how much is being built${r.length ? ', or that a proposal is ready to begin' : ''}. ${w ? 'It’s lit because something needs you, and a press opens that Ask.' : `It lights only when something needs you. A press opens ${r.length ? 'the proposal' : 'home'}.`}</p>`;
  };
})();
