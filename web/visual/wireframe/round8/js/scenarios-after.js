// Round 8 wireframe: after acceptance. Each contract's epic waiting on the epics it starts after, running, released or
// ended with gaps, seen from the design's overview, from the rail of the conversation that made it, from the project's
// page and from the inbox.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const after = D.reg('After acceptance');

  const G = { wait: { done: 0, started: 0, total: 0, tone: '' }, done5: { done: 5, total: 5, tone: 'ok', inner: 'check' } };
  const S = {
    waiting: {
      feed: { state: 'building', version: 2, words: 'building · 3 of 5 tasks', gauge: D.EPICS.feedBuilding.gauge, short: 'building · 3 of 5', go: 'epic-building' },
      office: { state: 'waiting', version: 3, words: 'waits its turn', gauge: G.wait, short: 'waits for change-feed', go: 'contract-accepted' },
      pilots: { state: 'waiting', version: 3, words: 'waits its turn', gauge: G.wait, short: 'waits for change-feed', go: 'contract-accepted' },
      history: { state: 'waiting', version: 1, words: 'waits its turn', gauge: G.wait, short: 'waits for two', go: 'contract-accepted' },
    },
    running: {
      feed: { state: 'released', version: 2, words: 'released v0.47.0', gauge: G.done5, short: 'released v0.47.0', go: 'epic-shipped' },
      office: { state: 'building', version: 3, words: 'building · 1 of 6 tasks', gauge: D.EPICS.officeBuilding.gauge, short: 'building · 1 of 6', go: 'epic-building' },
      pilots: { state: 'building', version: 3, words: 'building · 0 of 4 tasks', gauge: D.EPICS.pilotsBuilding.gauge, short: 'building · 0 of 4', go: 'epic-building' },
      history: { state: 'waiting', version: 1, words: 'waits its turn', gauge: G.wait, short: 'waits for two', go: 'contract-accepted' },
    },
    released: {
      feed: { state: 'released', version: 2, words: 'released v0.47.0', gauge: G.done5, short: 'released v0.47.0', go: 'epic-shipped' },
      office: { state: 'released', version: 3, words: 'released v0.48.0', gauge: { done: 6, total: 6, tone: 'ok', inner: 'check' }, short: 'released v0.48.0', go: 'epic-shipped' },
      pilots: { state: 'released', version: 3, words: 'released v0.48.1', gauge: { done: 4, total: 4, tone: 'ok', inner: 'check' }, short: 'released v0.48.1', go: 'epic-shipped' },
      history: { state: 'released', version: 1, words: 'released v0.49.0', gauge: { done: 3, total: 3, tone: 'ok', inner: 'check' }, short: 'released v0.49.0', go: 'epic-shipped' },
    },
  };
  S.gaps = { ...S.released, pilots: { state: 'gaps', version: 3, words: 'ended with gaps', blocker: 'R9 was not proven: the rota service refused test calls', gauge: { done: 3, started: 0, total: 4, tone: 'attention', inner: 'dash' }, short: 'ended with gaps', go: 'epic-ended-gaps' },
    history: { state: 'blocked', version: 1, words: 'cannot start', blocker: 'starts after pilot-push, which ended with gaps', gauge: G.wait, short: 'cannot start', go: 'contract-accepted' } };
  D.AFTER = S;

  const base = (over = {}) => D.design({ stage: 'Build', tone: 'live', steelman: D.steelDone(), approaches: D.CHOSEN, questions: [D.answered(D.Q.Q3, 0, 'you', { at: '15:06' }), D.answered(D.Q.Q4, 0, 'you', { at: '14:36' }), ...D.QS5], research: D.researchAll(), researchNote: '4 returned · 1 blocked',
    log: [{ at: '15:31', by: 'you', text: 'Accepted alert-history v1. Its epic waits for office-alerts and pilot-push.' }, { at: '15:20', by: 'you', text: 'Accepted pilot-push v3. Its epic waits for change-feed.' }, { at: '15:12', by: 'you', text: 'Accepted office-alerts v3. Its epic waits for change-feed.' }, D.LOG.acceptFeed], logMore: '14', ...over });
  const builtConvo = (epics, grid, more = []) => ({ items: D.talk('accepted', 5).concat(more), work: D.work({ grid, state: 'all accepted', epics }), here: D.SLUG, dock: D.DOCK.done('15:31') });
  const E = D.EPICS;
  const pilotsWaiting = { slug: 'pilot-push', state: 'waits for change-feed to release', gauge: G.wait, go: 'design-epics-waiting' };

  after('design-epics-waiting', 'Every contract accepted: epics waiting their turn', 'An accepted contract becomes an epic at once, and Orrery holds the epic until every epic it starts after has released. The overview’s map and rows are now the epics: a gauge for each, grey and dashed while it waits its turn, and its start-after chips say what it waits for. Waiting its turn asks nothing of you, so it is grey.', () => ({
    convo: builtConvo([E.feedBuilding, E.officeWaiting, pilotsWaiting, E.historyWaiting], ['live', 'quiet', 'quiet', 'quiet']), tone: 'live',
    record: () => O.designPage(base({ pills: [['4 of 4 accepted', 'ok'], ['change-feed is building', 'live']], stageWords: D.words('Build', '1 building · 3 wait their turn'), now: 'All four contracts are accepted. change-feed is building; the other three start when what they wait for has released.', contracts: D.list(S.waiting), contractsNote: '4 accepted · 1 building · 3 waiting their turn' })),
  }));
  after('design-epics-running', 'One released, two building', 'When an epic releases, its node and its start-after chips turn green, and the epics that waited only for it start by themselves. Nothing is asked of you between one contract’s release and the next one’s start.', () => ({
    convo: builtConvo([E.feedReleased, E.officeBuilding, E.pilotsBuilding, E.historyWaiting], ['ok', 'live', 'live', 'quiet'], [{ k: 'epicevent', v: 'release', text: 'Released v0.47.0. office-alerts and pilot-push have started.', slug: 'change-feed', gauge: G.done5, go: 'epic-shipped' }]), tone: 'live',
    record: () => O.designPage(base({ pills: [['1 of 4 released', 'ok'], ['2 building', 'live']], stageWords: D.words('Build', '1 released · 2 building · 1 waits'), now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.', contracts: D.list(S.running), contractsNote: '4 accepted · 1 released · 2 building' })),
  }));
  after('design-epics-released', 'The whole design released', 'Every stage of the track is done, and the page’s one sentence says what shipped. The design stays as the record of how the four contracts came to be: its questions, its ledger, its log.', () => ({
    convo: builtConvo([{ ...E.feedReleased }, { slug: 'office-alerts', state: 'released v0.48.0', gauge: S.released.office.gauge, go: 'epic-shipped' }, { slug: 'pilot-push', state: 'released v0.48.1', gauge: S.released.pilots.gauge, go: 'epic-shipped' }, { slug: 'alert-history', state: 'released v0.49.0', gauge: S.released.history.gauge, go: 'epic-shipped' }], ['ok', 'ok', 'ok', 'ok'], [{ k: 'epicevent', v: 'release', text: 'Released v0.49.0. Every contract of tide-alerts has shipped.', slug: 'alert-history', gauge: S.released.history.gauge, go: 'epic-shipped' }]), tone: '',
    record: () => O.designPage(base({ stage: 'done', tone: 'ok', pills: [['released · 4 of 4', 'ok']], stageWords: { ...D.WORDS, Build: '4 of 4 released' }, now: 'Every contract of this design has released: v0.47.0, v0.48.0, v0.48.1 and v0.49.0.', contracts: D.list(S.released), contractsNote: '4 released' })),
  }));
  const gapRow = () => { const list = D.list(S.gaps); list[3].detail = `<div class="hintrow">${O.inote('pilot-push ended with gaps, so it will not release, and alert-history starts after it.')}${O.btn('Start it without pilot-push…', { icon: 'play', tip: 'Takes that start-after off. Asks first.' })}${O.btn('Set alert-history aside…', { variant: 'quiet' })}</div>`; return list; };
  after('design-epic-gaps', 'An epic ended with gaps, and one waits on it', 'An epic that ended with gaps will not release, so what starts after it cannot start. That is the one thing here that waits on you, and it is in attention: on the row, on the map’s line, and under Now. The row holds the two ways on. Orrery never starts it by itself.', () => ({
    convo: { ...builtConvo([{ ...E.feedReleased }, { slug: 'office-alerts', state: 'released v0.48.0', gauge: S.released.office.gauge, go: 'epic-shipped' }, { slug: 'pilot-push', state: 'ended with gaps', asks: 'ended with gaps: R9 was not proven', act: 'Read the report', gauge: S.gaps.pilots.gauge, go: 'epic-ended-gaps' }, { slug: 'alert-history', state: 'cannot start', gauge: G.wait, go: 'design-epic-gaps' }], ['ok', 'ok', 'attention', 'attention']),
      work: D.work({ grid: ['ok', 'ok', 'attention', 'attention'], state: 'one ended with gaps', asks: [{ name: 'alert-history', icon: 'warn', slug: 'alert-history', asks: 'cannot start: pilot-push ended with gaps', act: 'Choose', go: 'design-epic-gaps' }], epics: [{ ...E.feedReleased }, { slug: 'office-alerts', state: 'released v0.48.0', gauge: S.released.office.gauge, go: 'epic-shipped' }, { slug: 'pilot-push', state: 'ended with gaps', asks: 'ended with gaps: R9 was not proven', act: 'Read the report', gauge: S.gaps.pilots.gauge, go: 'epic-ended-gaps' }, { slug: 'alert-history', state: 'cannot start', gauge: G.wait, go: 'design-epic-gaps' }] }) }, tone: 'attention',
    record: () => O.designPage(base({ tone: 'attention', pills: [['2 of 4 released', 'ok'], ['pilot-push ended with gaps', 'attention'], ['alert-history cannot start', 'attention']], stageWords: D.words('Build', '2 released · 1 ended with gaps · 1 cannot start'), now: 'pilot-push ended with gaps: R9 was not proven. alert-history starts after it, and cannot start.',
      needs: [{ icon: 'warn', text: '**alert-history** cannot start: start it without pilot-push, or set it aside', act: 'Choose', go: 'design-epic-gaps' }, { icon: 'doc', text: '**pilot-push** ended with gaps: read its report', act: 'Read', go: 'epic-ended-gaps' }], contracts: gapRow(), contractsNote: '2 released · 1 ended with gaps · 1 cannot start', scrollTo: '#contracts' })),
  }));

  // ---------- from the conversation's rail ----------

  const needsAsks = [{ name: 'change-feed', icon: 'doc', slug: 'change-feed', asks: 'ready to accept', act: 'Read', go: 'contract-ready' }, { name: 'office-alerts', icon: 'doc', slug: 'office-alerts', asks: '1 decision · 1 added row · read “can’t be undone”', act: 'Read and decide', go: 'contract-proposed' }, { name: 'alert-history', icon: 'doc', slug: 'alert-history', asks: '1 added row: keep or strike A2', act: 'Decide', go: 'contract-addition-whole' }];
  const railConvo = { items: D.talk('closure'), work: D.work({ grid: D.GRID.settling, state: '3 contracts need you', asks: needsAsks }), dock: D.DOCK.done('15:02') };
  after('rail-design', 'The design on its conversation’s rail', 'What the conversation is working on is on its right rail, first: a design’s tile is one dot for each of its contracts, in the contract’s colour, with a question mark while anything in the design waits on you. Its contracts are not tiles of their own; they are in its panel. The band under the title row says what waits on you, in words, one line each, with the way to it.', () => ({
    convo: railConvo, phone: () => D.convo(railConvo),
  }), { differs: ['On touch the rail is the strip under the band; the design’s tile opens the design as the next page.'], narrow: 'Under 1250 the rail is the same; a panel opened from it lies over the conversation.' });
  const epicsWork = D.work({ grid: ['ok', 'live', 'live', 'quiet'], state: '1 released · 2 building', epics: [E.feedReleased, E.officeBuilding, E.pilotsBuilding, E.historyWaiting] });
  after('rail-design-epics', 'The rail after acceptance', 'Each accepted contract’s epic is steered from the conversation that made it, so it joins the rail’s epics as round 6 draws them; four is more than three, so they are one tile of dots. The design’s tile stays, its dots now the epics’ colours: it is the way to the overview. Nothing here waits on you, so the band is quiet.', () => ({
    convo: { ...builtConvo(epicsWork.epics, epicsWork.designs[0].grid), work: epicsWork }, phone: () => D.convo({ ...builtConvo(epicsWork.epics, epicsWork.designs[0].grid), work: epicsWork }),
  }));

  // ---------- from the project's page ----------

  const kid = (c) => ({ name: c.name, state: c.state, words: c.short || undefined, gauge: c.gauge, go: c.go, after: c.after.length ? `after ${c.after.map((a) => a.name).join(', ')}` : '' });
  const cardBefore = () => ({ slug: D.SLUG, tone: 'attention', state: '3 contracts need you', now: 'The steelman is finished. Nothing is built until you accept a contract.', kids: D.list(D.SETTLING).map(kid),
    asks: [{ text: 'change-feed is ready to accept', act: 'Read', go: 'contract-ready' }, { text: 'office-alerts: 1 decision, 1 added row, read “can’t be undone”', act: 'Read and decide', go: 'contract-proposed' }], count: 'started 13:02 · 4 contracts', go: 'design-overview' });
  const cardAfter = () => ({ slug: D.SLUG, tone: 'live', state: '1 released · 2 building', now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.', kids: D.list(S.running).map(kid), asks: [], count: 'started 13:02 · 4 contracts, all accepted', go: 'design-epics-running' });
  const projectDesk = (p) => O.desk({ open: 'project-design', pages: [O.projectPage(p)] });
  after('project-design', 'A design on its project’s page', 'A project’s page lists its conversations, and under each what it holds. A design is one card under the conversation that works it: its state, one sentence, a line for each contract with its state and what it starts after, and what it needs from you with the way to answer. A contract is not also a card of its own.', () => ({
    desk: () => projectDesk(D.project({ design: cardBefore() })), phone: () => O.projectPage(D.project({ design: cardBefore() })),
  }));
  after('project-design-epics', 'A design on its project’s page, after acceptance', 'The same card: each line is now the contract’s epic, with its gauge and what it waits for. An epic that came from a design is drawn in its design’s card, once, and not again as a card of its own.', () => ({
    desk: () => projectDesk(D.project({ design: cardAfter(), state: 'done', l2kind: '', said: 'change-feed released. office-alerts and pilot-push have started.', counts: [['chat', '4 conversations'], ['pools', '6 epics'], ['question', '2 things wait on you', 'is-attention'], ['clock', 'last change 1m ago']] })),
    phone: () => O.projectPage(D.project({ design: cardAfter(), state: 'done', l2kind: '', said: 'change-feed released. office-alerts and pilot-push have started.' })),
  }));

  // ---------- from the inbox ----------

  after('inbox-design', 'A design in the inbox', 'A design hangs under the conversation that works it, as an epic does, led by the design’s mark. Under it, from its own line, hang the contracts that need you; the ones that need nothing are one folded line. The conversation’s row says in a sentence what the design needs.', () => ({
    desk: () => O.desk({ open: D.ROW_ID, pages: [D.convo(railConvo)] }), phone: () => O.inbox(W.inbox({})),
  }), { narrow: 'Under 1250 the inbox is 316 wide; nothing else changes.' });
  const EROW = { design: { count: '4 accepted', words: 'design · 1 released · 2 building', blocker: '', waits: 0, live: true, fold: '',
    kids: [{ id: 'e1', slug: 'office-alerts', count: '1 of 4 proven', words: 'building · 12m · 1 of 6 tasks done', gauge: E.officeBuilding.gauge, steps: [{ label: 'sender', pips: W.PIPS.run3, doing: 'green · gate just check · 1:10' }], go: 'design-epics-running' },
      { id: 'e2', slug: 'pilot-push', count: '0 of 2 proven', words: 'building · 12m · 0 of 4 tasks done', gauge: E.pilotsBuilding.gauge, go: 'design-epics-running' },
      { id: 'e3', slug: 'alert-history', count: '', words: 'waits for office-alerts and pilot-push', gauge: G.wait, go: 'design-epics-running' },
      { id: 'e4', slug: 'change-feed', ended: true, count: '15:58', words: 'released v0.47.0 · all 3 proven', gauge: G.done5, go: 'design-epics-running' }] }, state: 'done', l2kind: '', l2: 'change-feed released. office-alerts and pilot-push have started.', age: '1m' };
  after('inbox-design-epics', 'A design in the inbox, after acceptance', 'Where a contract hung, its epic now hangs: the same place, the same order, a gauge instead of the document’s mark, with its running steps under it as round 6 draws them. An epic that waits its turn is grey and says what it waits for.', () => ({
    desk: () => O.desk({ open: D.ROW_ID, inbox: { designRow: EROW }, pages: [D.convo({ ...builtConvo(epicsWork.epics, epicsWork.designs[0].grid), work: epicsWork })] }), phone: () => O.inbox(W.inbox({ designRow: EROW })),
  }));
})();
