// Round 8 wireframe: a conversation's subject and its activity. The owner removed the action bar: "a lot of dead space
// for something pretty opaque", and tabs at the top were wrong "because the most important thing about a conversation
// is its director view/chat". So the bar's parts are on the page. What the conversation works on is a link in its
// title. What runs under it is a line above the composer, in words, and takes no room when nothing runs. At the desk,
// whatever is opened is a card set into its conversation, under the head and beside the chat (D12: held).
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const E = D.EPICS;
  const A = D.AFTER;
  const head = D.reg(O.HEAD);
  const CH = 'owner’s decision [C L2379 3bfbe984], [C L2397 860e5c06]';

  // ---------- the subject ----------

  const lamp = (over = {}) => O.convoPage({ title: { ...W.lampTitle, cmds: O.convoCmds() }, items: W.lamp, dock: { ...W.lampDock }, work: {}, ...over });
  head('subject-none', 'A conversation that works on nothing', CH,
    'Most conversations hold no design and no epic. Their page is the title, the machine’s band, the chat and the composer, and nothing else: no rail, no strip, no empty row. The chat is the page.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-working', pages: [lamp()] }), phone: () => lamp(),
    }), { narrow: 'Under 1250 nothing differs.' });

  const propConvo = () => D.propConvo();
  head('subject-design', 'What this conversation is working on, in its title', `${CH} · PROCESS.md 1 [C L580 queued]`,
    'A conversation that works a design names it in its title row, after its own title: the design’s face (a dot for each contract, in the contract’s colour) and its name, a plain link. There is no “Working on” row, no pill and no chevron, so nothing looks like a menu. Where the design stands is read where it opens; what it asks of him reaches him in the chat, where the Director asks, and in the inbox. Pressing the name opens the design: at the desk as a card set into this conversation, under its head and beside its chat (D12); on the phone as a sheet (D9).', () => ({
      convo: propConvo(), phone: () => D.convo(propConvo()),
    }), { narrow: 'Under 1250 the title is the same.', differs: ['On touch the design’s name follows the project, over the title.'] });

  const runWork = (over = {}) => D.work({ grid: D.grid(A.running), state: '1 released · 2 building', epics: D.epicsOf(A.running), ...over });
  const runConvo = (over = {}) => ({ items: D.talk('released', 3), work: runWork(), dock: D.DOCK.done('15:58'), ...over });
  const built = () => D.design({ stage: 'done', tone: 'live', pills: [['1 of 4 released', 'ok'], ['2 building', 'live']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted' }), now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.',
    contractsName: 'Contracts and their epics', contracts: D.list(A.running), contractsNote: '4 accepted · 1 released · 2 building · 1 waits', ...D.FULL(), questions: D.QS.all(), log: D.log('acceptFeed') });
  head('subject-design-epics', 'After acceptance', `${CH} · correction 6 [C L2230 63c9ab18]`,
    'The title is the same once the contracts are epics: the design’s face changes as its contracts become epics, and the name stays one link. Epics are not listed in the head. They are the design’s children and are reached through it, as the inbox’s tree has them.', () => ({
      convo: runConvo(), phone: () => D.convo(runConvo()),
    }));
  // The conversation while its epics run, and its design then: the moves in scenarios-motion.js start and end here.
  D.runConvo = runConvo;
  D.built = built;
  const NARROW = 'Under 1250 the inbox is its rail, and nothing else changes: the tab is the conversation’s pill of marks, and its mark and the open thing’s mark are the necks.';
  const DIFF = ['On touch the thing is a sheet over the chat, on the side’s ground, in the bracket that begins at its name in the title: a band under the head, a spine down the sheet’s left edge, a foot under it (D9).'];
  const TIE = 'The conversation is the ground everything is on: its head runs across the top, its chat down the right, and its ground runs round what was opened, which is a rounded card set into it on the side’s ground. In the inbox the conversation’s block is the tab, on the bracket’s ground, and two of its rows are necks. The conversation’s row runs out of the tab into the conversation’s ground; the row of what is open, in a colour of its own (D14), runs across that ground into the spine of its card.';
  head('subject-open', 'A design, opened', `${CH} · D12 [C L3191 586facda]`,
    `He opens the design, from its row in the inbox or from its name in the conversation’s title. ${TIE} So each row is tied to the thing it stands for without a word: the conversation’s is the conversation’s own ground, and the open thing’s is the colour of its card’s spine. The card’s head begins with Fold back, a handle on that spine which sends the card back into its row (D15), then the mark and the kind its row has.`, () => ({
      convo: runConvo(), inboxRow: D.EROW, record: () => O.designPage(built(), { close: 'subject-design-epics' }),
    }), { narrow: NARROW, differs: DIFF });
  head('subject-contract', 'A contract, reached through its design', `${CH} · correction 6 [C L2230 63c9ab18] · D11`,
    'A contract is a row inside its design’s block in the tree, and opens the same way. Its row is now the neck into the card. The card’s head says contract, then the design’s name, then this contract; going up a level is the design’s name. After acceptance the row is the contract’s epic, and the contract is reached from the epic and from the design.', () => ({
      convo: runConvo(), inboxRow: D.EROW, on: 'office-alerts',
      record: () => O.contractPage(D.office2({ state: 'accepted', pillWords: 'accepted · v2 · its epic is building', record: 'v2 · accepted 15:12', acceptedBy: 'you', acceptedAt: '15:12 · in the conversation', acceptedWords: 'Accept office-alerts and pilot-push.', epic: 'building · 1 of 4 proven' }, { A1: D.KEPT }), { design: D.band(A.running, '1 released · 2 building · 1 waits', ''), work: D.workOffice(), close: 'subject-design-epics', bar: { state: 'accepted', version: 2, by: 'you', at: '15:12', via: 'the conversation', words: 'Accept office-alerts and pilot-push.' } }),
    }), { narrow: NARROW, differs: DIFF });
  head('subject-epic', 'An epic, reached through its design', `${CH} · correction 6 [C L2230 63c9ab18] · D11`,
    'An epic that came from a design’s contract is a row in the well inside the design’s block, under the design’s head, with the workers running on it under it, a step in. Opened, it is the card, its row is the neck, and its head says epic, then the design’s name. The conversation around it is the one that steers it.', () => ({
      convo: runConvo(), on: 'office-alerts', inboxRow: D.EROW,
      record: () => O.epicPage(D.epicOffice({ up: D.SLUG }), { record: true, close: 'subject-open' }),
    }), { narrow: NARROW, differs: DIFF });
  const rota = () => ({ title: { dir: 'lighthouse', here: 'Planned the rota export, and steers its epic', strip: W.strip(W.ctx.mid), cmds: O.convoCmds() }, items: W.rotaplan, dock: { state: 'done', what: '· 14:06', name: 'lighthouse' }, work: W.workRota });
  D.rota = rota;
  head('subject-epic-alone', 'An epic steered without a design', `${CH} · round 6 flows.md 4`,
    'Epics that exist today came from no design. Such an epic is named in the title the same way: its mark and its name, a plain link. It opens as round 6’s epic page: at the desk as the card set into this conversation; the epic’s row, a row of the conversation’s block with its workers under it, is the neck into the card.', () => ({
      desk: () => O.desk({ open: 'convo-epic', cur: 'epic-question', side: 'explore', inbox: { lit: 'convo-epic' },
        pages: [O.held({ record: O.epicPage(W.epic.question, { record: true, close: 'convo-epic', face: O.gauge(W.epics.rota.gauge) }), conversation: O.convoPage({ ...rota(), title: { ...rota().title, strip: { ...rota().title.strip, compact: true } }, noWork: true }) })] }),
      phone: () => O.convoPage({ ...rota(), on: 'rota-export', over: O.epicPage(W.epic.question, { record: true, close: 'convo-epic', face: O.gauge(W.epics.rota.gauge) }) }),
    }), { narrow: NARROW, differs: DIFF });

  // A Director's conversation that steers several designs at once.
  const MANY = () => ({ designs: [
    { slug: D.SLUG, grid: D.grid(A.running), asks: [], state: '1 released · 2 building', go: 'subject-open' },
    { slug: 'quiet-hours', grid: [], asks: [{ asks: '2 questions open' }], state: 'questions asked', go: 'design-questions' },
    { slug: 'berth-board', grid: ['draft', 'draft', 'draft'], asks: [], live: true, state: 'steelman: discovery running', go: 'steelman-running' },
    { slug: 'port-names', grid: ['draft'], asks: [], state: 'drafting', go: 'design-drafting' },
  ], epics: D.epicsOf(A.running).map((e) => ({ of: D.SLUG, ...e })), steps: [{ key: 'steelman', who: 'steelman', what: 'discovery on berth-board · reading its three drafts', clock: '1:20' }], agents: [], background: [] });
  const manyConvo = (over = {}) => ({ title: 'Director: tidepool’s autumn backlog', items: [{ k: 'reply', at: '16:20', md: ['Four designs are open. tide-alerts is building. quiet-hours has two questions for you, each with its own box. berth-board is with the steelman. port-names is being drafted.'] }], work: MANY(), dock: D.DOCK.working('design_steelman', 'discovery · berth-board', '1:20'), ...over });
  head('subject-many', 'A conversation steering several designs', `${CH} · QUESTIONS.md 1`,
    'The Director’s own conversation may work several designs at once. The title then names two of them, each with its face, and “+N” for the rest, which opens the list of all of them. Whether two and a count is enough, or several designs is the normal case for him, is QUESTIONS.md 1.', () => ({
      convo: manyConvo(), phone: () => D.convo(manyConvo()),
    }), { narrow: 'Under 1250 the title is the same: two names, then +2.', differs: ['On touch the title names the first design, then +3.'] });
  // The Director's row in the tree: its four designs, the first with its epics under it.
  const manyRow = (row) => ({ ...row, title: 'Director: tidepool’s autumn backlog', state: 'working', l2kind: 'live', tool: 'design_steelman', l2: 'discovery · berth-board', clock: '1:20',
    epics: [...row.epics, { design: true, id: 'd-quiet', slug: 'quiet-hours', words: 'design · questions asked', blocker: '2 questions open', waits: 1, kids: [], go: 'design-questions' },
      { design: true, id: 'd-berth', slug: 'berth-board', count: '3 drafts', words: 'design · steelman: discovery running', live: true, kids: [], go: 'steelman-running' }, { design: true, id: 'd-port', slug: 'port-names', count: '1 draft', words: 'design · drafting', kids: [], go: 'design-drafting' }] });
  head('subject-many-open', 'All of a conversation’s designs', `${CH} · QUESTIONS.md 1 · correction 6 [C L2230 63c9ab18] · D11`,
    'The list opens from “+N” in the title. It is the card set into the Director’s conversation, like anything opened, and the conversation’s block in the inbox holds the same four designs, each a block of its own. Only the conversation’s row is a neck, because the list is the whole block and not one row of it. A row of the list opens that design in the middle. A starts-after line runs only between contracts of one design, never across two, as he decided.', () => ({
      convo: manyConvo({ allGo: 'subject-many-open' }), on: 'all', inboxRow: D.EROW, rowWith: manyRow,
      record: () => O.designsPage(MANY(), { close: 'subject-many' }),
    }), { narrow: NARROW, differs: DIFF });

  // ---------- the activity ----------

  const AGENT = { ...W.agents[0] };
  const agentWork = { agents: [AGENT] };
  const oneLamp = (over = {}) => O.convoPage({ title: { ...W.lampTitle, cmds: O.convoCmds() }, items: W.lamp, dock: { ...W.lampDock, tool: 'Agent', what: 'Find every caller of keeperFor', clock: '2:11' }, work: agentWork, ...over });
  head('activity-one', 'One thing running: a line above the composer', CH,
    'The case he named: the only thing running is an agent. It is one line just above the composer, in words: who it is, what it is for, what it is reading, and for how long. It takes one line of the chat’s foot and nothing else. When nothing runs there is no line.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-working', pages: [oneLamp()] }), phone: () => oneLamp(),
    }), { narrow: 'Under 1250 the line is the same.', differs: ['On touch the line drops what the agent is reading and keeps who, what for, and how long.'] });
  const busyWork = () => runWork({ steps: D.STEPS.scouts, agents: D.AGENTS, background: [D.SHELLS[0], { desc: 'go test ./alerts -count=20', activity: 'run 14 of 20', clock: '3:05' }] });
  head('activity-several', 'Several things running', CH,
    'Steps of the design, sub-agents and what was left in a shell are lines of the same kind, oldest first. Three are shown; more fold to a count, so the composer never leaves the screen. Each still says what it is doing.', () => ({
      convo: runConvo({ work: busyWork(), dock: D.DOCK.working('Agent', 'Read how the harbour app registers a device', '0:31') }), phone: () => D.convo(runConvo({ work: busyWork(), dock: D.DOCK.working('Agent', 'Read how the harbour app registers a device', '0:31') })),
    }));
  const DETAIL = { kind: 'agent', who: 'Explore', what: 'Find every caller of keeperFor', doing: 'Grep keeperFor\\(', clock: '2:11', brief: 'Find every caller of `keeperFor` in `internal/` and say which of them pass a week and which a day.', under: 'Started by this conversation’s turn at 14:20. The turn waits on it.',
    lines: [{ name: 'Glob', arg: 'internal/**/*.go', note: '212 files' }, { name: 'Grep', arg: 'keeperFor\\(', note: '9 matches' }, { name: 'Read', arg: 'internal/rota/keeper.go', status: 'running', clock: '0:04' }] };
  // The inbox with the lighthouse conversation as the tab, and its one sub-agent as a row under it.
  const lampInbox = () => ({ lit: 'convo-working', dirs: W.dirs({}).map((d) => (d.name !== 'lighthouse' ? d : { ...d, rows: d.rows.map((r) => (r.id === 'convo-working' ? { ...r, running: [{ id: 'run-agent', who: AGENT.agent, what: AGENT.desc }] } : r)) })) });
  head('activity-open', 'Opening a running thing', `${CH} · D11`,
    'A running thing opens as everything else does at the desk: a card set into its conversation. It is a small row in its conversation’s block in the inbox, where he explores the work, and that row is the neck into the card; in the conversation its line above the composer is lit on the bracket’s ground. The middle says what it is for and what it is doing now, as tool lines; its head begins with its glyph and “running”.', () => ({
      desk: () => O.desk({ open: 'convo-working', cur: 'run-agent', side: 'explore', inbox: lampInbox(),
        pages: [O.held({ record: O.activityPage(DETAIL, { close: 'activity-one' }), conversation: oneLamp({ title: { ...W.lampTitle, strip: { ...W.lampTitle.strip, compact: true }, cmds: O.convoCmds() }, on: AGENT.desc, paneKind: 'act', noWork: true }) })] }),
      phone: () => oneLamp({ on: AGENT.desc, paneKind: 'act', over: O.activityPage(DETAIL, { close: 'activity-one' }) }),
    }), { narrow: 'Under 1250 the inbox is its rail; the conversation’s pill is the tab, and the running thing’s mark is the neck.', differs: ['On touch the detail is a sheet over the chat.'] });
  const ended = [...W.lamp.slice(-3), { k: 'task', type: 'agent', agent: 'Explore', desc: 'Find every caller of keeperFor', status: 'done' }, { k: 'reply', at: '14:23', md: ['Nine callers. Seven pass a week; `rota/export.go` and `rota/print.go` pass a day, and those two are where the off-by-one comes from.'] }];
  head('activity-ended', 'When it ends, it is a line in the conversation', `${CH} · round 6 flows.md 2`,
    'An activity line is only for what is running. When the agent ends, its line above the composer goes and the room goes with it; where it ended in the conversation there is an ordinary line that says it finished, as a tool result does, and the reply that used it follows.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-working', pages: [oneLamp({ items: ended, work: {}, dock: { state: 'done', what: '· 14:23', name: 'lighthouse' } })] }),
      phone: () => oneLamp({ items: ended, work: {}, dock: { state: 'done', what: '· 14:23', name: 'lighthouse' } }),
    }));
  const failedItems = [...W.lamp.slice(-2), { k: 'task', type: 'agent', agent: 'reviewer', desc: 'Review the query change', status: 'failed' }, { k: 'reply', at: '14:31', md: ['The reviewer failed before it reported: the API refused the request. I have started it again.'] }];
  head('activity-failed', 'When it fails', `${CH} · round 6 flows.md 2`,
    'A failure is not a line that stays above the composer in red. The failed agent is a line in the conversation where it failed, in red, and what the conversation did about it follows. The one it started again is running, so that one has the line.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-working', pages: [oneLamp({ items: failedItems, work: { agents: [{ ...W.agents[1], clock: '0:06', activity: 'Read query.go' }] }, dock: { ...W.lampDock, tool: 'Agent', what: 'Review the query change', clock: '0:06' } })] }),
      phone: () => oneLamp({ items: failedItems, work: { agents: [{ ...W.agents[1], clock: '0:06', activity: 'Read query.go' }] }, dock: { ...W.lampDock, tool: 'Agent', what: 'Review the query change', clock: '0:06' } }),
    }));

  // ---------- compare: the colour of the bracket ----------

  // The same opened design three times: the default, then two other candidates, each named by its tokens. A candidate
  // is drawn by naming it on the frame (data-bracket), which sets the bracket's variables in css/design.css. Since
  // held was chosen (D12) the bracket's colour at the desk is the tab's ground alone.
  const cmp = D.reg(O.COMPARE);
  const CB = 'owner’s review [C L2488 7487fffb] · QUESTIONS.md 3a';
  [['raised', '', 'the default: surface-raised, with ink-1 and ink-2 on it', 'The bracket is the raised surface, the ground the system gives “the open row”, with the ordinary inks on it. It has no hue: it is lifted from the page and darker than nothing around it, so the tab is a block and not a signal, and the necks carry the link. This is the default in every scenario.'],
    ['tint', 'tint', 'role-focus-fill over surface-page, outlined with role-focus-line', 'The bracket is the system’s tint of the focus colour: the fill at a tenth over the page’s ground, the faintest of the three. It says “your hand is here” in the colour the focus outline has.'],
    ['firm', 'firm', 'surface-pressed, the colour of line-firm, with ink-1 and ink-2 on it', 'The bracket is the pressed surface, which is also the colour of a firm line: the strongest of the three. No hue.']]
    .forEach(([id, name, tokens, note]) => cmp(`compare-bracket-${id}`, `The bracket in ${tokens.split(',')[0].replace('the default: ', '')}`, CB,
      `${note} Tokens: ${tokens}.`, () => ({
        desk: () => D.explore(runConvo(), O.designPage(built(), { close: 'subject-design-epics' }), { row: D.EROW, bracket: name }),
        phone: () => { const html = D.convo({ ...runConvo(), on: D.SLUG, over: O.designPage(built(), { close: 'subject-design-epics' }) }); return name ? html.replace('<section class="', `<section data-bracket="${name}" class="`) : html; },
      }), { narrow: 'Under 1250 the inbox is its rail; the tab is the conversation’s pill, in this colour.', differs: ['On touch the sheet sits in the bracket that begins at the name in the title, in this colour.'] }));

  // ---------- compare: how what was opened joins the inbox and its conversation ----------

  // The one page design-overview, four ways, kept for the record. He chose the last, held, and it is how every scenario
  // is drawn now (D12). Each is the same inbox, the same design and the same conversation.
  const join = D.reg(O.COMPARE_JOIN);
  const JB = 'owner’s review [C L3141 3afdfb8b] · QUESTIONS.md 3';
  const overview = (j) => D.explore(D.propConvo(), O.designPage(D.overview({ contractsAfter: D.ORDER_NOTE })), { join: j });
  join('compare-join-side', 'Side by side, in a frame (D11)', `${JB} · D11`,
    'How it was drawn before he chose. Left to right: the inbox, what was opened, its conversation. The two cards sit in one frame on the bracket’s ground, and the conversation’s tab in the inbox runs into the frame’s left edge. He found the middle not connected enough to the inbox or to the conversation, and the conversation isolated from the inbox: its only tie to the inbox is the frame’s thin band over the middle.', () => ({
      desk: () => overview('side'),
    }), { phone: null, narrow: 'Under 1250 the inbox is its rail and the tab a stack of marks; the two cards stay side by side.' });
  join('compare-join-stacked', 'Stacked: what was opened above, its conversation below', `${JB} · D11a`,
    'A split with a horizontal divider. What was opened is the upper card and its conversation the lower, each the full width of the frame, so both lie against the frame’s left edge where the inbox’s tab runs in: neither is behind the other. The conversation is below because its composer then stays at the foot of the window, where a composer is, and what is read gets the height. In the tab each row still wears its card’s ground. The cost is height: the chat is a few lines, and a long contract is read in a little more than half the window.', () => ({
      desk: () => overview('stacked'),
    }), { phone: null, narrow: 'Under 1250 the inbox is its rail and nothing else changes: both cards are wider, and no taller.' });
  join('compare-join-fused', 'Side by side, fused: one card in two halves, with a neck to its row', `${JB} · D11b`,
    'The same left-to-right order, with two joints made of ground and not of line. The opened thing and its conversation are one rounded card in two halves, the left on the side’s ground and the right on the page’s, with nothing between them. And the row of what is open in the inbox runs across the frame’s spine into the card on the card’s own ground: a neck, so the row and the card are one piece. The conversation’s tie to the inbox is still indirect: it is the other half of the card the neck leads to.', () => ({
      desk: () => overview('fused'),
    }), { phone: null, narrow: 'Under 1250 the inbox is its rail; the open thing’s mark is the neck, a lozenge that runs off the rail into the card.' });
  join('compare-join-held', 'The conversation holds what it opened: chosen, and the default', `${JB} · D11c · D12 [C L3191 586facda]`,
    '“Held is good.” This is how every scenario is drawn now. The conversation is the page that everything is on: its head runs across the top, its chat runs down the right, and its ground runs round the opened thing, which is a card set into it on the side’s ground. So the conversation is still on the right, and it also reaches the inbox. Two necks do the joining. The conversation’s row runs out of the tab into the conversation’s ground; the row of what is open runs across that ground into its card. The conversation’s row is the same surface as the conversation, the open thing’s row is the colour of its card’s spine (D14), and the tree’s order, the conversation and then what it works on, is the order on the page. The bracket’s colour is the tab alone. The cost: the opened thing reads as part of its conversation, not as a page of its own, and it gives the head’s height to the conversation.', () => ({
      desk: () => overview(),
    }), { phone: null, narrow: 'Under 1250 the inbox is its rail; the conversation’s mark and the open thing’s mark are the two necks.' });

  // ---------- baseline: the action bar this replaced ----------

  const base = D.reg(O.BASELINE);
  const BB = 'second revision of round 8 (commit 5e34f5298), kept to compare';
  const oldLamp = () => O.oldConvoPage({ title: { ...W.lampTitle, cmds: O.convoCmds() }, items: W.lamp, dock: { ...W.lampDock, tool: 'Agent', what: 'Find every caller of keeperFor', clock: '2:11' }, work: agentWork });
  base('baseline-bar-agent', 'Baseline, the action bar: one running agent', BB,
    'What was replaced, for comparison: the same conversation as activity-one on the action bar. A full-height rail, or a row of tabs on the phone, for one tile with a 1 on it, which does not say what the agent is for.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-working', pages: [oldLamp()] }), phone: () => oldLamp(),
    }));
  const oldTide = (over = {}) => O.oldConvoPage({ title: { dir: 'tidepool', here: D.TITLE, strip: W.strip(W.ctx.low), cmds: O.convoCmds() }, items: D.talk('released', 3), dock: D.DOCK.done('15:58'), work: runWork(), ...over });
  base('baseline-bar-design', 'Baseline, the action bar: a design and its epics', BB,
    'The same conversation as subject-design-epics. The design’s tile, then “its epics” hanging from it: the pair he found confusing.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, pages: [oldTide()] }), phone: () => oldTide(),
    }));
  base('baseline-bar-open', 'Baseline, the action bar: a pane joined to its tile', BB,
    'The same as subject-open. The lit tile is the pane’s tab at the desk; on the phone the bar is a row of tabs with the conversation first, which he judged wrong because the chat is the most important thing on the page.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, side: 'panel', pages: [oldTide({ on: D.SLUG, panel: O.sidePanel({ label: 'design', page: O.page({ label: 'design', class: 'rpage', title: O.recordTitle({ kind: 'design', face: O.designFace(D.grid(A.running)), here: D.SLUG, one: true, close: 'baseline-bar-design', from: 'right', state: O.designPills(built()) }), body: `<div class="spage"><div class="inner">${O.designBody(built())}</div></div>` }) }) })] }),
      phone: () => O.oldRecordPhone({ work: runWork(), on: D.SLUG, title: D.TITLE, kind: 'design', face: O.designFace(D.grid(A.running)), here: D.SLUG, state: O.designPills(built()), body: O.designBody(built()) }),
    }));
})();
