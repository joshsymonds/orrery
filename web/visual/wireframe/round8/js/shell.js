// Round 8 wireframe: round 6's shell, with round 7's head (the project, then the title, the context before Find and More,
// and the machine in its own band) and round 7's collapsed inbox (a project's name set along the rail, quiet ones
// receded). The action bar is gone: what a conversation works on is the subject in its head, what runs under it is a
// line above its composer, and a pane opened from the subject hangs from the subject's row. Each change is marked
// "round 8" or "round 7". The old bar is in baseline.js, for the one baseline group.
// Round 6 wireframe: the shell. The frame, the inbox, the title row with its strip, and what lies over a page:
// notices, the New panel, the key list, a menu, and on touch a sheet.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon } = O;

  // ---------- inbox ----------

  // sessionRow draws an InboxRow. r: { id, state, title, age, l2, l2kind: '' | 'asks' | 'live', tool, clock, unseen,
  //   tag, go, acts }. o: { cur, open, menu, hover }
  O.sessionRow = (r, o = {}) => {
    const l2 = r.l2kind === 'live'
      ? `<span class="l2 mach">${when(r.tool, () => `<span class="name">${esc(r.tool)}</span> `)}${esc(r.l2 || '')}${when(r.clock, () => ` · ${esc(r.clock)}`)}</span>`
      : when(r.l2, () => `<span class="${cls('l2', r.l2kind, r.unseen && r.l2kind !== 'asks' && 'wrap2')}">${when(r.l2kind === 'asks', () => icon('question'))}${esc(r.l2)}</span>`);
    const menu = when(o.menu, () => O.rowMenu(r));
    return `<a class="${cls('row', o.cur && 'cur', o.open && 'open', o.menu && 'menu-open', o.hover && 'hover')}"${attrs({ href: O.go(r.go || r.id), 'data-unseen': r.unseen, 'aria-current': o.open ? 'page' : undefined })}>`
      + `<span class="dot"${attrs({ title: r.unseen ? 'new since you looked' : undefined })}></span>${O.stateGlyph(r.state)}<span class="title">${esc(r.title)}</span><span class="age">${esc(r.age || '')}</span>`
      + `${l2}${when(r.tag, () => `<span class="l2 tag">${esc(r.tag)}</span>`)}`
      + `${O.iconBtn('more', 'Archive, mark seen, open in a new window', { class: 'more-btn', tipSide: 'left' })}${menu}</a>`;
  };

  // rowMenu draws what a row's More opens. On touch the same items are a sheet, opened by a long press.
  O.rowMenuItems = (r) => [
    { label: 'Open in a new window', icon: 'open' },
    { label: r && r.unseen ? 'Mark seen' : 'Mark unseen', icon: 'check', kbd: 'x' },
    'sep',
    { label: r && r.archived ? 'Unarchive' : 'Archive', icon: 'archive', kbd: 'A' },
  ];
  O.rowMenu = (r) => O.menu(O.rowMenuItems(r));

  // epicRow draws an EpicRow and, under it, its running steps. A contract not yet accepted is the same row led by the
  // contract's mark. e: { id, slug, contract, count, words, blocker, cmds, gauge, steps: [{ held, label, pips, doing }],
  //   more, tail, ended, go }
  O.epicRow = (e, o = {}) => `<a class="${cls('row', 'epic', e.contract && 'contract', e.ended && 'ended', o.cur && 'cur', o.open && 'open')}" href="${O.go(e.go || e.id)}">`
    + `${e.contract ? `<span class="cmark">${icon('doc')}</span>` : e.rim ? O.rim(e.rim) : O.gauge(e.gauge)}<span class="title">${esc(e.slug)}</span><span class="age">${esc(e.contract ? e.count || '' : '')}</span>`
    + `<span class="l2">${esc(e.contract ? e.words : [e.words, e.count].filter(Boolean).join(' · '))}</span>${when(e.blocker, () => `<span class="l3">${icon('question')}${esc(e.blocker)}</span>`)}`
    + `${when(e.cmds, () => `<span class="acts">${e.cmds}</span>`)}</a>`
    + each(e.steps, (s) => `<a class="${cls('row', 'step', s.held && !s.limited && 'held', o.curStep === s.label && 'cur')}" href="${O.go(s.go || 'worker-running')}">${O.stateGlyph(s.limited ? 'limited' : s.held ? 'held' : 'working')}<span class="label">${esc(s.label)}</span>${O.pips(s.pips)}<span class="doing">${esc(s.doing)}</span></a>`)
    + when(e.more || e.tail, () => `<div class="fold-line">${esc([e.more, e.tail].filter(Boolean).join(' · '))}</div>`);

  // convoRow draws a conversation's row and, with it, every epic and contract it steers. An epic belongs to
  // exactly one conversation, so it is drawn once, under that conversation, and never on its own.
  // Round 8 (D13): a conversation that owns anything is one rounded block with what it owns: its row heads the block,
  // and under it, a step in, come what runs under it (a sub-agent, a shell), each design it works as a block of its
  // own (O.designRow), and each epic it steers without a design. No line joins a child to its parent: a child is
  // inside its parent's block. A conversation that owns nothing is a row of its project.
  // Round 8 (D12): at the desk the conversation whose work is open is the tab: its block stands on the bracket's
  // ground, and two of its rows are necks. The conversation's row runs out of the tab into the conversation's ground,
  // and the row of the thing that is open runs across that ground into its card. o.lit: the conversation that is the tab.
  O.convoRow = (r, o = {}) => {
    const row = O.sessionRow(r, { cur: o.cur === r.id, open: o.open === r.id, menu: o.menu === r.id });
    const lit = o.lit === r.id;
    if (!lit && !(r.running && r.running.length) && !(r.epics && r.epics.length)) return row;
    return `<div class="${cls('cgroup', lit && 'xtab')}"${lit ? ' data-tab' : ''} aria-label="${esc(r.title)}, and what it owns">${row}`
      + each(r.running, (s) => O.runRow(s, o.cur === s.id))
      + each(r.epics, (e) => (e.design ? O.designRow(e, o) : O.epicRow(e, { cur: o.cur === e.id, open: o.open === e.id, curStep: o.curStep })))
      + `</div>`;
  };
  // runRow draws one running thing in the tree: who it is, and what it is for. s: { id, who, what, quiet, go }
  O.runRow = (s, cur) => `<a class="${cls('row', 'step', 'run', cur && 'cur')}" href="${O.go(s.go || 'activity-open')}">${O.stateGlyph(s.quiet ? 'idle' : 'working')}<span class="label">${esc(s.who)}</span><span class="doing">${esc(s.what)}</span></a>`;
  // epicsIn gives every epic and contract the conversations of a directory steer.
  O.epicsIn = (d) => (d.rows || []).flatMap((r) => r.epics || []);

  // dir draws a Dir: a project. Its head is the project: its name, its path, and the way to its page. What it holds
  // is inside its card under the head (D13): its conversations, each with what it owns, then one line for what has
  // ended.
  O.dir = (d, o = {}) => {
    const full = d.full || (d.path === 'home' ? 'your home directory' : `${d.path}/${d.name}`);
    const head = `<div class="dir-head"><button class="fold" aria-expanded="${!d.collapsed}" aria-label="${d.collapsed ? 'Unfold' : 'Fold'} ${esc(d.name)}">${icon(d.collapsed ? 'chevronRight' : 'chevronDown')}</button>`
      + `<a class="proj" href="${O.go('project')}" title="Everything working in ${esc(full)}">${icon('folder')}<span class="nm">${esc(d.name)}</span><span class="path">${esc(full)}</span></a>`
      + `<span class="end">${when(d.host, () => O.chip(d.host, '', 'host'))}${when(d.collapsed && d.waiting, () => `<span class="is-attention">${d.waiting} waiting</span>`)}${when(d.collapsed, () => `<span>${d.count}</span>`)}</span></div>`;
    if (d.collapsed) return `<section class="dir" aria-label="${esc(d.name)}">${head}</section>`;
    const rows = each(d.rows, (r) => O.convoRow(r, o));
    const ended = when(d.ended, () => `<button class="fold-line" aria-expanded="${!!d.ended.open}">${icon(d.ended.open ? 'chevronDown' : 'chevronRight')}<span>${esc(d.ended.label)}</span></button>`
      + when(d.ended.open, () => each(d.ended.rows, (r) => O.convoRow(r, o))));
    // Round 8 (D11): the project that holds the tab is marked, so the inbox can be scrolled to it. o.at names another
    // conversation to scroll to instead: the one he was at when he opened something from the tree.
    return `<section class="dir" aria-label="${esc(d.name)}"${(d.rows || []).some((r) => r.id === (o.at || o.lit)) ? ' data-tab-project' : ''}>${head}<div class="dir-kids">${rows}${ended}</div></section>`;
  };

  // inbox draws the Inbox. i: { dirs, cur, open, menu, curStep, attn: { waiting, fresh }, filter: '' | 'waiting' | 'new',
  //   search, state: '' | 'loading' | 'empty' | 'error' | 'nomatch', view: '' | 'archived', pinned, errors: [] }
  O.inbox = (i) => {
    const touch = O.touch();
    const attn = i.attn || {};
    const head = `<header class="inbox-head">${O.mark()}<span class="name">orrery</span><span class="end">`
      + `${O.iconBtn('search', 'Search sessions and epics', { kbd: '', tip: touch ? undefined : 'Search  /' })}`
      + `${O.bell(i.unread === undefined ? 2 : i.unread)}${when(touch, () => O.iconBtn('pools', 'Pools') + O.iconBtn('gear', 'Settings'))}`
      + `${O.btn('New', { icon: 'plus', kbd: touch ? '' : 'N', tip: 'Start a session, or find one', tipSide: 'left', go: 'new-empty' })}</span></header>`;
    const chips = when(i.view !== 'archived' && (attn.waiting || attn.fresh), () => `<div class="inbox-attn">`
      + `${when(attn.waiting, () => O.fchip(attn.waiting === 1 ? 'waits on you' : 'wait on you', attn.waiting, 'attention', i.filter === 'waiting', i.filter === 'waiting' ? 'inbox-home' : 'inbox-waiting'))}`
      + `${when(attn.fresh, () => O.fchip('new', attn.fresh, 'new', i.filter === 'new', i.filter === 'new' ? 'inbox-home' : 'inbox-new'))}</div>`);
    const search = when(i.search !== undefined, () => `<div class="inbox-search">${O.field({ icon: 'search', value: i.search, placeholder: 'Search sessions and epics', state: 'focused', trail: O.kbd('esc') })}</div>`);
    const errors = each(i.errors, (e) => O.inote(e, 'error'));
    let body;
    if (i.state === 'loading') body = `<div class="blank"><span>loading…</span></div>`;
    else if (i.state === 'error') body = `<div class="blank">${O.inote('The server did not answer.', 'error')}<span>Trying again every few seconds.</span>${O.btn('Try now', { icon: 'retry' })}</div>`;
    else if (i.state === 'empty') body = `<div class="blank"><span class="t-body">Nothing is running.</span><span>Start a session in a directory and it shows here, grouped by that directory.</span>${O.btn('New', { variant: 'primary', icon: 'plus', go: 'new-empty' })}</div>`;
    else if (i.state === 'nomatch') body = `<div class="blank"><span class="t-body">Nothing matches “${esc(i.search)}”.</span><span>Search looks at titles, directories, hosts and states.</span></div>`;
    else body = each(i.dirs, (d) => O.dir(d, i));
    const title = when(i.view === 'archived', () => `<div class="inbox-attn">${O.sec('Archived', { n: i.count })}</div>`);
    const foot = `<footer class="inbox-foot">${i.view === 'archived'
      ? O.btn('Back to the inbox', { variant: 'quiet', icon: 'back', go: 'inbox-home' })
      : O.btn('Archived', { variant: 'quiet', icon: 'archive', kbd: touch ? '' : 'v', go: 'inbox-archived' })}`
      + `<span class="end">${when(!touch, () => O.iconBtn('keys', 'Keys', { tip: 'Keys  ?', tipSide: 'left', go: 'keys' }) + O.iconBtn('sidebar', 'Collapse the inbox', { tip: 'Collapse the inbox  b', tipSide: 'left', go: 'inbox-rail' }))}</span></footer>`;
    return `<nav class="inbox" aria-label="inbox">${head}${chips}${title}${search}${errors}<div class="inbox-rows"${attrs({ 'data-scroll-to': i.lit || i.at ? '[data-tab-project]' : undefined })}>${body}</div>${foot}</nav>`;
  };

  // ---------- title row and strip ----------

  // strip draws a MeterStrip. s: { host, stats: [meter], ctx, other }. other: a host this server cannot read.
  O.strip = (s) => {
    if (!s) return '';
    const touch = O.touch();
    // Round 7 (A4): at the desk this is the machine band, on the inbox's ground, and the context is in the title row.
    // Round 8: it says what it is in a word, "machine", before the host's name. It is information: nothing in it is
    // pressed.
    // Round 8 (D11): in a conversation's card beside what was opened (s.compact) the band is one row: its label over
    // the host, then each meter's value over its bar, as the phone stacks them.
    const lead = `<span class="rowlabel">machine</span>${when(s.host, () => `<span class="host">${icon('host')}${esc(s.host)}</span>`)}`;
    return `<div class="${cls('strip', !touch && 'mband', s.compact && 'compact')}" aria-label="the machine this conversation runs on">${s.compact ? `<span class="mhost">${lead}</span>` : lead}`
      + `${when(s.other, '<span class="other">on another host: no meters</span>')}`
      + `${each(s.stats, (m, i) => O.meter({ series: (i % 5) + 1, ...m }, touch || s.compact))}</div>`;
  };

  // bell draws the control that opens the notice centre, counting the unread.
  O.bell = (n, o = {}) => O.badged(O.iconBtn('bell', 'Notices', { tip: n ? `Notices · ${n} unread` : 'Notices', tipSide: o.tipSide || 'left', go: 'notices-centre' }), n, 'new');

  // titleRow draws a TitleRow. t: {
  //   back (scenario id), crumbs: [{ t, go }], dir, here, state (html), cmds (html), menu (html), strip, note, folded }
  O.titleRow = (t) => {
    const touch = O.touch();
    if (touch) {
      if (t.folded) return '';
      // Round 8: Back and More are raised, as every control of a head is. The host is named once: by the machine's
      // row while that is drawn, and after the project only when it is folded away.
      const host = t.strip && t.strip.host && t.noStrip ? `on ${t.strip.host}` : '';
      return `<header class="titlerow"><div class="line1"><span class="lead">${O.iconBtn('back', 'Back', { variant: '', go: t.back || 'inbox-home' })}</span>`
        + `<div class="heading"><span class="dirrow"><span class="dirline">${esc([[...(t.crumbs || []).map((c) => c.t), t.dir].filter(Boolean).join(' / '), host].filter(Boolean).join(' · '))}</span>${when(t.work, () => `<span class="sep">·</span>${t.work}`)}</span><span class="${cls('here', t.one && 'one')}">${esc(t.here)}</span></div>`
        + `${when(t.strip && t.strip.ctx, () => O.ctx(t.strip.ctx, { bare: true }))}${when(t.touchCmds !== false, () => O.iconBtn('more', 'More: find, open in a new window, archive, hide the machine', { variant: '', go: 'more-menu' }))}</div>`
        + `${when(t.state, () => `<div class="line1 state">${t.state}</div>`)}`
        + `${when(t.strip && !t.noStrip, () => O.strip(t.strip))}</header>${when(t.note, () => `<div class="page-note">${O.inote(t.note, 'error')}</div>`)}`;
    }
    const lead = when(t.back, () => O.iconBtn('back', 'Back', { variant: '', tip: 'Back  h', tipSide: 'right', go: t.back }));
    // Round 7 (A4): a page with a machine (a conversation, a project) heads with the project as the inbox draws a
    // project's name, then the title at body size; the context sits before Find and More; the machine is a band of its
    // own under the row. A record in a panel keeps round 6's crumbs.
    const head7 = !t.noStrip && !!t.strip;
    const crumbs = head7
      ? `<nav class="crumbs nt" aria-label="where you are">${each(t.crumbs, (c) => `${c.go ? `<a class="proj" href="${O.go(c.go)}">${esc(c.t)}</a>` : `<span class="proj">${esc(c.t)}</span>`}<span class="sep">›</span>`)}`
        + `${when(t.dir, () => `<a class="proj" href="${O.go('project-design')}">${esc(t.dir)}</a><span class="sep">›</span>`)}<h1 class="here2" title="${esc(t.here)}">${esc(t.here)}</h1>${when(t.work, () => `<span class="sep">·</span>${t.work}`)}</nav>`
      : `<nav class="crumbs" aria-label="where you are">${each(t.crumbs, (c, i) => `${c.go ? `<a class="${cls('crumb', i === 0 && 'dir')}" href="${O.go(c.go)}">${esc(c.t)}</a>` : `<span class="${cls('crumb', i === 0 && 'dir')}">${esc(c.t)}</span>`}<span class="crumb sep">/</span>`)}`
        + `${when(t.dir, () => `<span class="crumb dir">${esc(t.dir)}</span><span class="crumb sep">/</span>`)}<h1 class="crumb here" title="${esc(t.here)}">${esc(t.here)}</h1></nav>`;
    const pane = when(t.paneKind, () => `<span class="pane-kind">${t.paneFace || ''}<span class="rlabel">${esc(t.paneKind)}</span></span>`);
    return `<header class="${cls('titlerow', head7 && 'head7')}"><div class="line1">${t.fold || ''}${pane}${when(lead, () => `<span class="lead">${lead}</span>`)}${crumbs}${when(t.state, () => `<span class="state">${t.state}</span>`)}`
      + `${when(head7 && t.strip.ctx, () => O.ctx(t.strip.ctx))}<span class="cmds">${t.cmds || ''}${t.menu || ''}</span></div>${when(t.line2, () => `<div class="line2">${t.line2}</div>`)}</header>`
      + when(head7, () => O.strip(t.strip))
      + when(t.note, () => `<div class="page-note">${O.inote(t.note, 'error')}</div>`);
  };

  // The controls a conversation's title row carries at the desk: Find and More, each a raised button that says what it
  // is in a word. Round 8: opening the conversation in a window of its own moved into More, with the other things done
  // once in a while.
  O.convoCmds = () => `${O.btn('Find', { icon: 'search', kbd: '/', tip: 'Find in this conversation', tipSide: 'left', go: 'convo-find' })}`
    + `${O.btn('More', { icon: 'more', tip: 'Open in a new window, archive, hide the machine, keys', tipSide: 'left', go: 'more-menu' })}`;

  // epicPin draws an EpicPin. p: { slug, gauge, words, blocker, go }
  O.epicPin = (p) => `<a class="epic-pin" href="${O.go(p.go)}">${O.gauge(p.gauge)}<span class="slug">${esc(p.slug)}</span><span class="words">${esc(p.words)}</span>`
    + `${when(p.blocker, () => `<span class="blocker">${esc(p.blocker)}</span>`)}<span class="end"><span>open the epic</span>${icon('chevronRight')}</span></a>`;

  // ---------- pages ----------

  // page draws one page: a title row, what is pinned under it, a body, a foot. The notices lie over the body.
  O.page = (p) => `<section class="${cls('page', p.class)}" aria-label="${esc(p.label || 'page')}">${p.title || ''}${p.pinned || ''}`
    + `<div class="page-body">${when(p.notices, () => O.notices(p.notices))}${p.body || ''}${p.foot || ''}${p.over || ''}</div></section>`;

  // ---------- work: what a conversation has started ----------

  // workCard draws a WorkCard: an epic this conversation started, live. e: { slug, gauge, tone, state, track: five of
  //   'done' | 'now' | '', now, asks, count, go }
  O.workCard = (e) => `<div class="${cls('wcard', e.tone)}"><div class="top">${O.gauge(e.gauge)}<span class="slug">${esc(e.slug)}</span><span class="end">${O.pill(e.state, e.pill === undefined ? e.tone : e.pill)}</span></div>`
    + `<div class="mtrack" title="contract, build, review, release, report">${each(e.track, (st) => `<i class="${st}"></i>`)}</div>`
    + `${when(e.now, () => `<p class="now">${esc(e.now)}</p>`)}`
    + `${when(e.asks, () => `<div class="asks">${icon('question')}<span>${esc(e.asks)}</span>${O.btn(e.act || 'Answer', { variant: 'primary', go: e.go })}</div>`)}`
    + `<div class="foot"><span>${esc(e.count || '')}</span><a class="link end" href="${O.go(e.go)}">Open</a></div></div>`;

  // tile draws a Tile on a rail. t: { text | icon | gauge | mark, cap, on, n, nKind, dots: ['live' | 'new'], tone, cur, bare,
  //   title, go, tip }. A tile with a cap names itself under its face: the right rail's tiles do, since nobody expects
  //   work on the right. One that is on has its panel open beside it.
  O.tile = (t) => {
    const tag = t.go ? 'a' : 'button';
    const at = attrs({ href: t.go ? O.go(t.go) : undefined, title: t.tip ? undefined : t.title, 'aria-label': t.title, 'data-tip': t.tip, 'data-tip-side': t.tipSide });
    // Round 8: a design's face is one dot per contract, in the contract's colour (t.grid); with none yet, its icon.
    const face = `${t.mark ? O.mark('tile-mark') : t.grid && t.grid.length ? `<span class="${cls('dotgrid', t.grid.length === 1 ? 'c1' : t.grid.length <= 4 ? 'c2' : '')}">${each(t.grid.slice(0, 9), (d) => `<i class="${esc(d || 'quiet')}"></i>`)}</span>` : t.rim ? O.rim(t.rim) : t.gauge ? O.gauge(t.gauge) : t.icon ? icon(t.icon) : esc(t.text)}${when(t.n, () => `<span class="${cls('n', t.nKind)}">${esc(t.n)}</span>`)}`
      + `${when(t.dots && t.dots.length, () => `<span class="dots">${each(t.dots, (d) => `<i class="${d}"></i>`)}</span>`)}`;
    const look = cls('tile', t.tone, t.cur && 'cur', t.bare && 'bare', t.mark && 'brand');
    // Round 8: every tile of the action bar is wrapped (t.wrap), named or not, so the lit one can be drawn as the tab its
    // pane hangs from.
    if (!t.cap && !t.wrap) return `<${tag} class="${cls(look, t.showTip && 'show-tip')}"${at}>${face}</${tag}>`;
    return `<${tag} class="${cls('tile-w', t.on && 'on', t.on && t.tone, t.showTip && 'show-tip')}"${at}${t.on ? ' data-lit' : ''}><span class="${look}">${face}</span>${when(t.cap, () => `<span class="cap">${esc(t.cap)}</span>`)}</${tag}>`;
  };

  // inboxRail draws the inbox collapsed (round 7, B2c): the mark, which expands it; a tile per project, its whole name
  // set along the rail in the place colour, the count of what waits on you above it and dots for running and new below;
  // a project with nothing waiting and nothing new recedes to a hairline and a lower ink. Then New, search, notices, keys.
  O.inboxRail = (i) => {
    // Round 8: a design counts what waits on you inside it (its questions, its findings, its contracts to accept).
    const waits = (d) => (d.rows || []).filter((r) => r.state === 'waiting').length + O.epicsIn(d).reduce((n, e) => n + (e.design ? e.waits || 0 : e.blocker ? 1 : 0), 0);
    const live = (d) => (d.rows || []).some((r) => r.state === 'working') || O.epicsIn(d).some((e) => (e.steps || []).length || e.live);
    const fresh = (d) => (d.rows || []).some((r) => r.unseen);
    const holds = (d) => (d.rows || []).some((r) => r.id === i.open) || O.epicsIn(d).some((e) => e.id === i.open);
    const vtile = (d) => {
      const n = waits(d);
      const dots = [live(d) && 'live', fresh(d) && 'new'].filter(Boolean);
      // Round 8 (D13): on the rail the same nesting, in small. A project that has a conversation working a design is a
      // block: its tile, then a rounded block for each such conversation, which holds the conversation's mark and,
      // inside it, a block for each design, which holds the design's mark and a mark for each of its contracts or
      // epics. Each mark opens what it stands for. No line: a mark is inside the block of what owns it.
      // Round 8 (D12): the conversation whose work is open is the tab here too, on the bracket's ground; its
      // conversation's mark and the mark of the thing that is open are the two necks, drawn out to the rail's edge.
      const mark = (k, c) => `<a class="${cls('vmark', c, k.ended && 'ended', i.cur === k.id && 'cur')}" href="${O.go(k.go || (k.who ? 'activity-open' : k.id))}" title="${esc(`${k.slug || k.who}: ${k.words || k.what || ''}`)}">${k.design ? icon('design') : k.contract ? icon('doc') : k.rim ? O.rim(k.rim) : k.gauge ? O.gauge(k.gauge) : O.stateGlyph(k.quiet ? 'idle' : 'working')}</a>`;
      // Round 8 (D17, D18): the design's mark heads its pill, and what the design owns is in a smaller pill inside it,
      // on another ground. The mark is on that ground too and joined to the smaller pill: one shape, the design on top.
      const vdes = (e, tab) => {
        const owns = `${when(tab, () => each(e.steps, (k) => mark(k)))}${each(e.kids, (k) => mark(k))}`;
        return `<div class="vdes" aria-label="${esc(e.slug)}, and its contracts and epics">${mark(e, 'vdesign')}${when(owns, () => `<div class="vkids kidwell" aria-label="what ${esc(e.slug)} owns">${owns}</div>`)}</div>`;
      };
      const lineage = each((d.rows || []).filter((r) => r.id === i.lit || (r.epics || []).some((e) => e.design)), (r) => {
        const tab = r.id === i.lit;
        return `<div class="${cls('vlin', tab && 'vtab')}"${tab ? ' data-tab' : ''} aria-label="${esc(r.title)}, and what it owns"><a class="vmark vconv" href="${O.go(r.go || r.id)}" title="${esc(r.title)}">${icon('chat')}</a>`
          + when(tab, () => each(r.running, (k) => mark(k)))
          + each((r.epics || []).filter((e) => e.design || tab), (e) => (e.design ? vdes(e, tab) : mark(e)))
          + `</div>`;
      });
      return lineage ? `<div class="vproj" aria-label="${esc(d.name)}, and what works in it">${tile(d, n, dots)}${lineage}</div>` : tile(d, n, dots);
    };
    const tile = (d, n, dots) => {
      return `<a class="${cls('vtile', holds(d) && 'cur', !n && !fresh(d) && 'quiet')}" href="${O.go('project-design')}" title="${esc(`${d.name}${n ? `: ${n} wait on you` : ''}`)}">${when(n, () => `<span class="n">${n}</span>`)}<span class="vn">${esc(d.name)}</span>${when(dots.length, () => `<span class="vdots">${each(dots, (x) => `<i class="${x}"></i>`)}</span>`)}</a>`;
    };
    return `<nav class="rail start" aria-label="inbox, collapsed">${O.tile({ mark: true, bare: true, title: 'Expand the inbox', tip: 'Expand the inbox  b', tipSide: 'right', go: 'inbox-design', showTip: i.showTip })}<span class="rail-sep"></span>`
      + `<div class="rail-projects">${each(i.railDirs || i.dirs, vtile)}</div>`
      + `<span class="spring"></span>${O.tile({ icon: 'plus', tone: 'primary', title: 'New session', go: 'new-empty' })}${O.tile({ icon: 'search', bare: true, title: 'Search' })}`
      + `${O.tile({ icon: 'bell', bare: true, n: i.unread === undefined ? 2 : i.unread, nKind: 'new', title: 'Notices', go: 'notice-design' })}${O.tile({ icon: 'keys', bare: true, title: 'Keys', go: 'keys' })}</nav>`;
  };

  // ---------- what a conversation works on: the subject in its head ----------

  // Round 8, third revision: the action bar is gone. What a conversation works on is the subject in its head; what
  // runs under it is a line above its composer. Neither takes any room when there is nothing to say.

  // holdsOf sorts what a conversation works on into its tree: each design with the epics that came from it, and epics
  // that came from no design.
  O.holdsOf = (w) => {
    const x = w || {};
    const epics = x.epics || [];
    const designs = (x.designs || []).map((d) => ({ ...d, epics: epics.filter((e) => e.of === d.slug) }));
    return { designs, loose: epics.filter((e) => !designs.some((d) => d.slug === e.of)) };
  };
  const askOf = (x) => (x.asks && x.asks.length ? (typeof x.asks === 'string' ? x.asks : x.asks[0].asks) : '');
  const lit = (on) => (on ? ' data-lit' : '');
  // The words that say where a design stands: how many contracts, then its state.
  const designWords = (d) => { const n = (d.grid || []).length; return `${n && !/contract/.test(d.state || '') ? `${n} ${n === 1 ? 'contract' : 'contracts'} · ` : ''}${d.state || ''}`; };
  // thingsOf gives what the subject names: each design, and each epic steered without one.
  const thingsOf = (h) => [
    ...h.designs.map((d) => ({ key: d.slug, kids: d.epics.map((e) => e.slug), face: O.designFace(d.grid), name: d.slug, words: designWords(d), ask: askOf(d) || d.epics.map(askOf).filter(Boolean)[0] || '', live: d.live, go: d.go })),
    ...h.loose.map((e) => ({ key: e.slug, kids: [], face: e.rim ? O.rim(e.rim) : O.gauge(e.gauge), name: e.slug, words: e.state || '', ask: askOf(e), go: e.go })),
  ];

  // workLinks draws what a conversation is working on as it reads in its title row, after the conversation's own title:
  // each design, or epic steered without one, as its face and its name, a plain link that opens it (at the desk in the
  // middle, with this conversation on its right; on touch as a sheet over the chat).
  // No "Working on" row, no pill, no chevron, no state and no asks: where a thing stands is read in its pane, and what
  // it asks of him reaches him in the chat and the inbox (D9). Two names at the desk and one on touch, then "+N", which
  // opens the list of all of them. While a thing's pane is open its name is lit on the bracket's ground: the bracket
  // begins at the name. o: { on (the thing whose pane is open, or 'all' for the list), allGo }
  O.workLinks = (w, o = {}) => {
    const things = thingsOf(O.holdsOf(w));
    if (!things.length) return '';
    const cap = O.touch() ? 1 : 2;
    const isOn = (t) => !!o.on && (t.key === o.on || t.kids.includes(o.on));
    const link = (t) => { const on = isOn(t); return `<a class="${cls('wlink', on && 'on')}" href="${O.go(on ? 'subject-design' : (t.go || 'subject-open'))}" aria-expanded="${on}"${attrs({ title: on ? `Close ${t.name}` : `Open ${t.name}` })}${lit(on)}>${t.face}<span class="nm">${esc(t.name)}</span></a>`; };
    const all = o.on === 'all';
    const more = things.length > cap
      ? `<a class="${cls('wlink', 'all', all && 'on')}" href="${O.go(o.allGo || 'subject-many-open')}" aria-expanded="${all}"${attrs({ title: `All ${things.length} things this conversation is working on` })}${lit(all)}><span class="nm">+${things.length - cap}</span></a>`
      : '';
    return `<span class="wlinks" aria-label="what this conversation is working on">${each(things.slice(0, cap), link)}${more}</span>`;
  };
  // workOpen reports whether a pane opened from the title's work links is open: then the bracket's band runs under the
  // head and down the pane.
  const workOpen = (w, o = {}) => !!o.on && (o.on === 'all' || thingsOf(O.holdsOf(w)).some((t) => t.key === o.on || t.kids.includes(o.on)));

  // subject draws what sits under a conversation's head besides the title row: its goal, when it has one, and while a
  // pane opened from a work link is open, the band at the top of the bracket that holds the pane. It draws nothing when
  // there is neither. o: { on }
  O.subject = (w, o = {}) => {
    const goal = w && w.goal;
    const open = workOpen(w, o);
    if (!goal && !open) return '';
    return `<div class="${cls('subject', open && 'open')}">${when(goal, () => `<div class="subj goal">${icon('goal')}<span class="what">Goal</span><span class="st">${esc(goal)}</span></div>`)}${when(open, () => '<div class="wband" aria-hidden="true"></div>')}</div>`;
  };

  // hrow draws one thing a conversation works on as a row of words: its face, its name, where it stands, and under
  // them what it asks. holdRows draws them as a tree, a design's epics in the well of its block, as the inbox has them. It
  // is the overview a conversation with several designs opens.
  // r.heads: the row is a design at the head of its block. Its face and name are the tab of the well under it (D18),
  // and the word for its kind stands beside the tab.
  const hrow = (r, on) => `<a class="${cls('hrow', r.kind, r.tone, on && 'on')}" href="${O.go(r.go || 'subject-open')}">${r.heads ? `<span class="dtab">${r.face}<span class="nm">${esc(r.name)}</span></span><span class="rlabel">${esc(r.kind)}</span>` : `${r.face}<span class="nm">${esc(r.name)}</span>`}<span class="st">${esc(r.state || '')}</span>`
    + `${when(r.sub, () => `<span class="${cls('sub', r.tone === 'attention' && 'is-attention')}">${when(r.tone === 'attention', () => icon('question'))}${esc(r.sub)}</span>`)}</a>`;
  O.holdRows = (w, on) => {
    const h = O.holdsOf(w);
    const epicRowOf = (e) => hrow({ kind: 'epic', tone: askOf(e) ? 'attention' : '', face: e.rim ? O.rim(e.rim) : O.gauge(e.gauge), name: e.slug, state: e.state, sub: askOf(e), go: e.go }, on === e.slug);
    // A design heads its epics as it does in the inbox (D17): the block is the design's, and its epics are in the
    // well inside it.
    return each(h.designs, (d) => `<div class="hgroup nest">${hrow({ heads: true, kind: 'design', tone: askOf(d) ? 'attention' : d.live ? 'live' : '', face: O.designFace(d.grid), name: d.slug, state: designWords(d), sub: askOf(d), go: d.go }, on === d.slug)}`
      + `${when(d.epics.length, () => `<div class="hkids kidwell" aria-label="the epics of ${esc(d.slug)}">${each(d.epics, epicRowOf)}</div>`)}</div>`)
      + when(h.loose.length, () => `<div class="hgroup"><span class="rlabel">${h.loose.length === 1 ? 'an epic with no design' : 'epics with no design'}</span>${each(h.loose, epicRowOf)}</div>`);
  };
  // designsPage draws the overview a conversation with several designs opens from its subject: every design with its
  // epics under it. o: { close }
  O.designsPage = (w, o = {}) => {
    const n = thingsOf(O.holdsOf(w)).length;
    const body = `<div class="hl-inpane">${O.holdRows(w)}</div>`;
    return O.recordPage({ label: 'what this conversation is working on', kind: 'working on', face: icon('design'), rowKind: 'designs', rowFace: icon('design'), here: `${n} things`, close: o.close || 'subject-many', body });
  };

  // ---------- what runs under a conversation: the activity above its composer ----------

  // activityOf gives what is running under a conversation, in the order it started: the steps of its design (a research
  // scout, a steelman pass), its sub-agents, and what it left running in a shell.
  O.activityOf = (w) => (!w ? [] : [
    ...(w.steps || []).map((s) => ({ kind: 'step', key: s.key || s.who, who: s.who, what: s.what, doing: s.doing, clock: s.clock, go: s.go })),
    ...(w.agents || []).map((t) => ({ kind: 'agent', key: t.desc, who: t.agent || 'agent', what: t.desc, doing: t.activity, clock: t.clock })),
    ...(w.background || []).map((t) => ({ kind: 'shell', key: t.desc, who: 'shell', what: t.desc, whatMono: true, doing: t.activity && t.activity !== 'shell' ? t.activity : '', clock: t.clock, quiet: true })),
  ]);
  // activity draws the ActivityLines just above the composer: one line for each thing running, saying who it is, what
  // it is doing in words, and for how long. Nothing running, no lines and no room taken. More than three fold to a
  // count. When one ends its line goes, and it is a line in the transcript where it ended, as a tool result is.
  // Pressing a line opens its detail: at the desk in the middle, with the conversation on its right and the line lit;
  // on touch as a sheet. list: [{ kind, key, who, what, doing, clock, quiet }]. o: { on }
  O.activity = (list, o = {}) => {
    if (!list || !list.length) return '';
    const cap = 3;
    const line = (a) => `<a class="${cls('act', a.kind, a.key === o.on && 'on')}" href="${O.go(a.go || 'activity-open')}"${lit(a.key === o.on)}>${O.stateGlyph(a.quiet ? 'idle' : 'working')}<span class="who">${esc(a.who)}</span>`
      + `<span class="${cls('what', a.whatMono && 'mach')}">${esc(a.what)}</span>${when(a.doing, () => `<span class="doing mach">${esc(a.doing)}</span>`)}<span class="clock">${esc(a.clock || '')}</span>${icon('chevronRight')}</a>`;
    return `<div class="acts" aria-label="running now"><div class="col">${each(list.slice(0, cap), line)}`
      + `${when(list.length > cap, () => `<a class="act more" href="${O.go('activity-several')}"><span class="what">and ${list.length - cap} more running</span>${icon('chevronRight')}</a>`)}</div></div>`;
  };
  // activityPage draws the detail of one running thing, opened from its line. a: { kind, who, what, doing, clock, brief,
  //   lines: [ToolLine data], under (what it belongs to) }. o: { close }
  O.activityPage = (a, o = {}) => O.recordPage({
    label: 'running now', kind: 'running', face: O.stateGlyph(a.quiet ? 'idle' : 'working'), here: `${a.who} · ${a.what}`, close: o.close || 'activity-one',
    state: O.pill(`running · ${a.clock}`, 'live'),
    body: `<section aria-label="what it is for">${O.sec('What it is for', { icon: 'goal' })}<p class="summary measure ink-2">${O.md(a.brief || a.what)}</p>${when(a.under, () => `<p class="inote"><span>${O.md(a.under)}</span></p>`)}</section>`
      + `<section aria-label="what it is doing">${O.sec('What it is doing', { icon: 'clock', hue: 'live' })}<div class="lines">${each(a.lines || [{ name: 'Read', arg: a.doing || '', status: 'running', clock: a.clock }], O.toolLine)}</div>`
      + `<p class="inote"><span>When it ends, its line above the composer goes, and it is a line in the conversation where it ended.</span></p></section>`,
  });

  // recordTitle is the title row of a thing that was opened. It begins with the way back: Fold back, at the card's
  // left edge, where the neck from its row in the inbox's tree comes in, since folding sends the card back along the
  // neck into that row (D15). Then the mark its row has in the tree and the word for its kind (t.kind, t.face), so the
  // page says which row it is; its crumbs, each a link up; its own commands; and its state on the line under them.
  // Nothing in the head opens a window. t.from: 'right' is the old action bar's panel, which came from the right and
  // closes there; only the baseline draws it.
  O.recordTitle = (t) => O.titleRow({ ...t, paneKind: t.kind, paneFace: t.face, state: undefined, line2: t.state, toggle: false, back: undefined, crumbs: t.crumbs || [], dir: undefined, noStrip: true,
    fold: when(t.from !== 'right', () => O.btn('Fold back', { class: 'foldback', icon: 'foldBack', kbd: ']', tip: 'Fold it back into its row in the inbox: the conversation takes the room again', tipSide: 'right', go: t.close })),
    cmds: `${t.cmds || ''}${when(t.from === 'right', () => O.btn('Close', { icon: 'close', kbd: ']', tip: 'Close it: back to its conversation alone', tipSide: 'left', go: t.close }))}` });

  // endedBar stands where the dock was when the conversation steering a live epic has ended. The epic is never left
  // without one: the first way on continues in a new conversation that starts with the contract and the epic's log.
  O.endedBar = (e) => `<div class="dock"><div class="col"><div class="dock-box ended" data-state="stopped">${O.stateBar({ state: 'stopped', word: 'ended', what: e.when, controls: '' })}`
    + `<div class="ended-body"><p>${esc(e.text)}</p><div class="acts">${e.acts || O.btn('Continue in a new conversation', { variant: 'primary', icon: 'plus', go: 'epic-moved' }) + O.btn('Steer from another…', { variant: 'quiet', go: 'epic-handover' })}</div></div></div></div></div>`;

  // convoPage draws a conversation's page. Its head is the title row, which names what the conversation is working on
  // after its title (workLinks), the machine's band, and its goal when it has one. Under the head is the chat, which
  // is the page: the reader, the activity lines for what is running, and the dock. There is no rail and no strip of
  // tiles. At the desk what is opened is a card set into this page, under its head and beside its chat (O.held). On
  // touch what is opened is a sheet over the chat, under the head.
  // c: { title, band, work (what it works on and what runs under it; null for neither), on (the thing that is open),
  //   paneKind ('act': the thing open is one of its running things, and that line is lit), noWork (its title names no
  //   work: the work is the card beside it), find, items, reader, dock, activity (the lines, when they are not the
  //   work's), ended, notices, class, label, over (on touch: the sheet) }
  // On touch the header has three states (c.head): open (title, meters, subject); scrolled, while reading back, the
  // title and the subject without the meters; and keyboard, with nothing at all.
  O.convoPage = (c) => {
    const touch = O.touch();
    const head = touch ? c.head || 'open' : 'open';
    const act = c.paneKind === 'act';
    const lines = c.activity !== undefined ? c.activity : O.activityOf(c.work);
    const foot = c.ended ? O.endedBar(c.ended) : O.activity(lines, { on: act ? c.on : undefined }) + (c.dock === null ? '' : O.dock(c.dock || {}));
    const subject = O.subject(c.work, { on: act || !touch ? undefined : c.on });
    const title = { ...c.title, work: c.noWork ? '' : O.workLinks(c.work, { on: act || !touch ? undefined : c.on, allGo: c.allGo }) };
    const body = O.reader(c.items || [], c.reader || {});
    if (touch) {
      return O.page({ class: c.class, label: c.label || 'conversation', notices: c.notices, over: c.over,
        title: O.titleRow(head === 'open' ? title : { ...title, noStrip: true, folded: head === 'keyboard' }),
        pinned: (c.band || '') + (head === 'keyboard' ? '' : subject) + when(c.find, () => O.findBar(c.find)), body, foot });
    }
    return `<div class="cwrap">${O.titleRow(title)}${subject}`
      + O.page({ class: c.class, label: c.label || 'conversation', notices: c.notices, over: c.over, pinned: (c.band || '') + when(c.find, () => O.findBar(c.find)), body, foot })
      + `</div>`;
  };

  // held draws what was opened with its conversation (D12): the conversation is the ground everything is on, its head
  // across the top and its chat down the right, and what was opened is a card set into it. The conversation's row and
  // the opened thing's row in the inbox are necks into the two. f: { record (html), conversation (html),
  //   join (another way to join the three, drawn only by the compare group: 'side' (D11) | 'stacked' | 'fused') }
  O.held = (f) => `<div class="${cls('xframe', f.join && `j-${f.join}`)}" aria-label="what you opened, and the conversation that owns it"><div class="xcard xmid">${f.record}</div><div class="${cls('xcard', f.join === 'stacked' ? 'xtalk' : 'xconv')}">${f.conversation}</div></div>`;

  // app draws the desk frame: the inbox and one, two or three pages. a: { inbox, inboxState, pages, over, narrow,
  //   join (the compare group's other ways to join an opened thing to the inbox) }
  O.app = (a) => `<div class="${cls('app', a.narrow && 'narrow')}" data-inbox="${esc(a.inboxState || 'docked')}" data-side="${esc(a.side || 'rail')}"${attrs({ 'data-join': a.join })}>${when(a.inbox, () => O.inboxRail(a.inbox) + O.inbox(a.inbox))}${(a.pages || []).join('')}${a.over || ''}</div>`;

  // screen draws the phone frame: one page at a time. s: html of the page, o.over: a sheet or a toast.
  O.screen = (html, o = {}) => `<div class="app touch">${html}${o.over || ''}</div>`;

  // projectPage draws a Project: everything working in one directory, as its conversations, each with what it last
  // said and, under it, the epics and contracts it steers as live cards. p: { name, path, host, counts: [[icon, text,
  //   tone]], convos: [row + said, ctx, cards: [WorkCard data]], ended }
  O.projectPage = (p) => {
    const touch = O.touch();
    const convo = (r) => `<div class="pconv"><a class="pc-row" href="${O.go(r.id)}">${O.stateGlyph(r.state)}<span class="t">${esc(r.title)}</span>`
      + `<span class="${cls('said', r.l2kind === 'asks' && 'asked')}">${when(r.l2kind === 'asks', () => icon('question'))}${when(r.tool, () => `${esc(r.tool)} `)}${esc(r.said || r.l2 || '')}</span>`
      + `<span class="end">${O.ctx(r.ctx, { bare: true })}<span class="id">${esc(r.age)}</span>${icon('chevronRight')}</span></a>`
      + `${when(r.design || (r.cards && r.cards.length), () => `<div class="pc-kids">${when(r.design, () => O.designCard(r.design))}${when(r.cards && r.cards.length, () => `<div class="cards">${each(r.cards, O.workCard)}</div>`)}</div>`)}</div>`;
    return O.page({
      label: 'project',
      title: O.titleRow({ toggle: !touch, waiting: 6, back: touch ? 'inbox-home' : undefined, here: p.name, one: true, cmds: O.btn('New session here', { icon: 'plus', go: 'new-form' }), strip: O.W.strip(null), noStrip: touch, touchCmds: false, menu: p.menu }),
      body: `<div class="spage"><div class="inner"><section class="proj-head"><span class="path">${esc(p.path)}${when(p.host, () => ` · on ${esc(p.host)}`)}</span><div class="counts">${each(p.counts, ([ic, text, tone]) => `<span class="${tone || ''}">${icon(ic)}${esc(text)}</span>`)}</div></section>`
        + `<section>${O.sec('Conversations', { icon: 'chat', hue: '1', n: p.convos.length })}<div class="pconvs">${each(p.convos, convo)}</div></section>`
        + `${p.after || ''}${when(p.ended, () => `<section><button class="fold-line">${icon('chevronRight')}<span>${esc(p.ended)}</span></button></section>`)}</div></div>`,
      foot: when(touch, () => `<div class="cmdbar">${O.btn('New session here', { icon: 'plus', class: 'grow', go: 'new-form' })}</div>`),
      over: p.over,
    });
  };

  // ---------- over the page ----------

  // notice draws one Notice: what it is about (a gauge, a state, or an icon), who and what in two lines, when, and
  // what to do about it. x: { tone, gauge, state, icon, dir, title, body, when, act, unread }
  O.notice = (x, flat = false) => `<div class="${cls('notice', x.tone, flat && 'flat', flat && x.unread && 'unread')}" role="status">${x.gauge ? O.gauge(x.gauge) : x.state ? O.stateGlyph(x.state) : icon(x.icon || 'bell')}`
    + `<div class="t">${when(x.dir, () => `<span class="dirn">${esc(x.dir)}</span> `)}${esc(x.title)}</div><span class="when">${esc(x.when || '')}</span><div class="b">${esc(x.body)}</div>`
    + `${when(!flat, () => `<div class="acts">${O.btn(x.act || 'Open', { variant: x.tone === 'attention' ? 'primary' : '' })}${O.btn('Dismiss', { variant: 'quiet' })}</div>`)}</div>`;

  // notices draws a NoticeStack: the newest notices as they arrive. n: { list, more }
  O.notices = (n) => `<aside class="notices" aria-label="notices">${each(n.list, (x) => O.notice(x))}`
    + `${when(n.more, () => `<a class="rest link" href="${O.go('notices-centre')}">${n.more} more in Notices</a>`)}</aside>`;

  // noticeCentre draws where notices collect: every one since you last cleared them, newest first, by day.
  // days: [[day, [notice]]]. On touch it is a page.
  O.noticeList = (days) => (days.length ? each(days, ([day, list]) => `<div class="day">${esc(day)}</div><div class="nlist">${each(list, (x) => O.notice(x, true))}</div>`)
    : `<div class="blank"><span class="t-body">No notices.</span><span>Questions, endings and failures from sessions and epics you are not looking at collect here.</span></div>`);
  O.noticeCentre = (days) => `<section class="ncentre" role="dialog" aria-label="notices"><div class="head"><h2 class="t-title">Notices</h2>${when(days.length, () => O.btn('Mark all read', { variant: 'quiet' }))}${O.iconBtn('close', 'Close', { tip: 'Close  esc', tipSide: 'left' })}</div>${O.noticeList(days)}</section>`;

  // panel draws a Panel over the page, dimming it.
  O.panel = (title, body, o = {}) => `<div class="scrim"><section class="${cls('panel', o.wide && 'wide')}" role="dialog" aria-label="${esc(title)}"><div class="head"><h2 class="t-title">${esc(title)}</h2>${when(o.hint, () => `<span class="t-small ink-3">${o.hint}</span>`)}${O.iconBtn('close', 'Close', { tip: 'Close  esc', tipSide: 'left' })}</div>${body}</section></div>`;

  // sheet draws a Sheet rising from the foot of a phone screen.
  O.sheet = (body, o = {}) => `<div class="sheet-scrim"><section class="sheet" role="dialog">${when(o.title, () => `<div class="sheet-head"><b>${esc(o.title)}</b>${esc(o.sub || '')}</div>`)}${body}</section></div>`;

  // toast draws a Toast.
  O.toast = (text, action) => `<div class="toast" role="status"><span class="grow">${esc(text)}</span>${when(action, () => O.btn(action, { variant: 'quiet' }))}</div>`;

  // The key list, grouped by what the keys are for. Every key the client answers to is here.
  O.KEYS = [
    ['Moving', [[['j', 'k'], 'down and up the inbox'], [['g g', 'G'], 'first and last row'], [['w'], 'next thing that waits on you'], [['n'], 'next new row'], [['h'], 'back one page'], [['⏎'], 'open the row and go to its reply box'], [['⇧ ⇥'], 'from a reply box, back to the inbox']]],
    ['The inbox', [[['b'], 'bring the inbox out from its rail; again to tuck it back'], [['B'], 'pin the inbox beside the page'], [['/'], 'search sessions and epics'], [['v'], 'archived'], [['A'], 'archive the row'], [['x'], 'mark it seen'], [['e'], 'mark it seen and go to the next new row'], [['N', '⌘K'], 'new session, or find one']]],
    ['Reading', [[['i'], 'go to the reply box'], [['/'], 'in an empty reply box: find in the conversation'], [['⇞', '⇟'], 'in an empty reply box: page the conversation'], [['o'], 'open or close a compaction'], [[']'], 'shut the open panel, or reopen the last one'], [['m'], 'hide or show the meters']]],
    ['Answering and stopping', [[['1', '…', '9'], 'answer the question on screen with that option'], [['⏎'], 'send'], [['⇧ ⏎'], 'a new line'], [['↑'], 'in an empty reply box: edit the newest queued message'], [['esc'], 'take queued messages back, then interrupt a working turn']]],
    ['Everywhere', [[['?'], 'this list'], [['esc'], 'close a menu, a panel, find, or this list']]],
  ];
  O.keyList = () => O.panel('Keys', `<div class="keygroups">${each(O.KEYS, ([group, lines]) => `<div class="keygroup"><span class="t-label">${esc(group)}</span>${each(lines, ([ks, what]) => `<div class="keyline"><span class="ks">${each(ks, (k) => (k === '…' ? '<span class="ink-4">…</span>' : O.kbd(k)))}</span><span>${esc(what)}</span></div>`)}</div>`)}</div>`, { wide: true, hint: `${O.kbd('?')} or ${O.kbd('esc')} closes` });

  // newPanel draws the New panel (the palette). n: { query, state: 'empty' | 'working' | 'results' | 'noresults' |
  //   'form' | 'error', rows: [{ kind, title, note, first }], cur, form: { dir, text, starting } }
  O.NEW_KINDS = { jump: 'go to', resume: 'resume', continue: 'continue', pane: 'start in', fresh: 'start in' };
  O.newBody = (n) => {
    const ask = O.field({ icon: 'search', value: n.query, placeholder: 'A directory, a session, or what you want to start', state: n.state === 'form' ? '' : 'focused', trail: n.state === 'working' ? '<span class="count">asking…</span>' : O.kbd('⏎') });
    const rows = when(n.rows && n.state !== 'form', () => `<div class="rows">${each(n.rows, (r, i) => `<button class="${cls('pick-row', n.cur === i && 'cur')}"><span class="k">${esc(O.NEW_KINDS[r.kind] || r.kind)}</span><span class="t">${esc(r.title)}</span>${when(r.first, () => O.chip('starts with your words', 'live'))}<span class="n">${esc(r.note)}</span></button>`)}</div>`);
    const form = when(n.state === 'form', () => `<div class="form-row"><span class="t-label">Directory</span>${O.field({ icon: 'folder', value: n.form.dir })}</div>`
      + `<div class="form-row"><span class="t-label">First message</span><div class="field area focused">${esc(n.form.text)}</div></div>`
      + `<div class="foot">${O.btn('Other results', { variant: 'quiet', icon: 'back' })}<span class="end">${when(n.form.starting, '<span class="inote">starting…</span>')}${O.btn('Start the session', { variant: 'primary', kbd: O.touch() ? '' : '⌘⏎', state: n.form.starting ? 'disabled' : '' })}</span></div>`);
    const hint = n.state === 'empty' ? O.inote('Name a directory to start a session there, or say a few words about a session to find it.')
      : n.state === 'noresults' ? O.inote(`Nothing found for “${n.query}”. Try a directory name.`)
        : n.state === 'error' ? O.inote(n.error || 'The search did not finish.', 'error') : '';
    return `${ask}${hint}${rows}${form}`;
  };
  O.newPanel = (n) => (O.touch() ? O.sheet(`<div class="sheet-body">${O.newBody(n)}</div>`, { title: 'New session' }) : O.panel('New session', O.newBody(n), { hint: `${O.kbd('N')} or ${O.kbd('⌘K')}` }));

  // confirmSheet draws a ConfirmButton's Asking state on touch.
  O.confirmSheet = (question, yes, no = 'Keep it running', sub = '') => O.sheet(`<div class="foot">${O.btn(no)}${O.btn(yes, { variant: 'danger' })}</div>`, { title: question, sub });
})();
