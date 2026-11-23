// Round 8 wireframe: what every scenario stands on. The desk frame, the conversation that works the design, the
// design's page at each moment of its life, and the helper that registers a scenario for the desk and the phone.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const Q = D.Q;
  const S = D.SETTLED;

  O.desk = (o) => O.app({ inboxState: o.inboxState || 'docked', inbox: o.inbox === null ? null : W.inbox({ open: o.open, cur: o.cur, ...(o.inbox || {}) }), pages: o.pages, over: o.over, narrow: o.narrow, side: o.side });
  O.home = (o = {}) => O.screen(O.inbox(W.inbox(o)), { over: o.over });
  // lampPage is an ordinary working session in another project: what stands under a notice.
  O.lampPage = (o = {}) => O.convoPage({ title: { ...W.lampTitle, cmds: O.convoCmds(), ...(o.title || {}) }, items: W.lamp, dock: { ...W.lampDock, ...(o.dock || {}) }, ...o.page });

  // convo draws the conversation that works the design: the middle of every desk scenario.
  D.convo = (c = {}) => O.convoPage({
    title: { dir: 'tidepool', here: c.title || D.TITLE, strip: W.strip(c.ctx || W.ctx.low), cmds: O.convoCmds(), menu: c.titleMenu },
    work: c.work === undefined ? D.work() : c.work, on: c.on, paneKind: c.paneKind, allGo: c.allGo, panel: c.panel, activity: c.activity, items: c.items || D.talk('research'), dock: c.dock === undefined ? D.DOCK.done() : c.dock,
    ended: c.ended, notices: c.notices, over: c.over, head: c.head, reader: c.reader, band: c.band, noWork: c.noWork,
  });

  // pair draws the desk: the conversation, and a pane open beside its chat when there is one. A pane opened from the
  // title's work link sits in the bracket that begins at the name; o.paneKind 'act' is the detail of something running.
  D.pair = (convo, panel, o = {}) => O.desk({
    inboxState: o.inbox || 'rail', open: D.ROW_ID, side: panel ? 'panel' : 'rail', over: o.over,
    pages: [D.convo({ ...convo, on: panel ? o.on || D.SLUG : undefined, paneKind: o.paneKind, panel: panel ? O.sidePane({ kind: o.paneKind, label: panel.label, page: panel.page }) : '' })],
  });

  // explore draws the desk as he asked to try it (D10): the inbox on the left, with the design expanded as a tree and
  // the thing opened from it current; what was opened in the middle; the conversation that owns it on the right.
  // Under 1250 the inbox is its rail, which keeps the design's lineage as a stack of marks under its project.
  // o: { on (the slug opened: the design, or one of its contracts or epics), row (D.row's options for the inbox's
  //   design row at this moment), inbox ('docked' | 'rail'), over }
  D.explore = (convo, record, o = {}) => {
    const row = D.row(o.row || {});
    const design = row.epics.find((e) => e.design);
    // The thing opened is the scenario's on, or else what its conversation names as here.
    const on = o.on || convo.here;
    const kid = design && (design.kids || []).find((k) => k.slug === on);
    return O.desk({
      inboxState: o.inbox || (O.frame === 'narrow' ? 'rail' : 'docked'), open: D.ROW_ID, cur: kid ? kid.id : design && design.id, side: 'explore', over: o.over,
      inbox: o.row ? { designRow: o.row } : undefined,
      pages: [record, D.convo({ ...convo, on: undefined, panel: '', noWork: true })],
    });
  };

  // reg gives a group's register. basis says where the drawing comes from (see frame.js). make() returns what the
  // scenario draws, and is called in the frame that draws it:
  //   { convo (the conversation's data), record (a function drawing the pane's page), label, on (the thing of the
  //     subject, or the activity line, the pane came from), paneKind, desk (a function drawing the whole desk),
  //     deskOver, phone (a function drawing the phone's page, when it is not the conversation with the record as a
  //     sheet over it), phoneOver }
  // extra: { differs, narrow, desk: null, phone: null }
  D.reg = (group) => (id, title, basis, note, make, extra = {}) => O.scenario({
    id, group, title, basis, note, differs: extra.differs, narrow: extra.narrow,
    desk: extra.desk === null ? undefined : () => {
      const m = make();
      if (m.desk) return m.desk();
      // A design, a contract or an epic opens in the middle, with its conversation on the right (D10). Only the detail
      // of something running still opens beside the chat, since it is opened from the chat's own activity line.
      if (m.record && m.paneKind !== 'act') return D.explore(m.convo || {}, m.record(), { on: m.on, row: m.inboxRow, inbox: m.inboxState, over: m.deskOver ? m.deskOver() : undefined });
      return D.pair(m.convo || {}, m.record ? { label: m.label || 'design', page: m.record() } : null, { over: m.deskOver ? m.deskOver() : undefined, on: m.on, paneKind: m.paneKind });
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
