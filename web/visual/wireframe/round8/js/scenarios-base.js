// Round 8 wireframe: what every scenario stands on. The desk frame, the conversation that works the design, the
// design's page at each moment of its life, and the helper that registers a scenario for the desk and the phone.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const Q = D.Q;
  const S = D.SETTLED;

  O.desk = (o) => O.app({ inboxState: o.inboxState || 'docked', inbox: o.inbox === null ? null : W.inbox({ open: o.open, cur: o.cur, ...(o.inbox || {}) }), pages: o.pages, over: o.over, narrow: o.narrow, side: o.side, join: o.join });
  O.home = (o = {}) => O.screen(O.inbox(W.inbox(o)), { over: o.over });
  // lampPage is an ordinary working session in another project: what stands under a notice.
  O.lampPage = (o = {}) => O.convoPage({ title: { ...W.lampTitle, cmds: O.convoCmds(), ...(o.title || {}) }, items: W.lamp, dock: { ...W.lampDock, ...(o.dock || {}) }, ...o.page });

  // convo draws the conversation that works the design: the page when nothing is opened from it, and the card on the
  // right when something is (c.compact: its machine band is one row).
  D.convo = (c = {}) => O.convoPage({
    title: { dir: 'tidepool', here: c.title || D.TITLE, strip: { ...W.strip(c.ctx || W.ctx.low), compact: c.compact }, cmds: O.convoCmds(), menu: c.titleMenu },
    work: c.work === undefined ? D.work() : c.work, on: c.on, paneKind: c.paneKind, allGo: c.allGo, activity: c.activity, items: c.items || D.talk('research'), dock: c.dock === undefined ? D.DOCK.done() : c.dock,
    ended: c.ended, notices: c.notices, over: c.over, head: c.head, reader: c.reader, band: c.band, noWork: c.noWork,
  });

  // alone draws the desk with a conversation and nothing opened from it: the inbox on its rail, and the chat as the
  // page. o.tree: the inbox is docked instead and shows the conversation's block as it is at this moment, the way
  // D.explore draws it, since that is where he opens something from (the state a move starts in or ends in). Under
  // 1250 it is on its rail, as it is when something is opened.
  D.alone = (convo, o = {}) => (o.tree
    ? O.desk({ inboxState: 'docked', side: 'tree', open: D.ROW_ID, cur: '', over: o.over, inbox: { at: o.at || D.ROW_ID, dirs: D.tree(convo, o).dirs }, pages: [D.convo(convo)] })
    : O.desk({ inboxState: o.inbox || 'rail', open: D.ROW_ID, over: o.over, pages: [D.convo(convo)] }));

  // rowOf gives the inbox's row for the conversation at the moment a scenario draws, from what the conversation works
  // on: what it asks on the conversation's own line, the design's state in words, and under the design each contract,
  // or the contract's epic once it has one. A scenario that needs more (the workers on an epic) gives its own row.
  const DOT_WORDS = { draft: 'contract · being drafted', attention: 'contract · proposed', live: 'contract · being revised', ok: 'contract · accepted', quiet: 'contract · waits' };
  D.rowOf = (work, convo = {}) => {
    const d = (work.designs || [])[0];
    if (!d) return {};
    const usual = Object.fromEntries(D.row().epics[0].kids.map((k) => [k.slug, k]));
    const grid = d.grid || [];
    const names = grid.length === 4 ? D.KEYS.map((k) => D.BASE[k].name) : grid.length === 1 ? [grid[0] === 'draft' ? D.SLUG : 'office-alerts'] : [];
    const kids = names.map((slug, i) => {
      const e = (work.epics || []).find((x) => x.slug === slug);
      if (e) return { id: `epic-${slug}`, slug, rim: e.rim, words: e.state, ended: /^released/.test(e.state), go: e.go };
      const k = usual[slug] || { id: 'contract-drafting', go: 'contract-drafting' };
      return { id: k.id, slug, contract: true, count: '', words: DOT_WORDS[grid[i]] || 'contract', go: grid[i] === 'draft' ? 'contract-drafting' : k.go };
    });
    const ask = d.asks && d.asks.length ? d.asks[0].asks : '';
    const dock = convo.dock || {};
    return { state: dock.state === 'working' ? 'working' : ask ? 'waiting' : 'done', l2kind: ask ? 'asks' : '', l2: ask || `tide-alerts: ${d.state}`, age: '1m',
      design: { count: grid.length ? `${grid.length} ${grid.length === 1 ? 'contract' : 'contracts'}` : '', words: `design · ${d.state}`, blocker: '', waits: ask ? 1 : 0, live: d.live, kids } };
  };

  // explore draws the desk with something opened (D12): the inbox on the left, with the conversation that owns the
  // thing as a tab whose tree is expanded; the conversation as the ground of the rest, its head across the top and its
  // chat down the right; and the thing as a card set into it. The conversation's row and the thing's row in the tab
  // are necks into the two. Under 1250 the inbox is its rail, which keeps the same tab as nested marks.
  // o: { on (the slug opened: the design, or one of its contracts or epics; or the key of a running thing),
  //   row (D.row's options for the inbox's design row at this moment), inbox ('docked' | 'rail'), over,
  //   act (the thing opened is one of the conversation's running things), bracket (a candidate colour, to compare),
  //   rowWith (a function that changes the conversation's row in the tree, for a conversation that is not the usual),
  //   join (another way to join the three, for the compare group: 'side' (D11) | 'stacked' | 'fused'),
  //   at (the id of the conversation whose project the inbox is scrolled to, when it is not this one) }
  D.explore = (convo, record, o = {}) => {
    const work = convo.work === undefined ? D.work() : convo.work;
    const { dirs, cur } = D.tree(convo, o);
    const on = o.on || convo.here;
    const html = O.desk({
      inboxState: o.inbox || 'docked', open: D.ROW_ID, cur, side: 'explore', join: o.join, over: o.over,
      inbox: { lit: D.ROW_ID, at: o.at, dirs },
      pages: [O.held({ record, join: o.join, conversation: D.convo({ ...convo, work, on: o.act ? on : undefined, paneKind: o.act ? 'act' : undefined, noWork: true, compact: o.join !== 'stacked' }) })],
    });
    return o.bracket ? html.replace('<div class="app"', `<div data-bracket="${o.bracket}" class="app"`) : html;
  };
  // tree gives the inbox's projects with this conversation's row as it is at this moment, and the id of the row of
  // what is opened (o.on, o.act, o.row, o.rowWith as D.explore takes them). What runs under the conversation is in the
  // tree: the design's own steps under the design, the rest under the conversation.
  D.tree = (convo, o = {}) => {
    const work = convo.work === undefined ? D.work() : convo.work;
    const run = O.activityOf(work).map((a) => ({ id: `run-${a.key}`, who: a.who, what: a.what, quiet: a.quiet, step: a.kind === 'step' }));
    const base = D.row(o.row || D.rowOf(work, convo));
    const mine = { ...base, running: run.filter((a) => !a.step), epics: base.epics.map((e) => (e.design ? { ...e, steps: run.filter((a) => a.step) } : e)) };
    const row = o.rowWith ? o.rowWith(mine) : mine;
    const design = row.epics.find((e) => e.design);
    const on = o.on || convo.here;
    const kid = design && (design.kids || []).find((k) => k.slug === on);
    const cur = o.act ? `run-${on}` : on === 'all' ? '' : kid ? kid.id : design ? design.id : '';
    return { cur, dirs: W.dirs({}).map((d) => (d.name !== 'tidepool' ? d : { ...d, rows: d.rows.map((r) => (r.id === D.ROW_ID ? row : r)) })) };
  };

  // reg gives a group's register. basis says where the drawing comes from (see frame.js). make() returns what the
  // scenario draws, and is called in the frame that draws it:
  //   { convo (the conversation's data), record (a function drawing the page of what was opened), on (the thing
  //     opened), paneKind ('act': it is one of the conversation's running things), inboxRow, rowWith, inboxState, desk (a
  //     function drawing the whole desk), deskOver, phone (a function drawing the phone's page, when it is not the
  //     conversation with the record as a sheet over it), phoneOver }
  // extra: { differs, narrow, desk: null, phone: null }
  D.reg = (group) => (id, title, basis, note, make, extra = {}) => O.scenario({
    id, group, title, basis, note, differs: extra.differs, narrow: extra.narrow,
    desk: extra.desk === null ? undefined : () => {
      const m = make();
      if (m.desk) return m.desk();
      const over = m.deskOver ? m.deskOver() : undefined;
      // Whatever is opened takes the middle, with its conversation on the right (D10, D11).
      if (m.record) return D.explore(m.convo || {}, m.record(), { on: m.on, act: m.paneKind === 'act', row: m.inboxRow, rowWith: m.rowWith, inbox: m.inboxState, over });
      return D.alone(m.convo || {}, { over });
    },
    phone: extra.phone === null ? undefined : () => {
      const m = make();
      const over = m.phoneOver ? m.phoneOver() : '';
      if (m.phone) return O.screen(m.phone(), { over });
      // On touch a record is a sheet over the chat, under the conversation's head, where its name is lit in the title.
      return O.screen(D.convo({ ...(m.convo || {}), on: m.on || D.SLUG, paneKind: m.paneKind, over: m.record() + over }));
    },
  });

  // design gives a design's page data, with what every moment shares.
  D.design = (over = {}) => ({ slug: D.SLUG, dir: 'tidepool', idea: D.IDEA, ideaFrom: D.IDEA_FROM, conversation: D.CONVO, pills: [], ...over });

  // ---------- what is settled by each moment ----------

  D.QS = {
    // Before the split no contract exists, so Q3 does not yet name the one that will carry it.
    asked: () => [Q.Q1, Q.Q2, { ...Q.Q3, contract: undefined, concerns: [] }, Q.Q4],
    answered: () => [{ ...D.Q3_ASKED_BACK, contract: undefined, concerns: [] }, S.Q1(), S.Q2(), S.Q4()],
    steel: () => [Q.Q5, Q.Q6, D.Q3_ASKED_BACK, S.Q1(), S.Q2(), S.Q4()],
    decided: () => [D.Q3_ASKED_BACK, S.Q5(), S.Q6(), S.Q1(), S.Q2(), S.Q4()],
    all: () => [S.Q3(), S.Q5(), S.Q6(), S.Q1(), S.Q2(), S.Q4()],
  };
  D.CHOSEN = { ...D.approaches, chosen: 0, by: 'you', at: '13:31', words: 'Yes, the sender.' };
  D.WORDS = { Research: '5 scouts · 1 not found · 1 blocked', Questions: '3 of 4 settled · Q3 open', Design: 'a sender on the change record · 4 contracts', Steelman: 'discovery: 6 findings · 2 were yours', Closure: 'ready', Proposed: '4 contracts' };
  // words gives the strip's words up to a stage, with the stage's own words given, and any other replaced.
  D.words = (stage, now, over = {}) => { const w = {}; const at = stage === 'done' ? 6 : O.DESIGN_STAGES.indexOf(stage); O.DESIGN_STAGES.forEach((s, i) => { if (i < at) w[s] = D.WORDS[s]; }); if (stage !== 'done') w[stage] = now; return { ...w, ...over }; };

  // The steelman's section at each moment. The Director runs both passes; nothing here starts one.
  const satisfied = (id) => ({ D1: 'change-feed R2 compares the content hash.', D2: 'office-alerts F1 and R2 and pilot-push R1 say per channel.', D3: 'office-alerts R3’s test runs in `./alerts`.', D4: 'change-feed R3 sends a missed change late, marked late.' }[id]);
  const closed = () => D.disposed(D.DISPOSED).map((f) => (f.disp === 'adopted' ? { ...f, closure: { state: 'satisfied', text: satisfied(f.id) } } : f));
  D.steel = {
    running: () => ({ budget: D.BUDGET.running, discovery: { state: 'running', clock: '3:12', read: D.READ1 } }),
    returned: () => ({ budget: D.BUDGET.discovered(), discovery: D.discovery(), ledger: { findings: D.disposed(D.DIRECTOR_ONLY) } }),
    decided: () => ({ budget: D.BUDGET.discovered(), discovery: D.discovery(), ledger: { findings: D.disposed(D.DISPOSED) }, end: 'Every finding has its disposition. The Director is revising the drafts; closure runs by itself when they are revised.' }),
    closing: () => ({ budget: D.BUDGET.closing, discovery: D.discovery(), ledger: { findings: D.disposed(D.DISPOSED), frozen: 'frozen 14:50, when closure started', fold: true }, closure: { state: 'running', clock: '2:07', read: D.READ2 } }),
    done: (over = {}) => ({ budget: D.BUDGET.closed(), discovery: D.discovery(), ledger: { findings: closed(), frozen: 'frozen 14:50, when closure started', fold: true }, closure: D.closure(), end: 'The steelman is finished. Both passes are used.', endKind: 'ok', ...over }),
  };
  D.closedFindings = closed;

  // ---------- the contracts at each moment ----------

  const all = (v) => ({ feed: { ...v }, office: { ...v }, pilots: { ...v }, history: { ...v } });
  D.DRAFTS = all({ state: 'drafting', go: 'contract-drafting' });
  D.REVISING = all({ state: 'revising', go: 'contract-revising' });
  D.PROPOSED = {
    feed: { state: 'ready', version: 1, go: 'contract-ready' },
    office: { state: 'proposed', version: 1, blocker: '1 decision · 1 added row · read “can’t be undone”', go: 'contract-proposed' },
    pilots: { state: 'proposed', version: 1, blocker: 'read “can’t be undone”: the first real push', go: 'contract-irreversible' },
    history: { state: 'proposed', version: 1, blocker: '1 added row: keep or strike', go: 'history-added-row' },
  };
  // grid gives a design's face for a set of contract states: a dot per contract.
  D.grid = (states) => D.list(states).map(O.dotOf);

  // After acceptance each contract's row is its epic: the rim, how many requirements are proven, and the epic hanging
  // under the row.
  const E = D.EPICS;
  const epicKid = (e, o = {}) => ({ id: `e-${e.slug}`, slug: e.slug, rim: e.rim, words: e.state, go: o.go || 'epic-from-design', ...o });
  const acc = (state, version, e, over = {}) => ({ state, version, rim: e.rim, words: over.words, short: over.short || e.state.split(' · ')[0], proven: over.proven, told: over.told, blocker: over.blocker, go: over.go || 'contract-accepted', epicRow: epicKid(e, over.epic) });
  D.AFTER = {
    waiting: {
      feed: acc('building', 1, E.feedWaitingFirst, { go: 'contract-accepted' }),
      office: acc('waiting', 2, E.officeWaiting, { short: 'waits for change-feed', go: 'contract-accept-chat' }),
      pilots: acc('waiting', 1, E.pilotsWaiting, { short: 'waits for change-feed' }),
      history: acc('waiting', 1, E.historyWaiting, { short: 'waits for two' }),
    },
    running: {
      feed: acc('released', 1, E.feedReleased, { short: 'released v0.47.0' }),
      office: acc('building', 2, E.officeBuilding, { go: 'contract-work', epic: { steps: [{ label: 'dedupe', pips: W.PIPS.run3, doing: 'implement · gate just check · 1:10' }, { label: 'port-from-table', pips: ['run', '', '', '', ''], doing: 'red · capturing the failing test' }] } }),
      pilots: acc('building', 1, E.pilotsBuilding),
      history: acc('waiting', 1, E.historyWaiting, { short: 'waits for two' }),
    },
    released: {
      feed: acc('released', 1, E.feedReleased, { short: 'released v0.47.0' }),
      office: acc('released', 2, E.officeReleased, { short: 'released v0.48.0' }),
      pilots: acc('released', 1, E.pilotsReleased, { short: 'released v0.48.1' }),
      history: acc('released', 1, E.historyReleased, { short: 'released v0.49.0' }),
    },
  };
  D.AFTER.gaps = {
    ...D.AFTER.released,
    pilots: acc('gaps', 1, E.pilotsGaps, { short: 'ended with gaps', blocker: 'R1 was not proven: the rota service refused test calls', told: 'The Director told you in the conversation, 17:40, with two ways on' }),
    history: acc('blocked', 1, E.historyBlocked, { short: 'cannot start', blocker: 'starts after pilot-push, which ended with gaps' }),
  };
  // epicsOf gives the design's epics for a set of accepted states.
  D.epicsOf = (states) => D.KEYS.map((k) => ({ slug: states[k].epicRow.slug, state: states[k].epicRow.words, rim: states[k].rim, go: states[k].epicRow.go, asks: states[k].asks }));

  // ---------- the design, proposed ----------

  D.PROP_ASK = [{ name: D.SLUG, icon: 'design', slug: D.SLUG, asks: '4 contracts proposed · each has something for you', act: 'Open', go: 'design-overview' }];
  D.FULL = () => ({ steelman: D.steel.done(), steelmanNote: 'discovery and closure used · ready', approaches: D.CHOSEN, research: D.researchAll(), researchNote: '4 returned · 1 blocked' });
  D.overview = (over = {}) => D.design({
    stage: 'Proposed', tone: 'attention', pills: [['4 contracts proposed', 'attention']], stageWords: D.words('Proposed', '0 of 4 accepted'),
    now: 'Closure came back ready and all four contracts are proposed. Each is accepted on its own: here, or by saying so in the conversation.',
    needs: [
      { icon: 'doc', text: '**change-feed** has nothing left: accept it', act: 'Read', go: 'contract-ready' },
      { icon: 'question', ids: ['Q3'], text: '**office-alerts**: every change, or only the next two days? Also one added row, and a step that cannot be undone', act: 'Read and decide', go: 'contract-proposed' },
      { icon: 'warn', text: '**pilot-push**: its last step cannot be undone: the first real push', act: 'Read', go: 'contract-irreversible' },
      { icon: 'plus', ids: ['A1'], text: '**alert-history**: one added row, failed sends listed too. Keep it or strike it', act: 'Decide', go: 'history-added-row' },
    ],
    contracts: D.list(D.PROPOSED), contractsNote: '4 proposed · 0 accepted', ...D.FULL(), questions: D.QS.decided(),
    log: D.log('start', 'q124', 'approach', 'split', 'discovery', 'd1236', 'q56', 'closure', 'proposed'), ...over,
  });
  D.propConvo = (extra = {}) => ({ items: D.talk('proposed', 4), work: D.work({ grid: D.grid(D.PROPOSED), state: '4 contracts proposed', asks: D.PROP_ASK }), here: D.SLUG, dock: D.DOCK.done('15:03'), ...extra });

  // ---------- one contract ----------

  D.VERS1 = () => [{ ...D.versions.v1, cur: true, newest: true }];
  D.VERS2 = () => [{ ...D.versions.v2, cur: true, newest: true }, D.versions.v1];
  // office gives office-alerts as proposed at 15:03: one decision open, one added row undecided.
  D.office = (over = {}, marks = {}) => D.contract('office', { state: 'proposed', version: 1, age: '6m', open: 1, record: 'v1 · proposed 15:03, after the steelman’s closure', versions: D.VERS1(), questions: [D.Q3_ASKED_BACK], ...over }, { A1: { asked: '15:03' }, ...marks });
  // office2 gives it after he said "Two days then.": v2, the decision settled, R1 changed.
  D.office2 = (over = {}, marks = {}) => D.contract('office', { state: 'proposed', version: 2, age: '2m', open: 0, record: 'v2 · proposed 15:07 · no steelman pass read v2', versions: D.VERS2(), questions: [S.Q3()], ...over },
    { R1: { text: 'A changed table for the next two days alerts the office within a minute.', changed: 2 }, A1: { asked: '15:03' }, ...marks });
  D.KEPT = { state: 'kept', by: 'you', at: '15:09', reason: 'Keep the retry.' };
  D.OFFICE_LEFT = ['1 decision (Q3)', '1 added row (A1)', 'read “can’t be undone”'];

  // The work on office-alerts, by requirement, sixteen minutes into its epic.
  const OTASKS = [
    { name: 'sender', req: 'R1', place: 'integrated', tone: 'ok', time: '6m' },
    { name: 'dedupe', req: 'R2', place: 'implement', tone: 'run', words: 'implement · gate just check', time: '1:10' },
    { name: 'port-from-table', req: 'R3', place: 'red', tone: 'run', words: 'red · capturing the failing test', time: '2m' },
    { name: 'retry', req: 'R4', place: 'planned', tone: 'plan' },
  ];
  const R = D.BASE.office.reqs;
  D.workOffice = (over = {}) => ({
    epic: 'office-alerts', rim: E.officeBuilding.rim, state: 'building · 16m', tone: 'live', go: 'epic-from-design',
    sentence: 'One requirement is proven, two are being worked on, and one has not started.',
    rows: [
      { id: 'R1', text: 'A changed table for the next two days alerts the office within a minute.', state: 'proven', tasks: [OTASKS[0]], red: 'holds', green: 'passes' },
      { id: 'R2', text: R[1].text, state: 'flight', tasks: [OTASKS[1]], red: 'holds', green: 'running' },
      { id: 'R3', text: R[2].text, state: 'flight', tasks: [OTASKS[2]], red: 'running', green: 'none' },
      { id: 'R4', text: R[3].text, state: '', tasks: [OTASKS[3]], red: 'none', green: 'none', note: 'starts when dedupe is done' },
    ], ...over,
  });
  // The epic of office-alerts, as round 6 draws an epic, with its way back to the design and the contract.
  D.epicOffice = (over = {}) => ({
    dir: 'tidepool', slug: 'office-alerts', summary: D.BASE.office.title, rim: E.officeBuilding.rim,
    design: 'tide-alerts · contract 2 of 4 · started after change-feed released', designGo: 'design-epics-running',
    contract: 'accepted 15:12 · v2 · severe care · 4 requirements', contractGo: 'contract-work', conversation: D.CONVO, conversationGo: 'subject-design-epics',
    controls: { pause: true, stop: true }, asOf: 'as of 16:14', state: 'building · 16m', tone: 'live',
    track: [{ name: 'Contract', state: 'done', words: 'accepted 15:12' }, { name: 'Build', state: 'now', words: '1 of 4 tasks done' }, { name: 'Review', state: 'ahead' }, { name: 'Release', state: 'ahead' }, { name: 'Report', state: 'ahead' }],
    now: 'Two tasks are being worked on.',
    running: [{ label: 'dedupe', pips: W.PIPS.run3, doing: 'implement · gate just check', time: '1:10' }, { label: 'port-from-table', pips: ['run', '', '', '', ''], doing: 'red · capturing the failing test', time: '2m' }],
    next: 'retry starts when dedupe is done.',
    history: [{ at: '16:12', text: '**dedupe** · checks passed, the gate is running' }, { at: '16:08', text: '**sender** · done · accepted by the judge' }, { at: '15:58', text: 'Started: **change-feed** released v0.47.0' }],
    tasks: OTASKS, hl: 'dedupe',
    reqs: [{ id: 'R1', text: 'A changed table for the next two days alerts the office within a minute.', red: 'holds', green: 'passes', proven: true }, { id: 'R2', text: R[1].text, red: 'holds', green: 'running' }, { id: 'R3', text: R[2].text, red: 'running', green: 'none' }, { id: 'R4', text: R[3].text, red: 'none', green: 'none' }],
    ...over,
  });

  // ---------- the project ----------

  // project gives tidepool's page, with the conversation that works the design and the design's card under it.
  D.project = (o = {}) => ({
    name: 'tidepool', path: '~/code/tidepool', host: 'halyard',
    counts: o.counts || [['chat', '4 conversations'], ['pools', '2 epics'], ['question', '6 things wait on you', 'is-attention'], ['clock', 'last change 2m ago']],
    convos: [
      { id: D.ROW_ID, state: o.state || 'waiting', title: D.TITLE, age: '6m', l2kind: o.l2kind === undefined ? 'asks' : o.l2kind, said: o.said || 'Four contracts are proposed. Accept each in Orrery, or tell me to accept them here.', ctx: W.ctx.low, design: o.design },
      { ...W.rows.beacon, said: 'Which fix should I make?', ctx: W.ctx.mid },
      { ...W.steerers.offlineplan, said: 'Release is running. I will tell you how it goes.', ctx: W.ctx.mid, cards: [] },
    ],
    ended: '3 ended conversations', over: o.over, after: o.after,
  });
})();
