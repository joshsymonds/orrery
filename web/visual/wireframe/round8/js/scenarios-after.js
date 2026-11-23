// Round 8 wireframe: after acceptance. Each accepted contract is an epic, and the epics are the design's children:
// under its contract on the design's page, in the inbox and on the project's page. In the conversation's head they
// are part of the design's line, and are reached through the design.
// The work is also read from the contract's side: each requirement, and how the work on it stands.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const after = D.reg('After acceptance');
  const A = D.AFTER;
  const E = D.EPICS;

  const LOG = [{ at: '15:14', by: 'you', text: 'Accepted alert-history v1, in the app. Its epic waits for office-alerts and pilot-push.' }, { at: '15:12', by: 'you', text: 'Accepted office-alerts v2 and pilot-push v1, in the conversation. Their epics wait for change-feed.', reason: 'Accept office-alerts and pilot-push.' },
    { at: '15:09', by: 'you', text: 'Kept office-alerts **A1** and alert-history **A1**.', reason: 'Keep the retry. And list the failed sends too.' }, { at: '15:06', by: 'you', text: 'Settled **Q3** from your reply. office-alerts became v2.', reason: 'Two days then.' }, D.LOG.acceptFeed];
  const base = (states, over = {}) => D.design({ stage: 'done', tone: 'live', contractsName: 'Contracts and their epics', contracts: D.list(states), ...D.FULL(), questions: D.QS.all(), log: LOG, logMore: '9', scrollTo: '#contracts', ...over });
  // erow gives the inbox's design row at a moment after acceptance: each contract's epic under the design, for the
  // desk's explore layout (D10). The running moment uses EROW below, which also draws the steps being worked.
  const erow = (states, words, l2) => ({ design: { count: '4 accepted', words, blocker: '', waits: 0, live: true,
    kids: D.list(states).map((c) => ({ id: `epic-${c.name}`, slug: c.name, words: c.short || (O.CSTATE[c.state] || [c.state])[0], rim: c.rim, ended: c.state === 'released', go: c.go })) }, state: 'done', l2kind: '', l2, age: '16m' });
  const builtConvo = (states, part, tail, over = {}) => ({ items: D.talk(part, tail), work: D.work({ grid: D.grid(states), state: over.state || 'all accepted', epics: D.epicsOf(states), asks: over.asks }), here: D.SLUG, dock: D.DOCK.done(over.when || '15:14') });

  after('design-epics-waiting', 'Every contract accepted: its epics under the design', 'PROCESS.md 10 [D2 L5497] · correction 6 [C L2230 63c9ab18]',
    'An accepted contract is an epic at once, and the epic hangs under its contract in the design: the same row, now led by the epic’s mark, with the epic itself on a line under it. An epic whose turn has not come is grey and says what it waits for; that asks nothing of him. The map’s lines are the same order as before acceptance.', () => ({
      convo: builtConvo(A.waiting, 'allAccepted', 4), inboxRow: erow(A.waiting, 'design · 4 accepted · 1 building', 'All four contracts are accepted; change-feed is building.'),
      record: () => O.designPage(base(A.waiting, { pills: [['4 of 4 accepted', 'ok'], ['change-feed is building', 'live']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted' }), now: 'All four contracts are accepted. change-feed is building; the other three start when what they wait for has released.', contractsNote: '4 accepted · 1 building · 3 wait their turn' })),
    }));
  const runConvo = () => builtConvo(A.running, 'released', 3, { state: '1 released · 2 building', when: '15:58' });
  after('design-epics-running', 'One released, two building', 'PROCESS.md 10 · correction 6 [C L2230 63c9ab18]',
    'When an epic releases, the epics that waited only for it start by themselves, and the Director says so. Each contract’s row leads with its epic’s mark: one segment for each requirement, in the contract’s order, green when proven, yellow while worked on, grey when not reached. That is the mark he chose for an epic (orrery-legible-epics/decisions.md:8-9), here read against the contract it came from. The running steps hang under their epic.', () => ({
      convo: runConvo(), inboxRow: EROW,
      record: () => O.designPage(base(A.running, { pills: [['1 of 4 released', 'ok'], ['2 building', 'live']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted' }), now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.', contractsNote: '4 accepted · 1 released · 2 building · 1 waits' })),
    }));
  after('design-epics-released', 'The whole design released', 'PROCESS.md 10',
    'Every row is green and says what shipped. The design stays as the record of how the four contracts came to be: the questions and his words, the ledger, the log.', () => ({
      inboxRow: erow(A.released, 'design · 4 released', 'Every contract of tide-alerts has shipped.'),
      convo: { ...builtConvo(A.released, 'released', 2, { state: '4 released', when: '18:20' }), items: D.talk('released', 1).concat([{ k: 'epicevent', v: 'release', text: 'Released v0.49.0. Every contract of tide-alerts has shipped.', slug: 'alert-history', rim: E.historyReleased.rim, go: 'design-epics-released' }, { k: 'reply', at: '18:20', md: ['alert-history released as v0.49.0. That is all four: v0.47.0, v0.48.0, v0.48.1 and v0.49.0, every requirement proven.'] }]) },
      record: () => O.designPage(base(A.released, { tone: 'ok', pills: [['released · 4 of 4', 'ok']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted · 4 released' }), now: 'Every contract of this design has released: v0.47.0, v0.48.0, v0.48.1 and v0.49.0.', contractsNote: '4 released' })),
    }));
  const GAPQ = { id: 'Q7', n: 1, asked: '17:40', contract: 'alert-history', q: 'pilot-push ended with gaps, so alert-history cannot start. Start it without pilot-push, or hold it?', short: 'alert-history: start without pilot-push, or hold it?',
    opts: [{ name: 'Start it without pilot-push', desc: 'The history then lists the office’s alerts only. It is amended in the contract, as a new version.', rec: true, why: 'the office asked for the history; the pilots did not.' }, { name: 'Hold it', desc: 'It waits until pilot-push is taken up again.' }] };
  after('design-epic-gaps', 'An epic ended with gaps, and one waits on it', 'PROCESS.md 10 [D2 L11246], PROCESS.md 9 [D2 L4569]',
    'He does not expect epics to stop for him: a question goes up the chain, and reaches him only when the Director cannot settle it. This one can only be his: what was accepted has to change. The Director asks it in the conversation with a recommendation, the design shows which epic ended short and which cannot start, in attention, and nothing on the page starts or changes an epic.', () => ({
      inboxRow: erow(A.gaps, 'design · 2 released · 1 ended with gaps', 'pilot-push ended with gaps. alert-history cannot start.'),
      convo: { items: [{ k: 'epicevent', v: 'end', text: 'Ended with gaps: R1 was not proven. The rota service refused test calls.', slug: 'pilot-push', rim: E.pilotsGaps.rim, go: 'design-epic-gaps' },
        { k: 'reply', at: '17:40', md: ['pilot-push ended with gaps. R2 is proven; R1 is not, because the rota service refuses calls from a test account, and neither its orchestrator nor I can get one. Its report says what would be needed.', '**1. alert-history starts after pilot-push, so it cannot start.** I recommend starting it without pilot-push: the history then lists the office’s alerts only, and I amend its contract to say so. Or hold it until pilot-push is taken up again.'] }],
        work: D.work({ grid: D.grid(A.gaps), state: 'pilot-push ended with gaps', asks: [{ name: D.SLUG, icon: 'question', asks: 'alert-history cannot start: start it without pilot-push, or hold it?', act: 'Open', go: 'design-epic-gaps' }], epics: D.epicsOf(A.gaps) }), here: D.SLUG, dock: D.DOCK.waiting },
      record: () => O.designPage(base(A.gaps, { tone: 'attention', pills: [['2 of 4 released', 'ok'], ['pilot-push ended with gaps', 'attention'], ['alert-history cannot start', 'attention']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted' }), now: 'pilot-push ended with gaps: R1 was not proven. alert-history starts after it, and cannot start.',
        needs: [{ icon: 'question', ids: ['Q7'], text: '**alert-history**: start it without pilot-push, or hold it? Asked in the conversation at 17:40', act: 'Answer there', go: 'design-epic-gaps' }], contractsNote: '2 released · 1 ended with gaps · 1 cannot start', questions: [GAPQ, ...D.QS.all()] })),
    }));

  // ---------- the work, from the contract's side ----------

  const band = () => D.band(A.running, '1 released · 2 building · 1 waits', '');
  const workConvo = (here) => ({ ...runConvo(), here });
  const accepted = () => D.office2({ state: 'accepted', pillWords: 'accepted · v2 · its epic is building', record: 'v2 · accepted 15:12', acceptedBy: 'you', acceptedAt: '15:12 · in the conversation', acceptedWords: 'Accept office-alerts and pilot-push.', epic: 'building · 1 of 4 proven', epicGo: 'epic-from-design' }, { A1: D.KEPT });
  after('contract-work', 'The work, read from the contract', 'correction 6 [C L2230 63c9ab18] · PROCESS.md 10 (decisions.md:8-9)',
    'An accepted contract opens on the work it became. Under its record line: the epic, with its mark drawn large, its state in a sentence, and the way into it; then every requirement in the contract’s order with how the work on it stands: proven, being worked, held on him, failed or not reached, the tasks working it with their phases, and its red and green proof. The contract’s own sections follow, frozen. A change after acceptance would be a new version here, not a note elsewhere [A L1859].', () => ({
      convo: workConvo('office-alerts'), on: 'office-alerts', inboxRow: EROW,
      record: () => O.contractPage(accepted(), { design: band(), work: D.workOffice(), bar: { state: 'accepted', version: 2, by: 'you', at: '15:12', via: 'the conversation', words: 'Accept office-alerts and pilot-push.', epicGo: 'epic-from-design' } }),
    }), { differs: ['On touch each requirement is a short block: its text, its state, then its tasks on a line of their own.'] });
  after('epic-from-design', 'An epic that came from a design', 'correction 6 [C L2230 63c9ab18] · round 6 flows.md 4',
    'The epic’s page is round 6’s. Its head now says where it came from: the design’s name leads its own, and its first door is the design, saying which contract of how many it is and what it started after. Its second door is the contract, which opens on the requirement view. It has no place of its own in the conversation’s head: it is reached through its design.', () => ({
      convo: { ...workConvo('office-alerts') }, on: 'office-alerts', label: 'epic', inboxRow: EROW,
      record: () => O.epicPage(D.epicOffice({ up: D.SLUG }), { record: true, close: 'subject-design-epics' }),
    }));

  after('explore-rail', 'The inbox collapsed: the same tree, and the tab, on the rail', 'owner, round 8 review (D10, D12, D13)',
    'Collapsed, the inbox is its rail and keeps the tree’s nesting in small. A project with a conversation that works a design is a block: its tile, then a pill for the conversation, which holds the conversation’s mark and, inside it, a pill for the design with the design’s mark and a mark for each contract’s epic. The conversation whose work is open is on the bracket’s ground, and two marks are necks drawn out to the rail’s edge: the conversation’s, into the conversation’s ground, and the open epic’s, into its card. A mark opens what it stands for.', () => ({
      desk: () => D.explore(runConvo(), O.epicPage(D.epicOffice({ up: D.SLUG }), { record: true, close: 'subject-design-epics' }), { on: 'office-alerts', row: EROW, inbox: 'rail' }),
    }), { phone: null, narrow: 'Under 1250 every opened thing has the inbox as its rail, as here.' });

  const railConvo = D.propConvo();
  const epicsConvo = () => runConvo();

  // ---------- on the project's page ----------

  const kid = (c) => ({ name: c.name, state: c.state, words: c.short || undefined, rim: c.rim, go: c.go, after: c.after.length ? `after ${c.after.map((a) => a.name).join(', ')}` : 'starts first' });
  const cardBefore = () => ({ slug: D.SLUG, tone: 'attention', state: '4 contracts proposed', now: 'Closure came back ready. Nothing is built until a contract is accepted.', kids: D.list(D.PROPOSED).map(kid),
    asks: [{ text: 'Each contract has something for you; change-feed has nothing left but Accept', act: 'Open', go: 'design-overview' }], count: 'started 13:02 · 4 contracts', go: 'design-overview' });
  const cardAfter = () => ({ slug: D.SLUG, tone: 'live', state: '1 released · 2 building', now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.', kids: D.list(A.running).map(kid), asks: [], count: 'started 13:02 · 4 contracts, all accepted', go: 'design-epics-running' });
  const projectDesk = (p) => O.desk({ open: 'project-design', pages: [O.projectPage(p)] });
  after('project-design', 'A design on its project’s page', 'round 6 flows.md 1 (a project’s page) · correction 6 [C L2230 63c9ab18]',
    'A project’s page lists its conversations and, under each, what it holds. A design is one card under the conversation that works it: its state, one sentence, a line for each contract with its state and what it starts after, and what it needs from him. A contract is not also a card of its own.', () => ({
      desk: () => projectDesk(D.project({ design: cardBefore() })), phone: () => O.projectPage(D.project({ design: cardBefore() })),
    }));
  after('project-design-epics', 'A design on its project’s page, after acceptance', 'correction 6 [C L2230 63c9ab18]',
    'The same card: each line is now the contract’s epic, led by its mark. An epic that came from a design is drawn inside its design’s card, once, and never as a card of its own beside it.', () => ({
      desk: () => projectDesk(D.project({ design: cardAfter(), state: 'done', l2kind: '', said: 'change-feed released. office-alerts and pilot-push have started.', counts: [['chat', '4 conversations'], ['pools', '6 epics'], ['question', '2 things wait on you', 'is-attention'], ['clock', 'last change 1m ago']] })),
      phone: () => O.projectPage(D.project({ design: cardAfter(), state: 'done', l2kind: '', said: 'change-feed released. office-alerts and pilot-push have started.' })),
    }));

  // ---------- in the inbox ----------

  after('inbox-design', 'A design in the inbox', 'correction 6 [C L2230 63c9ab18] · PROCESS.md 2 [T L771]',
    'A design is in the inbox from the moment it starts, inside the block of the conversation that works it: so a step of a design that has no accepted contract yet is no longer hidden. The design is a block of its own in there. Its mark and name are a tab, and its contracts are on the page under the tab, the same surface with no edge between, each beginning under the design’s name and each with what it needs from him (D17, D18). No line joins anything: what a thing owns is inside its block (D13).', () => ({
      desk: () => O.desk({ open: D.ROW_ID, pages: [D.convo(railConvo)] }), phone: () => O.inbox(W.inbox({})),
    }), { narrow: 'Under 1250 the inbox is 316 wide; nothing else changes.' });
  const EROW = { design: { count: '4 accepted', words: 'design · 1 released · 2 building', blocker: '', waits: 0, live: true,
    kids: [{ id: 'e1', slug: 'office-alerts', words: 'building · 16m · 1 of 4 proven', rim: E.officeBuilding.rim, steps: [{ label: 'dedupe', pips: W.PIPS.run3, doing: 'implement · gate just check · 1:10' }, { label: 'port-from-table', pips: ['run', '', '', '', ''], doing: 'red · capturing the failing test' }], go: 'epic-from-design' },
      { id: 'e2', slug: 'pilot-push', words: 'building · 16m · 0 of 2 proven', rim: E.pilotsBuilding.rim, go: 'design-epics-running' },
      { id: 'e3', slug: 'alert-history', words: 'waits for office-alerts and pilot-push', rim: E.historyWaiting.rim, go: 'design-epics-running' },
      { id: 'e4', slug: 'change-feed', ended: true, words: 'released v0.47.0 · 3 of 3 proven', rim: E.feedReleased.rim, go: 'design-epics-running' }] }, state: 'done', l2kind: '', l2: 'change-feed released. office-alerts and pilot-push have started.', age: '16m' };
  // The same row serves every scenario that opens something while the epics run.
  D.EROW = EROW;
  after('inbox-design-epics', 'In the inbox, epics are children of their design', 'correction 6 [C L2230 63c9ab18]',
    '“Epics should become children to designs probably in the inbox.” Where a contract was, its epic now is: the same place in the design’s block, the same order, the epic’s mark instead of the document’s, with its running steps under it, a step further in. The tree reads project, conversation, design, epic, step, each inside the one before (D13). An epic that waits its turn is grey and says what it waits for; a released one is quiet at the foot.', () => ({
      desk: () => O.desk({ open: D.ROW_ID, inbox: { designRow: EROW }, pages: [D.convo({ ...epicsConvo(), here: undefined })] }), phone: () => O.inbox(W.inbox({ designRow: EROW })),
    }));
})();
