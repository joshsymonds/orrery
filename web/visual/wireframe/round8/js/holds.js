// Round 8 wireframe: other ways to show what a conversation holds. The owner found the action bar confusing ("Design"
// then "Its Epics") and too empty, and a lone running agent badly said by it. These are three alternatives to compare
// with it, each drawn from the same data the bar is drawn from: the conversation's designs, each design's epics, its
// sub-agents, and what it left running. None replaces the bar; QUESTIONS.md recommends one.
//
//   A, the column: a narrow column of words beside the conversation, a tree like the inbox's.
//   B, the shelf: a row under the title; a design is a capsule that holds its epics; the lit one is the pane's tab.
//   C, the work pane: one line in the title says what is held; one pane on the right is entered and drilled into.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon } = O;

  // holdsOf sorts what a conversation holds into its tree: each design with the epics that came from it, epics from
  // no design, sub-agents, what was left running.
  O.holdsOf = (w) => {
    const x = w || {};
    const epics = x.epics || [];
    const designs = (x.designs || []).map((d) => ({ ...d, epics: epics.filter((e) => e.of === d.slug) }));
    return { designs, loose: epics.filter((e) => !designs.some((d) => d.slug === e.of)), agents: x.agents || [], background: x.background || [] };
  };
  const count = (h) => h.designs.length + h.designs.reduce((n, d) => n + d.epics.length, 0) + h.loose.length + h.agents.length + h.background.length;
  const askOf = (x) => (x.asks && x.asks.length ? (typeof x.asks === 'string' ? x.asks : x.asks[0].asks) : '');
  const lit = (on) => (on ? ' data-lit' : '');

  // ---------- rows: the tree in words (A's column, C's overview, and the phone's fold) ----------

  // hrow draws one held thing as a row: its face, its name, its state in words, and under them what it asks or does.
  const hrow = (r, on) => `<a class="${cls('hrow', r.kind, r.tone, on && 'on')}" href="${O.go(r.go || 'hold-list-open')}"${lit(on)}>${r.face}<span class="${cls('nm', r.mono && 'mach')}">${esc(r.name)}</span><span class="st">${esc(r.state || '')}</span>`
    + `${when(r.sub, () => `<span class="${cls('sub', r.subMono && 'mach', r.tone === 'attention' && 'is-attention')}">${when(r.tone === 'attention', () => icon('question'))}${esc(r.sub)}</span>`)}</a>`;
  const designRow = (d, on) => hrow({ kind: 'design', tone: askOf(d) ? 'attention' : d.live ? 'live' : '', face: O.designFace(d.grid), name: d.slug, state: d.state, sub: askOf(d), go: d.go }, on === d.slug);
  const epicRowOf = (e, on) => hrow({ kind: 'epic', tone: askOf(e) ? 'attention' : '', face: O.rim(e.rim || { reqs: [] }), name: e.slug, state: e.state, sub: askOf(e), go: e.go }, on === e.slug);
  const agentRow = (t) => hrow({ kind: 'agent', face: O.stateGlyph('working'), name: t.desc, state: t.clock, sub: `${t.agent || 'agent'} · ${t.activity || ''}`, subMono: true, go: 'bar-agents' });
  const shellRow = (t) => hrow({ kind: 'shell', face: O.stateGlyph('idle'), name: t.desc, mono: true, state: t.clock, sub: t.activity && t.activity !== 'shell' ? t.activity : '', subMono: true, go: 'bar-running' });
  // holdRows draws the whole tree. A design's epics hang under it from a line, as they do in the inbox.
  O.holdRows = (w, on) => {
    const h = O.holdsOf(w);
    return each(h.designs, (d) => `<div class="hgroup"><span class="rlabel">design</span>${designRow(d, on)}${when(d.epics.length, () => `<div class="hkids" aria-label="the epics of ${esc(d.slug)}">${each(d.epics, (e) => epicRowOf(e, on))}</div>`)}</div>`)
      + when(h.loose.length, () => `<div class="hgroup"><span class="rlabel">${h.loose.length === 1 ? 'epic' : 'epics'}</span>${each(h.loose, (e) => epicRowOf(e, on))}</div>`)
      + when(h.agents.length, () => `<div class="hgroup"><span class="rlabel">${h.agents.length === 1 ? '1 sub-agent · this turn waits on it' : `${h.agents.length} sub-agents · this turn waits on them`}</span>${each(h.agents, agentRow)}</div>`)
      + when(h.background.length, () => `<div class="hgroup"><span class="rlabel">${h.background.length} left running</span>${each(h.background, shellRow)}</div>`);
  };

  // ---------- A: the column ----------

  // holdList draws alternative A at the desk: a column of words on the right. A conversation that holds nothing has
  // no column. The row whose pane is open is lit, on the pane's ground, and breaks the column's edge toward the pane.
  O.holdList = (w, on) => (count(O.holdsOf(w)) ? `<aside class="hlist" aria-label="what this conversation holds"><div class="hl-head"><span class="t-label">This conversation holds</span></div>${O.holdRows(w, on)}</aside>` : '');
  // sumWords says what is held in one line of words.
  const sumWords = (h) => [
    ...h.designs.map((d) => `${d.slug} · ${d.state}`), ...h.loose.map((e) => `${e.slug} · ${e.state}`),
    h.agents.length === 1 ? `1 sub-agent · ${h.agents[0].desc}` : h.agents.length ? `${h.agents.length} sub-agents` : '',
    h.background.length ? `${h.background.length} left running` : '',
  ].filter(Boolean);
  // holdFold draws A on touch: one line under the title that says what is held, unfolding to the same tree. With a
  // record open it is the line that names the record, and is lit.
  O.holdFold = (w, o = {}) => {
    const h = O.holdsOf(w);
    if (!count(h)) return '';
    const asks = h.designs.some((d) => askOf(d)) || h.designs.some((d) => d.epics.some((e) => askOf(e)));
    return `<div class="${cls('hfold', o.open && 'open', asks && 'attention')}"><a class="${cls('hf-line', o.on && 'on')}" href="${O.go(o.go || 'hold-list-design')}"${lit(o.on)}><span class="rlabel">holds</span><span class="hf-words">${esc(o.on ? o.onWords : sumWords(h).join(' · '))}</span>${icon(o.open ? 'chevronUp' : 'chevronDown')}</a>`
      + `${when(o.open, () => `<div class="hf-rows">${O.holdRows(w)}</div>`)}</div>`;
  };

  // ---------- B: the shelf ----------

  const chip = (c, on) => `<a class="${cls('hchip', c.kind, c.tone, on && 'on')}" href="${O.go(c.go || 'hold-shelf-open')}"${attrs({ title: c.title })}${lit(on)}>${c.face}<b class="${cls(c.mono && 'mach')}">${esc(c.name)}</b>${when(c.state, () => `<span class="${cls('st', c.stMono && 'mach')}">${esc(c.state)}</span>`)}${when(c.tone === 'attention', () => '<span class="q">?</span>')}</a>`;
  // shelf draws alternative B: a row under the conversation's title. A design is a capsule: its own chip, then its
  // epics inside the same outline, so a parent and its children are one object. Agents and what was left running are
  // a chip each, in words. A conversation that holds nothing has no shelf. The chip whose pane is open is a tab: on
  // the pane's ground, standing on the shelf's lower edge, joined to the pane under it.
  O.shelf = (w, on) => {
    const h = O.holdsOf(w);
    if (!count(h)) return '';
    const epicChip = (e) => chip({ kind: 'epic', tone: askOf(e) ? 'attention' : '', face: O.rim(e.rim || { reqs: [] }), name: e.slug, title: `${e.slug}: ${askOf(e) || e.state}`, go: e.go }, on === e.slug);
    const a = h.agents;
    const b = h.background;
    return `<nav class="shelf" aria-label="what this conversation holds"><span class="rlabel">holds</span>`
      + each(h.designs, (d) => `<span class="${cls('hcap', (on === d.slug || d.epics.some((e) => e.slug === on)) && 'has-on')}">${chip({ kind: 'design', tone: askOf(d) ? 'attention' : d.live ? 'live' : '', face: O.designFace(d.grid), name: d.slug, state: d.state, title: askOf(d) || d.state, go: d.go }, on === d.slug)}${each(d.epics, epicChip)}</span>`)
      + each(h.loose, epicChip)
      + when(a.length, () => chip({ kind: 'agents', tone: 'live', face: icon('agent'), name: a.length === 1 ? '1 sub-agent' : `${a.length} sub-agents`, state: a.length === 1 ? `${a[0].desc} · ${a[0].clock}` : a.map((t) => t.activity).filter(Boolean)[0], stMono: a.length > 1, go: 'bar-agents' }, on === 'agents'))
      + when(b.length, () => chip({ kind: 'running', face: icon('shell'), name: `${b.length} running`, state: b.length === 1 ? b[0].desc : '', stMono: true, go: 'bar-running' }, on === 'running'))
      + `</nav>`;
  };

  // ---------- C: the work pane ----------

  // holdSum draws alternative C's one line in the title row: what the conversation holds, in words. It opens the work
  // pane, and is lit while the pane is open. A conversation that holds nothing has no line.
  O.holdSum = (w, on, o = {}) => {
    const h = O.holdsOf(w);
    if (!count(h)) return '';
    const asks = h.designs.some((d) => askOf(d) || d.epics.some((e) => askOf(e)));
    return `<a class="${cls('hsum', on && 'on', asks && 'attention')}" href="${O.go(o.go || 'hold-pane-open')}"${lit(on)}><span class="rlabel">holds</span>`
      + each(h.designs, (d) => `<span class="hs-it">${O.designFace(d.grid)}<b>${esc(d.slug)}</b><span class="st">${esc(d.state)}</span></span>`)
      + each(h.loose, (e) => `<span class="hs-it">${O.rim(e.rim || { reqs: [] })}<b>${esc(e.slug)}</b></span>`)
      + when(h.agents.length, () => `<span class="hs-it">${icon('agent')}<b>${h.agents.length === 1 ? '1 sub-agent' : `${h.agents.length} sub-agents`}</b>${when(h.agents.length === 1, () => `<span class="st">${esc(h.agents[0].desc)} · ${esc(h.agents[0].clock)}</span>`)}</span>`)
      + when(h.background.length, () => `<span class="hs-it">${icon('shell')}<b>${h.background.length} running</b></span>`)
      + `${when(asks, () => '<span class="q">?</span>')}${icon(on ? 'chevronRight' : 'chevronDown')}</a>`;
  };
  // holdOverview draws the work pane's first page: everything held, as the tree in words. A row drills in; the pane's
  // head then says the way back.
  O.holdOverview = (w, o = {}) => O.page({ label: 'what this conversation holds', class: 'rpage', title: O.recordTitle({ kind: 'holds', face: icon('pools'), here: 'everything this conversation holds', one: true, close: o.close, window: false }), body: `<div class="spage"><div class="inner"><div class="hl-inpane">${O.holdRows(w)}</div></div></div>` });
  // holdCrumbs draws, on touch, the line that says where in the work pane a record is.
  O.holdCrumbs = (crumbs) => `<nav class="hcrumbs" aria-label="where in what this conversation holds" data-lit><span class="rlabel">holds</span>${each(crumbs, (c, i) => `${when(i, () => '<span class="sep">›</span>')}<a href="${O.go(c.go)}">${esc(c.t)}</a>`)}</nav>`;
})();
