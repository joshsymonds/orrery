// Round 8 wireframe: what a conversation holds, four ways. The baseline is the action bar as round 8 draws it. A, B
// and C are alternatives to it, each its own group, each drawn for the same three conversations: one that holds a
// single running sub-agent, one that holds a design with three epics, and a busy one; and once with a pane open, so
// each can be judged on whether the pane belongs to what opened it. Nothing here replaces the bar.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const E = D.EPICS;
  const FB = 'owner’s feedback [C L2290 d4bc3c81]';

  // ---------- the three conversations ----------

  const tideTitle = () => ({ dir: 'tidepool', here: D.TITLE, strip: W.strip(W.ctx.low), cmds: O.convoCmds() });
  const HELD = { reqs: ['proven', 'held', 'flight', ''], centre: 'ask' };
  const FX = {
    // A working session in lighthouse whose turn waits on one sub-agent, and nothing else.
    agent: () => ({ open: 'convo-working', title: { ...W.lampTitle, cmds: O.convoCmds() }, items: W.lamp, dock: { ...W.lampDock, tool: 'Agent', what: 'Find every caller of keeperFor', clock: '2:11' },
      work: { agents: [W.agents[0]] } }),
    // tide-alerts with three contracts accepted: one released, two building.
    three: () => ({ open: D.ROW_ID, title: tideTitle(), dock: D.DOCK.done('15:58'),
      items: [{ k: 'epicevent', v: 'release', text: 'Released v0.47.0. office-alerts and pilot-push have started.', slug: 'change-feed', rim: E.feedReleased.rim, go: 'design-epics-running' }, { k: 'reply', at: '15:58', md: ['change-feed released as v0.47.0, all three requirements proven. office-alerts and pilot-push started by themselves.'] }],
      work: D.work({ grid: ['ok', 'live', 'live'], state: '1 released · 2 building', epics: [E.feedReleased, E.officeBuilding, E.pilotsBuilding] }) }),
    // The same conversation on a busy afternoon: four epics, one of them asking, a second design being drafted, two
    // sub-agents and two things left running.
    busy: () => ({ open: D.ROW_ID, title: tideTitle(), dock: D.DOCK.working('Agent', 'Read how the harbour app registers a device', '0:31'),
      items: [{ k: 'epicevent', v: 'question', text: 'dedupe asks: is a retry the office did receive a repeat?', slug: 'office-alerts', rim: HELD, go: 'contract-work' }, { k: 'reply', at: '16:20', md: ['office-alerts has a question I cannot settle from the contract: whether a retry the office did receive counts as a repeat. It is yours. Meanwhile I am drafting port-names, and two scouts are reading how the harbour app registers a device.'] }],
      work: { designs: [{ slug: D.SLUG, cap: 'tide', grid: ['ok', 'attention', 'live', 'quiet'], asks: [{ asks: 'office-alerts asks you a question' }], state: '1 released · 2 building · 1 waits', go: 'design-epics-running' },
        { slug: 'port-names', cap: 'port', grid: ['draft'], asks: [], live: true, state: 'drafting 1 contract', go: 'design-drafting' }],
      epics: [E.feedReleased, { ...E.officeBuilding, rim: HELD, state: 'building · held on a question', asks: 'asks: is a retry the office did receive a repeat?', go: 'contract-work' }, E.pilotsBuilding, E.historyWaiting].map((e) => ({ of: D.SLUG, ...e })),
      agents: D.AGENTS, background: [D.SHELLS[0], { desc: 'go test ./alerts -count=20', activity: 'run 14 of 20', clock: '3:05' }] } }),
  };
  const NOTE = { agent: 'holds one running sub-agent and nothing else', three: 'holds a design with three epics: one released, two building', busy: 'holds two designs, four epics with one asking, two sub-agents and two things left running' };
  const TITLE = { agent: 'one running sub-agent', three: 'a design with three epics', busy: 'a busy conversation' };
  const epic = (o = {}) => O.epicPage(D.epicOffice({ up: D.SLUG, design: 'tide-alerts · contract 2 of 3 · started after change-feed released' }), { record: true, ...o });

  // ---------- baseline: the action bar ----------

  const base = D.reg('What a conversation holds · baseline: the action bar and its pane');
  ['agent', 'three', 'busy'].forEach((k) => base(`hold-bar-${k === 'three' ? 'design' : k}`, `The action bar: ${TITLE[k]}`, `round 6 flows.md 2 · ${FB}`,
    `The baseline, for comparison: a conversation that ${NOTE[k]}, on the action bar as round 8 draws it. ${k === 'agent' ? 'This is the case he named: a whole bar for one tile with a number on it, which does not say what the agent is doing.' : k === 'three' ? 'The design’s tile, then “its epics” hanging from it: the pair he found confusing.' : 'Each design is followed by its own epics; four epics fold to one tile of dots.'}`, () => {
      const f = FX[k]();
      const convo = () => O.convoPage({ title: f.title, work: f.work, items: f.items, dock: f.dock });
      return { desk: () => O.desk({ inboxState: 'rail', open: f.open, pages: [convo()] }), phone: () => convo() };
    }, { narrow: 'Under 1250 the action bar is unchanged.', differs: ['On touch the action bar is the row of tabs under the title.'] }));

  // ---------- A: the column ----------

  const A = D.reg('What a conversation holds · alternative A: a column in words');
  const aDesk = (f, on, pane) => O.app({ inboxState: 'rail', inbox: W.inbox({ open: f.open }), side: pane ? 'panel' : 'rail', holds: 'list',
    pages: [O.convoPage({ title: f.title, work: null, items: f.items, dock: f.dock }), pane ? O.sidePanel({ label: 'epic', page: pane }) : '', O.holdList(f.work, on)] });
  const aPhone = (f) => O.convoPage({ title: f.title, work: null, band: O.holdFold(f.work, { open: true }), items: f.items, dock: f.dock });
  ['agent', 'three', 'busy'].forEach((k) => A(`hold-list-${k === 'three' ? 'design' : k}`, `A, the column: ${TITLE[k]}`, `${FB} · alternative A`,
    `A conversation that ${NOTE[k]}. The right side is a narrow column of words, the same tree the inbox draws: a design, its epics under it from a line, then sub-agents and what was left running, each with what it is doing. ${k === 'agent' ? 'One agent is one row that says what it is for and what it is reading. A conversation that holds nothing has no column.' : k === 'three' ? 'Parent and child are read as in the inbox, with no label to decode.' : 'A long list scrolls; what asks is in attention with its question in words.'}`, () => {
      const f = FX[k]();
      return { desk: () => aDesk(f), phone: () => aPhone(f) };
    }, { narrow: 'Under 1250 the column stays; it is 264 of the window’s 1000.', differs: ['On touch the column is one line under the title that says what is held, and unfolds to the same tree.'] }));
  A('hold-list-open', 'A, the column: an epic open under its design', `${FB} · alternative A · correction 3 [C L2230 63c9ab18]`,
    'office-alerts is opened from its row. The row is lit: it takes the pane’s ground and breaks the column’s edge, so row and pane are one shape, as the bar’s tab and pane are. It still sits under tide-alerts in the tree, so the pane’s parent is in view beside it. The cost shows here: three columns, and the conversation is the narrowest.', () => {
      const f = FX.three();
      return { desk: () => aDesk(f, 'office-alerts', epic({ close: 'hold-list-design' })),
        phone: () => { O.barNow = { strip: O.holdFold(f.work, { on: true, onWords: 'tide-alerts › office-alerts', go: 'hold-list-design' }), title: D.TITLE }; return epic(); } };
    }, { narrow: 'Under 1250 the pane lies over the conversation and stays joined to its row; the column is never covered.', differs: ['On touch the fold’s line names the open record and is lit; the record is the page under it.'] });

  // ---------- B: the shelf ----------

  const B = D.reg('What a conversation holds · alternative B: a shelf under the title');
  const bDesk = (f, on, pane) => O.app({ inboxState: 'rail', inbox: W.inbox({ open: f.open }), side: pane ? 'panel' : 'rail', holds: 'shelf',
    pages: [`<div class="hwrap">${O.titleRow(f.title)}${O.shelf(f.work, on)}<div class="hcols">${O.page({ label: 'conversation', body: O.reader(f.items), foot: O.dock(f.dock) })}${pane ? `<aside class="hpane" aria-label="epic">${pane}</aside>` : ''}</div></div>`] });
  const bPhone = (f) => O.convoPage({ title: f.title, work: null, band: O.shelf(f.work), items: f.items, dock: f.dock });
  ['agent', 'three', 'busy'].forEach((k) => B(`hold-shelf-${k === 'three' ? 'design' : k}`, `B, the shelf: ${TITLE[k]}`, `${FB} · alternative B`,
    `A conversation that ${NOTE[k]}. There is no bar. Under the title is one row that says what the conversation holds. ${k === 'agent' ? 'One agent is one chip in words: what it is for, and for how long. A conversation that holds nothing has no row at all, so nothing is ever empty.' : k === 'three' ? 'A design is a capsule: its own chip, then its epics inside the same outline. The link between a design and its epics is containment, with no “its epics” to read.' : 'Two designs are two capsules, each with its own epics. The epic that asks is in attention. When the row is too long it scrolls sideways, which is its cost.'}`, () => {
      const f = FX[k]();
      return { desk: () => bDesk(f), phone: () => bPhone(f) };
    }, { narrow: 'Under 1250 the shelf is the same row; it scrolls sideways sooner.', differs: ['On touch it is the same row under the title, scrolled sideways.'] }));
  B('hold-shelf-open', 'B, the shelf: an epic open under its design', `${FB} · alternative B · correction 3 [C L2230 63c9ab18]`,
    'office-alerts is opened from its chip. The chip is a tab: it takes the pane’s ground and stands on the shelf’s lower edge, directly above the pane it opened, inside its design’s capsule. The conversation keeps its place on the left under the same shelf. It is the phone’s row of tabs, now the same on the desk.', () => {
      const f = FX.three();
      return { desk: () => bDesk(f, 'office-alerts', epic({ close: 'hold-shelf-design' })),
        phone: () => { O.barNow = { strip: O.shelf(f.work, 'office-alerts'), title: D.TITLE }; return epic(); } };
    }, { narrow: 'Under 1250 the pane lies over the conversation under the shelf, still joined to its chip.', differs: ['On touch the lit chip is the tab of the page under it, as round 8’s tabs are.'] });

  // ---------- C: the work pane ----------

  const C = D.reg('What a conversation holds · alternative C: one line and one work pane');
  const cDesk = (f, on, pane) => O.app({ inboxState: 'rail', inbox: W.inbox({ open: f.open }), side: pane ? 'panel' : 'rail', holds: 'pane',
    pages: [O.convoPage({ title: { ...f.title, state: O.holdSum(f.work, on) }, work: null, items: f.items, dock: f.dock }), pane ? O.sidePanel({ label: 'what this conversation holds', page: pane, alone: true }) : ''] });
  const cPhone = (f) => O.convoPage({ title: { ...f.title, state: O.holdSum(f.work) }, work: null, items: f.items, dock: f.dock });
  ['agent', 'three', 'busy'].forEach((k) => C(`hold-pane-${k === 'three' ? 'design' : k}`, `C, the work pane: ${TITLE[k]}`, `${FB} · alternative C`,
    `A conversation that ${NOTE[k]}. Nothing stands beside the conversation. One line in the title row says what it holds, in words${k === 'agent' ? ': the agent, what it is for, and for how long' : k === 'three' ? ': the design with a dot for each epic, and its state' : ', with a question mark when anything asks'}. Pressing it opens one pane on the right that lists everything held; a row drills in. The cost: the epics are not seen until the pane is open.`, () => {
      const f = FX[k]();
      return { desk: () => cDesk(f), phone: () => cPhone(f) };
    }, { narrow: 'Under 1250 the line is the same; its words shorten before its faces do.', differs: ['On touch the line is under the title, and the pane is the next page.'] }));
  C('hold-pane-list', 'C, the work pane: everything it holds', `${FB} · alternative C`,
    'The pane’s first page is the tree in words: the design, its epics under it, the sub-agents and what was left running. It is alternative A’s column, shown only when asked for.', () => {
      const f = FX.busy();
      return { desk: () => cDesk(f, true, O.holdOverview(f.work, { close: 'hold-pane-busy' })),
        phone: () => O.page({ label: 'what this conversation holds', title: O.titleRow({ back: 'hold-pane-busy', dir: 'tidepool', here: 'What this conversation holds', one: true, touchCmds: false }), body: `<div class="spage"><div class="inner"><div class="hl-inpane">${O.holdRows(f.work)}</div></div></div>` }) };
    });
  const CRUMBS = [{ t: 'everything', go: 'hold-pane-list' }, { t: D.SLUG, go: 'hold-pane-list' }];
  C('hold-pane-open', 'C, the work pane: an epic open under its design', `${FB} · alternative C · correction 3 [C L2230 63c9ab18]`,
    'office-alerts, reached by drilling in. The pane’s head begins with “holds” and the way back: everything, then tide-alerts, then this epic, so its parent is named where a tile would have been. The title’s line is lit while the pane is open. There is no tile to join to, so belonging rests on those two things alone.', () => {
      const f = FX.three();
      return { desk: () => cDesk(f, true, epic({ close: 'hold-pane-design', kind: 'holds', face: O.icon('pools'), crumbs: CRUMBS })),
        phone: () => { O.barNow = { strip: O.holdCrumbs([...CRUMBS, { t: 'office-alerts', go: 'hold-pane-open' }]), title: D.TITLE }; return epic(); } };
    }, { narrow: 'Under 1250 the pane lies over the conversation; the title’s line stays above it, lit.', differs: ['On touch the way back is a line of crumbs under the title.'] });
})();
