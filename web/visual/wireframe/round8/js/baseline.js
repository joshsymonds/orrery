// Round 8 wireframe: the action bar, kept for one small baseline group. The owner removed the bar: what a conversation
// works on is now the subject in its head, and what runs under it is a line above its composer (shell.js). This file
// holds the bar exactly as the second revision drew it, the rail of tiles at the desk, the row of tabs on touch, the
// pane joined to its lit tile, so the baseline scenarios can show what was replaced. Nothing else draws from it.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon } = O;

  // lrow draws one row of a list panel: a state, what it is, how long, and a second line.
  const lrow = (state, title, age, l2) => `<div class="row"><span class="dot"></span>${state}<span class="title">${esc(title)}</span><span class="age">${esc(age || '')}</span>${when(l2, () => `<span class="l2 mach">${l2}</span>`)}</div>`;

  // ---------- the right rail and its panels ----------

  // activitiesOf gives what a conversation steers, as the right rail's tiles, in order: its contract, its epics, its
  // sub-agents, and what it left running. Each opens its own panel beside the conversation.
  // rimDot gives an epic's dot in a group's tile, from its rim: what its requirements say taken together.
  const rimDot = (r) => (!r ? '' : r.centre === 'ask' || r.reqs.includes('held') || r.reqs.includes('failed') ? 'attention' : r.reqs.length && r.reqs.every((x) => x === 'proven') ? 'ok' : r.reqs.includes('flight') || r.reqs.includes('proven') ? 'live' : '');
  O.activitiesOf = (w) => {
    if (!w) return [];
    const short = (slug) => slug.split('-')[0];
    return [
      // Round 8: the designs it works come first. A design's contracts are not tiles of their own: they are in its panel.
      ...(w.designs || []).map((d) => ({ key: d.slug, kind: 'design', icon: 'design', grid: d.grid, tone: d.asks && d.asks.length ? 'attention' : d.live ? 'live' : '', n: d.asks && d.asks.length ? '?' : '', dots: d.live ? ['live'] : undefined, cap: d.cap || d.slug, title: `${d.slug}: ${d.asks && d.asks.length ? d.asks[0].asks : d.state}`, go: d.go })),
      ...(w.contract ? [{ key: w.contract.slug, kind: 'contract', gauge: w.contract.gauge, tone: 'attention', n: '?', cap: short(w.contract.slug), title: `${w.contract.slug}: a contract waits for you`, go: w.contract.go }] : []),
      ...(w.epics || []).map((e) => ({ key: e.slug, kind: 'epic', of: e.of, gauge: e.gauge, rim: e.rim, dot: e.asks ? 'attention' : rimDot(e.rim), tone: e.asks ? 'attention' : '', n: e.asks ? '?' : '', cap: short(e.slug), title: `${e.slug}: ${e.asks || e.state}`, go: e.go })),
      ...(w.agents && w.agents.length ? [{ key: 'agents', kind: 'agents', icon: 'agent', tone: 'live', n: w.agents.length, nKind: 'live', cap: 'agents', title: `${w.agents.length} sub-agents running`, go: 'activity-open' }] : []),
      ...(w.background && w.background.length ? [{ key: 'running', kind: 'running', icon: 'shell', n: w.background.length, nKind: 'quiet', cap: 'running', title: `${w.background.length} left running`, go: 'activity-several' }] : []),
    ];
  };

  // railGroups gives the right rail's groups, each named once: the contract, the epics, the sub-agents, what was left
  // running. A group of more than three is one tile of dots, one dot per thing in its colour.
  const GROUP = { design: 'designs', contract: 'contract', epic: 'epics', agents: 'agents', running: 'running' };
  O.railGroups = (w) => {
    const all = O.activitiesOf(w);
    const groups = [];
    const push = (kind, items, kids) => { if (items.length) groups.push({ kind, items, kids }); };
    // Round 8: epics that came from a design's contracts are that design's children: their group follows the design's
    // tile, hangs from it by a line, and is named for it. With two designs each has its own.
    const designs = all.filter((a) => a.kind === 'design');
    designs.forEach((d) => { push('design', [d]); push('epic', all.filter((a) => a.kind === 'epic' && a.of === d.key), true); });
    push('contract', all.filter((a) => a.kind === 'contract'));
    push('epic', all.filter((a) => a.kind === 'epic' && !designs.some((d) => d.key === a.of)));
    push('agents', all.filter((a) => a.kind === 'agents'));
    push('running', all.filter((a) => a.kind === 'running'));
    return groups.map((g) => ({ ...g, label: g.kids ? (g.items.length === 1 ? 'its epic' : 'its epics') : g.kind === 'epic' && g.items.length === 1 ? 'epic' : g.kind === 'design' ? 'design' : GROUP[g.kind], many: g.items.length > 3 }));
  };
  // groupTile draws a many-thing group as one tile: a grid of dots, one per thing, and a count; it opens a picker.
  const DOT = { attention: 'attention', live: 'live', engine: 'engine', ok: 'ok', '': 'quiet' };
  const groupTile = (g, on, o = {}) => {
    const asks = g.items.filter((x) => x.tone === 'attention').length;
    const lit = g.items.find((x) => x.key === on);
    return `<${o.go ? 'a' : 'button'} class="${cls('tile-w', 'group', lit && 'on', lit && lit.tone)}"${attrs({ href: o.go ? O.go(o.go) : undefined, title: `${g.items.length} ${g.kids ? 'epics' : g.label}: ${g.items.map((x) => x.key).join(', ')}`, 'aria-label': `${g.items.length} ${g.kids ? 'epics' : g.label}` })}${lit ? ' data-lit' : ''}>`
      + `<span class="${cls('tile', asks && 'attention', lit && 'cur')}"><span class="dotgrid">${each(g.items.slice(0, 9), (x) => `<i class="${DOT[x.dot || x.tone] || 'quiet'}"></i>`)}</span>`
      + `<span class="${cls('n', asks ? '' : 'quiet')}">${asks ? '?' : g.items.length}</span></span><span class="cap">${g.items.length}</span></${o.go ? 'a' : 'button'}>`;
  };
  // railGroup draws one group: its name, then its tiles. A one-thing group of a list (agents, running) is named
  // by its group, so its tile has no word of its own; an epic's or a contract's tile keeps its short name.
  const railGroup = (g, on, o = {}) => `<div class="${cls('rgroup', g.kind, g.kids && 'kids')}"><span class="rlabel">${esc(g.label)}</span>`
    + `${g.many ? groupTile(g, on, { go: o.pickGo }) : each(g.items, (a) => O.tile({ ...a, wrap: true, cap: a.kind === 'epic' || a.kind === 'contract' || a.kind === 'design' ? a.cap : undefined, cur: a.key === on, on: a.key === on, tipSide: o.tipSide }))}`
    + `${when(o.pick, () => O.railPicker(g))}</div>`;

  // workRail draws the right rail: what the conversation steers, in named groups, always there; the thing whose panel
  // is open lit. With nothing started it is an empty rail, so the reading column is in the same place in every
  // conversation. o.pick: the group whose picker is open.
  O.workRail = (w, on, o = {}) => `<aside class="rail end" aria-label="what this conversation steers">${each(O.railGroups(w), (g) => railGroup(g, on, { tipSide: 'left', pickGo: 'baseline-bar-design', pick: o.pick === g.kind }))}</aside>`;

  // railPicker draws the picker a group of dots opens: each thing in the group, its state, and the way into its panel.
  O.railPicker = (g) => `<div class="rpick" role="menu"><div class="menu-head">${g.items.length} ${esc(g.kids ? 'epics of the design' : g.label)}</div>${each(g.items, (x) => `<a class="rpick-row" role="menuitem" href="${O.go(x.go)}">${x.rim ? O.rim(x.rim) : x.gauge ? O.gauge(x.gauge) : icon(x.icon || 'doc')}<span class="t">${esc(x.key)}</span><span class="${cls('s', x.tone === 'attention' && 'is-attention')}">${esc(x.title.split(': ').slice(1).join(': '))}</span></a>`)}</div>`;

  // tileStrip draws the same groups on touch, as a row under the title row; a tile opens its thing as a page, or a
  // list as a sheet.
  // Its last control folds the header away until you open it again (the same as the folded line's chevron).
  // Round 8: on touch the action bar is a row of tabs. The first is the conversation itself; then each thing it holds.
  // The lit tab is joined to what is under it, so an opened design, epic or list reads as part of the bar it came from.
  // o: { chat (the scenario the chat tab opens), fold (draw the control that hides the header) }
  O.tileStrip = (w, on, o = {}) => `<nav class="tilestrip tabs" aria-label="this conversation, and what it holds">`
    + `<div class="rgroup chat"><span class="rlabel">chat</span>${O.tile({ icon: 'chat', wrap: true, on: !on, cur: !on, title: 'The conversation', go: o.chat || 'baseline-bar-design' })}</div>`
    + `${each(O.railGroups(w), (g) => railGroup(g, on))}${when(o.fold !== false && !on, () => O.foldHead())}</nav>`;

  // sidePanel draws one thing opened from the right rail, beside the conversation. It lies on the rail's ground with
  // the thing inset as a card whose top edge takes the thing's colour, so it reads as the lit tile opened.
  // Round 8: the card has no line of its own toward the bar. It and its lit tile share one ground and one outline.
  O.sidePanel = (p) => `<aside class="${cls('page', 'side', 'rpanel')}" aria-label="${esc(p.label || 'panel')}"><div class="rcard">${p.page}</div></aside>`;

  // listPanel draws the panel of one of a conversation's lists: its sub-agents, or what it left running. At the desk it
  // is a side panel; on touch, a sheet.
  const LISTS = {
    agents: { name: 'Sub-agents', tone: 'live', note: () => 'This turn is waiting on them.', rows: (w) => each(w.agents, (t) => lrow(O.stateGlyph('working'), t.desc, t.clock, `<span class="name">${esc(t.agent || 'agent')}</span> ${esc(t.activity || '')}`)) },
    running: { name: 'Left running', tone: '', note: () => 'Nothing waits on these, and the session can be done while they run.', rows: (w) => each(w.background, (t) => lrow(O.stateGlyph('idle'), t.desc, t.clock, esc(t.activity || 'shell'))) },
  };
  O.listBody = (kind, w) => `<div class="plist"><p class="inote">${esc(LISTS[kind].note(w))}</p>${LISTS[kind].rows(w)}</div>`;
  O.listPanel = (kind, w, close) => O.sidePanel({ label: LISTS[kind].name, tone: LISTS[kind].tone, page: O.page({
    label: LISTS[kind].name, class: 'rpage', title: O.recordTitle({ kind, face: icon(kind === 'agents' ? 'agent' : 'shell'), here: LISTS[kind].name, one: true, close, from: 'right' }), body: `<div class="spage"><div class="inner">${O.listBody(kind, w)}</div></div>`,
  }) });
  O.listSheet = (kind, w) => O.sheet(O.listBody(kind, w), { title: LISTS[kind].name });

  // asksOf gives what a conversation steers that waits on you: a contract to settle, an epic with a question.
  O.oldAsksOf = (w) => (!w ? [] : [
    // Round 8: what a design needs from you, one line each: a question in its own words, findings to decide, a contract
    // ready to accept.
    ...(w.designs || []).flatMap((d) => (d.asks || []).map((a) => ({ kind: 'design', icon: a.icon || 'design', slug: a.slug || d.slug, name: a.name || d.slug, asks: a.asks, act: a.act || 'Open', go: a.go || d.go }))),
    ...(w.contract ? [{ kind: 'contract', slug: w.contract.slug, name: `${w.contract.slug} contract`, asks: w.contract.asks || 'waits for you to accept', act: w.contract.act || 'Read', gauge: w.contract.gauge, go: w.contract.go }] : []),
    ...(w.epics || []).filter((e) => e.asks).map((e) => ({ kind: 'epic', slug: e.slug, name: e.slug, asks: e.asks, act: e.act || 'Answer', gauge: e.gauge, go: e.go })),
  ]);
  // subject draws a SubjectBand under a conversation's title row: its goal, what it is for; then one line for each
  // thing it steers that waits on you, in words, with the way to answer. Everything it steers is on its right rail; the
  // band is only what needs you. A line whose thing is open in the panel says so instead of offering the way in.
  O.oldSubject = (w, here) => {
    const asks = O.oldAsksOf(w);
    const goal = w && w.goal;
    if (!goal && !asks.length) return '';
    const list = asks.slice(0, 3);
    // On touch with no tiles under it, the band carries the control that folds the header.
    const fold = O.touch() && !O.activitiesOf(w).length ? O.foldHead() : '';
    return `<div class="subject" aria-label="what this conversation is for, and what waits on you">${when(goal, () => `<div class="subj goal">${icon('goal')}<span class="what">Goal</span><span class="st">${esc(goal)}</span>${fold}</div>`)}${each(list, (x) => {
      const me = here && x.slug === here;
      return `<${me ? 'div' : 'a'} class="${cls('subj', 'attention', me && 'here')}"${attrs({ href: me ? undefined : O.go(x.go) })}>${x.gauge ? O.gauge(x.gauge) : icon(x.icon || (x.kind === 'contract' ? 'doc' : 'pools'))}`
        + `<span class="what"><b>${esc(x.name)}</b></span><span class="st">${esc(x.asks)}</span><span class="end">${me ? `open on the right${icon('chevronRight')}` : `${esc(x.act)}${icon('chevronRight')}`}</span></${me ? 'div' : 'a'}>`;
    })}${when(asks.length > 3, () => `<div class="subj more">${icon('question')}<span class="what">and ${asks.length - 3} more ask</span><span class="st">${esc(asks.slice(3).map((x) => x.slug).join(', '))}</span><span class="end">on the rail</span></div>`)}</div>`;
  };

  // convoPage draws a conversation's page: title row, its band (goal, and what it steers), what is pinned under it,
  // find bar, reader, dock; and at the desk, the panel open beside it and its right rail. On touch the tiles are a strip
  // under the band.
  // c: { title, band, work (null for a page that has no rail), on (the tile whose panel is open), panel (html), find,
  //   items, reader, dock, ended, notices, class, label, over, pick (the rail group whose picker is open) }
  // On touch the header has four states (c.head): open (title, meters, band, tiles); scrolled, while reading back, and
  // pinned, hidden by you until you open it, both one compact line under the title; and keyboard, with nothing at all.
  O.oldConvoPage = (c) => {
    const head = O.touch() ? c.head || 'open' : 'open';
    const open = head === 'open';
    return O.page({
    class: c.class, label: c.label || 'conversation', notices: c.notices, over: c.over,
    title: O.titleRow(open ? c.title : { ...c.title, noStrip: true, folded: head === 'keyboard' }),
    pinned: (c.band || '') + (open ? O.oldSubject(c.work, c.here || c.on) + when(O.touch() && O.activitiesOf(c.work).length, () => O.tileStrip(c.work, undefined)) : head === 'keyboard' ? '' : O.oldCompactHead(c.work))
      + when(c.find, () => O.findBar(c.find)),
    body: O.reader(c.items || [], c.reader || {}),
    foot: c.ended ? O.endedBar(c.ended) : c.dock === null ? '' : O.dock(c.dock || {}),
  }) + when(c.work !== null && !O.touch(), () => (c.panel || '') + O.workRail(c.work || {}, c.on, { pick: c.pick }));
  };

  // compactHead draws the phone header folded to one line: the right rail's groups as small badges, and the way to open
  // it again. Folded, an ask is never hidden: the line turns peach and its badge shows the question mark; it does not
  // open by itself. Folded by scrolling or hidden by you, it looks the same: the difference is only that scrolling back
  // to the newest line opens the first.
  O.oldCompactHead = (w, o = {}) => {
    const asking = O.oldAsksOf(w);
    const asks = asking.length;
    const badge = (g) => {
      const n = g.items.length;
      const q = g.items.some((x) => x.tone === 'attention');
      const face = g.kind === 'design' ? icon('design') : g.kind === 'epic' || g.kind === 'contract' ? (g.items[0].gauge ? O.gauge(g.items[0].gauge) : icon('doc')) : icon(g.items[0].icon);
      return `<span class="${cls('cb', q && 'attention')}">${face}${q ? '?' : n > 1 || g.kind === 'agents' || g.kind === 'running' ? n : ''}</span>`;
    };
    return `<a class="${cls('compact', asks && 'attention')}" href="${O.go(o.open || 'dock-full')}" aria-label="Show the header">`
      + `${when(asks, () => `<span class="cask">${asks === 1 ? `${esc(asking[0].name)} ${asking[0].kind === 'design' ? 'needs you' : 'asks'}` : `${asks} need you`}</span>`)}${each(O.railGroups(w), badge)}`
      + `<span class="end">${icon('chevronDown')}</span></a>`;
  };

  O.foldHead = () => `<a class="fold-head" href="${O.go('phone-head-hidden')}" aria-label="Hide the header" title="Hide the header">${icon('chevronUp')}</a>`;
  // oldRecordPhone draws what the second revision drew on touch for a record opened from the bar: the conversation's
  // title, the row of tabs with the record's tab lit, the record's head, and the record.
  O.oldRecordPhone = (p) => O.page({
    label: p.kind, title: O.titleRow({ back: 'inbox-design', dir: 'tidepool', here: p.title, one: true }),
    pinned: O.tileStrip(p.work, p.on) + `<div class="rechead"><div class="rh1"><span class="pane-kind">${p.face}<span class="rlabel">${esc(p.kind)}</span></span><b class="nm">${esc(p.here)}</b></div>${when(p.state, () => `<div class="rh2">${p.state}</div>`)}</div>`,
    body: `<div class="spage"><div class="inner">${p.body}</div></div>`,
  });
})();
