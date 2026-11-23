// Round 8 wireframe: the catalogue. Every component round 8 adds, and every round 6 component it changes, one cell per
// Component/State. A cell's name is the story name the client's own catalogue should use. Components that are a whole
// page (the design's page, a contract's page) are drawn by the scenarios; a sheet is drawn by the scenario that opens it.
(() => {
  'use strict';
  const { esc, each, icon, W } = O;
  const D = W.D;
  const out = [];
  const h2 = (t, note) => out.push(`<h2>${esc(t)}</h2>${note ? `<p class="wf-lede">${note}</p>` : ''}`);
  // comp adds a component: its name, a line on what it is, and its states as [name, html, stage classes].
  const comp = (name, what, cells, o = {}) => out.push(`<section><h3>${esc(name)}<small>${esc(what)}</small></h3><div class="cells" style="--cell:${o.cell || 300}px">`
    + each(cells, ([state, html, stage]) => `<div class="cell"><span class="name"><b>${esc(name)}</b>/${esc(state)}</span><div class="cellbox ${stage || ''}${o.touch ? ' touch' : ''}">${html}</div></div>`) + `</div></section>`);
  const one = (it) => `<div class="flat">${O.items([it])}</div>`;
  const S = D.SETTLED;
  const E = D.EPICS;
  const A = D.AFTER;

  out.push(`<h1>Catalogue, round 8</h1><p class="wf-lede">What the contract stage adds to round 6’s catalogue, and what it changes in it. Everything else is as <a href="../round6/catalog.html">round 6’s catalogue</a> draws it. A component marked “second way” is a control for something that is first done by saying it in the conversation.</p>`);

  // ---------- foundations ----------
  h2('Foundations');
  out.push(`<section><h3>Type<small>two faces: Inter for reading text, Orrery Mono for machine text. Five sizes, as before.</small></h3><div class="specimen">${each([
    ['label', 'mono · 12 / 16 bold caps', '<span class="t-label">Section head · WHAT YOU ASKED FOR</span>'],
    ['small', 'Inter · 13 / 18', '<span class="t-small">A chip, a button, a second line, a reason under a decision.</span>'],
    ['small, machine', 'mono · 13 / 20', '<span class="mono">go test ./alerts -run PortFromTable · tables/publish.go:41</span>'],
    ['body', 'Inter · 15 / 21', '<span class="t-body">Reading text: a reply, your words, a contract’s rows, a question.</span>'],
    ['title', 'Inter · 18 / 24 semibold', '<span class="t-title">The steelman is back, with two decisions for you.</span>'],
    ['display', 'Inter · 28 / 34 semibold', '<span class="t-display">The harbour office hears within a minute.</span>'],
  ], ([k, v, html]) => `<span class="k">${esc(k)}</span><span class="k">${esc(v)}</span>${html}`)}</div></section>`);
  comp('IdChip', 'a row’s id, coloured by kind. Q is new; a finding (D, C) is neutral, since it is not a contract’s row', ['R4', 'F3', 'P1', 'A1', 'Q3', 'D4', 'C1'].map((id) => [id[0], O.idc(id), 'row']), { cell: 120 });
  comp('CareChip', 'a failure’s rating, and a contract’s level of care', [['Limited', O.careChip('limited'), 'row'], ['Serious', O.careChip('serious'), 'row'], ['Severe', O.careChip('severe'), 'row']], { cell: 160 });
  comp('ByMark', 'who made a decision, in the three names the record uses: you, the Director, orreryd. Yours quotes the words it was taken from; the Director’s is in the engine’s colour with its reason', [
    ['You', O.by('you'), 'row'], ['YouWithVerb', O.by('you', { verb: 'Accepted', at: '15:04' }), 'row'], ['YouWithWords', `<div>${O.by('you', { verb: 'Accepted', at: '15:12', reason: 'Accept office-alerts and pilot-push.' })}</div>`],
    ['Director', O.by('director'), 'row'], ['DirectorWithReason', `<div>${O.by('director', { verb: 'Adopted', at: '14:20', reason: 'The evidence is a line of code and the change is one row.' })}</div>`], ['Orreryd', O.by('orrery', { verb: 'Refused' }), 'row'],
  ], { cell: 340 });
  comp('RowFlag', 'what a row may carry beside its words: that the Director is writing it now, and the version that changed it. Nothing else is marked on a line', [
    ['Changed', O.flags({ changed: 2 }), 'row'], ['BeingRevised', O.flags({ pending: 'changing' }), 'row'], ['BeingWritten', O.flags({ pending: 'adding' }), 'row'], ['BeingRemoved', O.flags({ pending: 'removing' }), 'row'],
  ], { cell: 200 });
  comp('LengthMeter', 'a contract’s length above its checks. A warning from 41 lines, a stronger one from 61, never a refusal', [
    ['Ok', O.lengthMeter(31), 'row'], ['Long', O.lengthMeter(46), 'row'], ['VeryLong', O.lengthMeter(84), 'row'], ['Bare', O.lengthMeter(46, { bare: true }), 'row'],
  ], { cell: 340 });
  const rim = (reqs, centre, big) => O.rim({ reqs, centre, big });
  comp('RequirementRim', 'an epic’s mark: one segment for each requirement in the contract’s order, in its state’s colour; the centre says how many are proven, or whose move it is', [
    ['NotStarted', rim(['', '', '', '']), 'row'], ['OneBeingWorked', rim(['flight', '', '', '']), 'row'], ['OneProven', rim(['proven', 'flight', 'flight', '']), 'row'], ['HeldOnYou', rim(['proven', 'held', 'flight', ''], 'ask'), 'row'],
    ['OneFailed', rim(['failed', 'proven']), 'row'], ['Paused', rim(['proven', 'flight', ''], 'pause'), 'row'], ['AllProven', rim(['proven', 'proven', 'proven'], 'done'), 'row'], ['OneRequirement', rim(['flight']), 'row'], ['Nine', rim(['proven', 'proven', 'proven', 'flight', 'flight', 'held', '', '', '']), 'row'],
    ['Large', rim(['proven', 'flight', 'flight', ''], '', true), 'row'], ['LargeAsks', rim(['proven', 'held', 'flight', ''], 'ask', true), 'row'], ['LargeDone', rim(['proven', 'proven', 'proven', 'proven'], 'done', true), 'row'],
  ], { cell: 150 });

  // ---------- a conversation's subject and its activity ----------
  h2('What a conversation works on, and its activity', 'The action bar is gone. What a conversation works on is a link in its title; what runs under it is a line above its composer. Neither takes room when there is nothing to say. The baseline scenarios still draw the old bar; it is no longer a component.');
  const runWork = (over = {}) => D.work({ grid: D.grid(A.running), state: '1 released · 2 building', epics: D.epicsOf(A.running), ...over });
  const MANY = { designs: [{ slug: D.SLUG, grid: D.grid(A.running), asks: [], state: '1 released · 2 building' }, { slug: 'quiet-hours', grid: [], asks: [{ asks: '2 questions open' }], state: 'questions asked' },
    { slug: 'berth-board', grid: ['draft', 'draft', 'draft'], asks: [], live: true, state: 'steelman: discovery running' }, { slug: 'port-names', grid: ['draft'], asks: [], state: 'drafting' }], epics: D.epicsOf(A.running).map((e) => ({ of: D.SLUG, ...e })) };
  // A work link is drawn where it lives: in a conversation's title row, after the title, with the band under the head
  // while its pane is open.
  const wtitle = { dir: 'tidepool', here: D.TITLE, strip: W.strip(W.ctx.low), cmds: O.convoCmds() };
  const head = (w, o = {}) => O.titleRow({ ...wtitle, work: O.workLinks(w, o) }) + O.subject(w, o);
  comp('WorkLink', 'what the conversation is working on, in its title row after the title: a face and a name, a plain link that opens it. No row of its own, no pill, no chevron, no state and no asks: where it stands is read where it opens, and what it asks reaches him in the chat and the inbox. At the desk the link is never lit: once the thing is open it is the card beside the conversation, and the frame says so', [
    ['WorksOnNothing', head({}), 'flush'], ['OneDesign', head(D.work({ grid: D.grid(D.PROPOSED), state: '4 contracts proposed', asks: D.PROP_ASK })), 'flush'],
    ['DesignWithEpics', head(runWork()), 'flush'], ['EpicWithoutADesign', head(W.workRota), 'flush'], ['SeveralDesigns', head(MANY), 'flush'],
    ['WithAGoal', head({ ...runWork(), goal: 'Every port’s tide table change reaches the office within a minute.' }), 'flush'],
  ], { cell: 900 });
  // The phone's title row is another shape, so its cells are drawn as the phone frame draws them.
  const asTouch = (f) => { const was = O.frame; O.frame = 'phone'; try { return f(); } finally { O.frame = was; } };
  comp('WorkLink', 'on touch: after the project, one name and then +N. Lit while its sheet is open, with the band of the bracket under the head', asTouch(() => [['OneDesign', head(runWork()), 'flush'], ['DesignOpen', head(runWork(), { on: D.SLUG }), 'flush'], ['SeveralDesigns', head(MANY), 'flush']]), { cell: 420, touch: true });
  const acts = (w, o) => O.activity(O.activityOf(w), o) || '<p class="inote"><span>nothing is drawn: nothing is running</span></p>';
  const AG = W.agents[0];
  comp('ActivityLines', 'just above the composer: one line for each thing running, saying who it is, what it is doing, and for how long', [
    ['NothingRunning', acts({})], ['OneAgent', acts({ agents: [AG] }), 'flush'], ['OneStep', acts({ steps: D.STEPS.discovery }), 'flush'], ['OneShell', acts({ background: D.SHELLS }), 'flush'],
    ['Several', acts({ steps: D.STEPS.scouts }), 'flush'], ['MoreThanThree', acts({ steps: D.STEPS.scouts, agents: D.AGENTS, background: D.SHELLS }), 'flush'], ['OneOpened', acts({ agents: [AG, W.agents[1]] }, { on: AG.desc }), 'flush'],
  ], { cell: 620 });
  comp('ActivityLines', 'when a thing ends it has no line: it is a line in the conversation where it ended', [
    ['Ended', one({ k: 'task', type: 'agent', agent: 'Explore', desc: 'Find every caller of keeperFor', status: 'done' })], ['Failed', one({ k: 'task', type: 'agent', agent: 'reviewer', desc: 'Review the query change', status: 'failed' })], ['Stopped', one({ k: 'task', type: 'shell', desc: 'pnpm dev --port 5173', status: 'stopped' })],
    ['StepEnded', one({ k: 'stepend', at: '13:06', agent: 'research · publisher hash', end: 'returned', summary: '`tables/publish.go` writes the table, then one content hash per table.', stats: { time: '3m 12s' } })],
    ['StepFailed', one({ k: 'stepend', at: '13:11', agent: 'research · office volume', end: 'failed', summary: 'How many tables change on a normal day?', reason: 'The step ended with no report: the API refused the request.', stats: { time: '0m 40s' } })],
  ], { cell: 560 });
  comp('ActivityLines', 'the same on touch: who, what for, and how long', [['OneAgent', acts({ agents: [AG] }), 'flush'], ['MoreThanThree', acts({ steps: D.STEPS.scouts, agents: D.AGENTS }), 'flush']], { cell: 420, touch: true });
  // The head is drawn in its card, since its first control sits on the card's spine.
  const card = (t) => `<div class="xmid"><section class="page rpage">${O.recordTitle(t)}</section></div>`;
  comp('OpenedHead', 'the head of what was opened. First the way back: Fold back, a handle on the card’s spine, where the neck from its row comes in. Then the mark its row has in the inbox’s tree and the word for its kind, where it is, and its state under them. Nothing in it opens a window, and nothing closes it on the right', [
    ['Design', card({ kind: 'design', face: icon('design'), close: 'subject-design', here: D.SLUG, one: true, state: O.pill('4 contracts proposed', 'attention') }), 'flush'],
    ['Contract', card({ kind: 'contract', face: O.contractMark({ state: 'proposed' }), close: 'subject-design', crumbs: [{ t: D.SLUG, go: 'design-overview' }], here: 'office-alerts', one: true, state: O.pill('proposed · v1 · 6m', 'attention') }), 'flush'],
    ['EpicOfADesign', card({ kind: 'epic', face: O.rim(E.officeBuilding.rim), close: 'subject-open', crumbs: [{ t: D.SLUG, go: 'design-overview' }], here: 'office-alerts', one: true, state: O.pill('building · 16m', 'live') }), 'flush'],
    ['SeveralDesigns', card({ kind: 'designs', face: icon('design'), close: 'subject-many', here: '4 things', one: true }), 'flush'],
    ['SomethingRunning', card({ kind: 'running', face: O.stateGlyph('working'), close: 'activity-one', here: 'Explore · Find every caller of keeperFor', one: true, state: O.pill('running · 2:11', 'live') }), 'flush'],
  ], { cell: 620 });
  const fold = (state) => `<div class="xmid"><section class="page rpage"><header class="titlerow"><div class="line1">${O.btn('Fold back', { class: 'foldback', state, icon: 'foldBack', kbd: ']', go: 'motion-close' })}</div></header></section></div>`;
  comp('FoldBack', 'the one way to put away what was opened: at the card’s left edge, in the colour of the spine and the neck, with an arrow toward the row it goes back into. Its move is drawn in motion-close', [
    ['Rest', fold(''), 'flush'], ['Hover', fold('hover'), 'flush'], ['Focused', fold('focused'), 'flush'], ['Pressed', fold('pressed'), 'flush'],
  ], { cell: 300 });
  // The tab: the conversation whose work is open, in the inbox's tree and on its rail. The frame it joins is a whole
  // desk and is drawn by the scenarios (subject-open, contract-proposed, explore-rail).
  // A piece of the inbox as the desk draws it with something opened: one project, the tab in it, and the strip of the
  // conversation's ground at the inbox's edge that the necks run into.
  const tree = (row, cur, dir = 'tidepool') => `<div class="app" data-inbox="docked" data-side="explore"><nav class="inbox"><div class="inbox-rows">${O.dir({ name: dir, path: '~/code', rows: [row] }, { lit: row.id, open: row.id, cur })}</div></nav></div>`;
  const RUNROW = D.row({ state: 'done', l2kind: '', l2: 'change-feed released. office-alerts and pilot-push have started.', design: { count: '4 accepted', words: 'design · 1 released · 2 building', blocker: '', waits: 0,
    kids: [{ id: 'e1', slug: 'office-alerts', words: 'building · 16m · 1 of 4 proven', rim: E.officeBuilding.rim, steps: [{ label: 'dedupe', pips: W.PIPS.run3, doing: 'implement · gate just check · 1:10' }], go: 'epic-from-design' }, { id: 'e2', slug: 'pilot-push', words: 'building · 16m · 0 of 2 proven', rim: E.pilotsBuilding.rim, go: 'design-epics-running' }] } });
  comp('InboxTab', 'at the desk, the block of the conversation whose work is open, on the bracket’s ground. Two of its rows are necks that run to the inbox’s edge: the conversation’s row, on the page’s ground, into the conversation; and the row of what is open, in the open colour (D14), across the conversation’s strip into its card’s spine', [
    ['DesignOpen', tree(D.row(), 'design-overview'), 'side flush'], ['ContractOpen', tree(D.row(), 'contract-proposed'), 'side flush'], ['EpicOpen', tree(RUNROW, 'e1'), 'side flush'],
    ['RunningThingOpen', tree({ ...W.rows.lamp, running: [{ id: 'run-agent', who: 'Explore', what: 'Find every caller of keeperFor' }] }, 'run-agent', 'lighthouse'), 'side flush'],
    ['DesignStepRunning', tree({ ...D.row({ state: 'working', l2kind: 'live', l2: 'discovery · the four drafts' }), epics: D.row().epics.map((e) => ({ ...e, words: 'design · steelman: discovery running', blocker: '', steps: [{ id: 'run-steelman', who: 'steelman', what: 'discovery · reading the four drafts as one design' }], kids: [] })) }, 'design-overview'), 'side flush'],
    ['ListOfDesignsOpen', tree(D.row(), ''), 'side flush'],
  ], { cell: 360 });
  const railOf = (cur, lit = D.ROW_ID) => `<div class="app" data-inbox="rail" data-side="explore">${O.inboxRail(W.inbox({ open: lit, cur, lit }))}</div>`;
  comp('RailTab', 'the same on the collapsed inbox, and under 1250. A project is a block, a conversation a pill in it, a design a pill in that with the design’s mark at its head, and each contract or epic a mark in a smaller pill inside the design’s (D17); the design’s mark is on that smaller pill’s ground and joined to it, one shape with the design on top (D18). The conversation whose work is open is on the bracket’s ground, and its mark and the open thing’s mark are the necks, the open thing’s in the open colour', [
    ['DesignOpen', railOf('design-overview'), 'side flush tall'], ['ContractOpen', railOf('contract-proposed'), 'side flush tall'], ['EpicOpen', `<div class="app" data-inbox="rail" data-side="explore">${O.inboxRail(W.inbox({ open: D.ROW_ID, cur: 'e1', lit: D.ROW_ID, designRow: D.EROW }))}</div>`, 'side flush tall'], ['NothingOpened', `<div class="app" data-inbox="rail" data-side="rail">${O.inboxRail(W.inbox({ open: D.ROW_ID }))}</div>`, 'side flush tall'],
  ], { cell: 150 });
  comp('DesignsOverview', 'what a conversation with several designs opens from “+N” in its title: each design a block: its face and name a tab, and its epics on the page under the tab, each beginning under the design’s name (D17, D18)', [['Default', `<div class="hl-inpane">${O.holdRows(MANY)}</div>`]], { cell: 520 });
  const headTitle = { dir: 'tidepool', here: D.TITLE, strip: W.strip(W.ctx.low), cmds: O.convoCmds() };
  comp('Head', 'a conversation’s head, whole. Two rows at most, each one idea: where you are, what the conversation is working on, and what you can do here; then the machine. A control is raised and says what it is; information is plain. The phone’s head is drawn by the scenarios: its title row is another shape', [
    ['WorksOnNothing', O.titleRow(headTitle), 'flush'], ['WorksOnADesign', O.titleRow({ ...headTitle, work: O.workLinks(runWork()) }), 'flush'],
    ['ContextHigh', O.titleRow({ ...headTitle, strip: W.strip(W.ctx.high, { hot: true }), work: O.workLinks(runWork()) }), 'flush'], ['AnotherHost', O.titleRow({ ...headTitle, strip: W.strip(W.ctx.low, { other: true, host: 'brine' }) }), 'flush'],
  ], { cell: 900 });
  comp('MachineBand', 'with something opened, the conversation’s head is the title row across the whole top, and the machine’s band heads the chat’s column in one row: its label over the host, and each value over its bar', [
    ['Compact', O.strip({ ...W.strip(W.ctx.low), compact: true }), 'flush'], ['CompactHot', O.strip({ ...W.strip(W.ctx.high, { hot: true }), compact: true }), 'flush'],
  ], { cell: 430 });
  // ---------- the conversation ----------
  h2('In the conversation', 'The conversation is where he reads and decides. These are the lines the design leaves in it.');
  comp('DesignBlock', 'one line in the transcript for each thing the Director did to the design', [
    ['Started', one({ k: 'design', v: 'started', text: 'Started a design from this conversation.', slug: D.SLUG, go: 'design-first-moment' })],
    ['Answered', one({ k: 'design', v: 'recorded', label: 'Answered', text: 'Q1 settled: as guessed.', more: 'you accepted the recommendation', slug: 'Q1', go: 'design-questions-answered' })],
    ['DirectorAnsweredInAThread', one({ k: 'design', v: 'asked', label: 'Question', text: 'Q3 is still open: the Director answered what you asked, in its thread.', slug: 'Q3', go: 'design-questions-answered' })],
    ['Recorded', one({ k: 'design', v: 'recorded', label: 'Recorded', text: 'office-alerts is now v2: R1 says the next two days.', slug: 'office-alerts', go: 'contract-decision-answered' })],
    ['Split', one({ k: 'design', v: 'started', label: 'Design', text: 'Split into four contracts.', more: 'change-feed · office-alerts · pilot-push · alert-history', slug: D.SLUG, go: 'design-split' })],
    ['SteelmanNeedsYou', one({ k: 'design', v: 'steelman', attention: true, label: 'Steelman', text: 'Discovery returned: needs your decision.', more: '6 findings · 2 are choices', slug: D.SLUG, go: 'steelman-returned' })],
    ['SteelmanReady', one({ k: 'design', v: 'steelman', label: 'Steelman', text: 'Closure returned: ready.', slug: D.SLUG, go: 'closure-ready' })],
    ['Proposed', one({ k: 'design', v: 'proposed', text: 'Proposed four contracts, v1 each.', slug: D.SLUG, go: 'design-overview' })],
    ['AcceptedInTheApp', one({ k: 'design', v: 'accepted', text: 'You accepted change-feed v1, in the app.', more: 'its epic started', slug: 'change-feed', go: 'contract-accepted' })],
    ['AcceptedFromYourWords', one({ k: 'design', v: 'accepted', text: 'Accepted office-alerts v2 and pilot-push v1, from your reply.', slug: D.SLUG, go: 'contract-accept-chat' })],
    ['SetAside', one({ k: 'design', v: 'aside', text: 'Set pilot-push aside, from your reply.', slug: 'pilot-push', go: 'contract-set-aside' })],
    ['Delegated', one({ k: 'design', v: 'delegated', label: 'Delegated', text: 'You handed this design’s decisions to the Director.', more: 'in your words, 13:58', slug: D.SLUG, go: 'delegated-told' })],
    ['Refused', one({ k: 'design', v: 'refused', text: 'This conversation cannot change tide-alerts: another conversation works it.', slug: D.SLUG, go: 'design-two-convos' })],
  ], { cell: 560 });
  comp('QuestionsBlock', 'the questions a message of the Director’s asks, each a QuestionThread, in the transcript where they were asked', [
    ['TwoOpen', one(D.qblock(['Q5', 'Q6'], D.qNow('steelman')))], ['OneSettledOneOpen', one(D.qblock(['Q5', 'Q6'], { ...D.qNow('steelman'), Q5: S.Q5() }))], ['BothSettled', one(D.qblock(['Q5', 'Q6'], D.qNow('decided')))],
  ], { cell: 620 });
  comp('EpicEventBlock', 'round 6’s line from an epic, now led by the epic’s rim', [
    ['Created', one({ k: 'epicevent', v: 'created', text: 'Created the epic from the accepted contract.', slug: 'change-feed', rim: { reqs: ['', '', ''] }, go: 'design-epics-waiting' })],
    ['Released', one({ k: 'epicevent', v: 'release', text: 'Released v0.47.0. office-alerts and pilot-push have started.', slug: 'change-feed', rim: E.feedReleased.rim, go: 'design-epics-running' })],
  ], { cell: 560 });
  comp('Dock', 'the conversation’s own reply box when the turn ended on questions that each have a box, and with a row as what the message is about', [
    ['QuestionsHaveTheirOwnBoxes', O.dock(D.DOCK.waiting).replace('class="dock"', 'class="dock flat"')],
    ['AboutARow', O.dock({ state: 'done', what: '· 15:03', name: 'tidepool', about: '<b>office-alerts R4</b> · A failed send is retried three times.', focused: true, draft: 'Three is arbitrary. What does the office’s endpoint do on a retry?' }).replace('class="dock"', 'class="dock flat"')],
  ], { cell: 560 });
  comp('EndedBar', 'where the dock was, when the conversation ended with its design open', [['DesignOpen', O.endedBar({ when: '· 2d ago', text: 'This conversation has ended, and tide-alerts is still open: four contracts are proposed. Continue it in a new conversation, which starts with the design and its log.', acts: O.btn('Continue in a new conversation', { variant: 'primary', icon: 'plus' }) }).replace('class="dock"', 'class="dock flat"')]], { cell: 560 });
  comp('Notice', 'what a design tells you when you are elsewhere; each says where the answer goes', [
    ['DirectorAsks', O.notice({ tone: 'attention', state: 'waiting', dir: 'tidepool', title: 'The Director asks 4 questions about tide-alerts', body: 'Who should hear about a change? · and 3 more, each with a recommendation', when: 'now', act: 'Open the conversation' })],
    ['SteelmanBack', O.notice({ tone: 'attention', icon: 'steel', dir: 'tidepool', title: 'tide-alerts: the steelman is back, with 2 decisions for you', body: 'the Director handled 4 of 6 findings', when: '2m', act: 'Open the conversation' })],
    ['Proposed', O.notice({ tone: 'attention', icon: 'doc', dir: 'tidepool', title: 'tide-alerts: 4 contracts are proposed', body: 'change-feed has nothing left · office-alerts has 1 decision', when: '1m', act: 'Read' })],
    ['Released', O.notice({ tone: 'ok', icon: 'check', dir: 'tidepool', title: 'change-feed released v0.47.0', body: 'tide-alerts · office-alerts and pilot-push have started', when: '15:58', act: 'Open' })],
  ], { cell: 460 });

  // ---------- a design elsewhere ----------
  h2('A design in the inbox and on a project’s page', 'Conversation, design, epic, step: an epic that came from a design is the design’s child.');
  const inboxOf = (row) => O.dir({ name: 'tidepool', path: '~/code', rows: [row] }, {});
  comp('DesignRow', 'a design in the inbox: a block inside the block of the conversation that works it. The design’s mark and name, in bold, are a tab; its contracts, or their epics, are on the page under the tab, which is the tab’s own surface with no edge between them (D18). The design’s state is the page’s first line, each child begins under the first letter of the design’s name, and the children’s names are in regular weight (D17). No line joins a child to its parent', [
    ['EpicsAndTheirSteps', inboxOf(D.row(D.EROW)), 'side'],
    ['JustStarted', inboxOf(D.row({ state: 'working', l2kind: 'live', l2: 'How is a table published, and what identifies one?', design: { count: '', words: 'design · research · 2m', blocker: '', waits: 0, live: true, kids: [] } })), 'side'],
    ['QuestionsAsked', inboxOf(D.row({ l2: 'Four questions, numbered. Answer by number.', design: { count: '', words: 'design · 4 questions asked', blocker: 'asked in the conversation at 13:04', waits: 1, kids: [] } })), 'side'],
    ['SteelmanRunning', inboxOf(D.row({ state: 'working', l2kind: 'live', l2: 'discovery · the four drafts', design: { count: '4 drafts', words: 'design · steelman: discovery running · 3:12', blocker: '', waits: 0, live: true, kids: [] } })), 'side'],
    ['Proposed', inboxOf(D.row()), 'side'],
    ['Epics', inboxOf(D.row({ state: 'done', l2kind: '', l2: 'change-feed released. office-alerts and pilot-push have started.', design: { count: '4 accepted', words: 'design · 1 released · 2 building', blocker: '', waits: 0,
      kids: [{ id: 'e1', slug: 'office-alerts', words: 'building · 16m · 1 of 4 proven', rim: E.officeBuilding.rim, steps: [{ label: 'dedupe', pips: W.PIPS.run3, doing: 'implement · gate just check · 1:10' }], go: 'epic-from-design' }, { id: 'e2', slug: 'pilot-push', words: 'building · 16m · 0 of 2 proven', rim: E.pilotsBuilding.rim, go: 'design-epics-running' },
        { id: 'e3', slug: 'alert-history', words: 'waits for office-alerts and pilot-push', rim: E.historyWaiting.rim, go: 'design-epics-running' }, { id: 'e4', slug: 'change-feed', ended: true, words: 'released v0.47.0 · 3 of 3 proven', rim: E.feedReleased.rim, go: 'design-epics-running' }] } })), 'side'],
  ], { cell: 360 });
  // The whole tree, every level of it: a project, its conversations, and what each owns.
  const TWO = { ...D.row({ state: 'working', l2kind: 'live', l2: 'discovery · berth-board' }), title: 'Director: tidepool’s autumn backlog', running: [{ id: 'run-a', who: 'Explore', what: 'Read how the harbour app registers a device' }],
    epics: [{ ...D.EROW.design, design: true, id: 'design-overview', slug: D.SLUG, go: 'design-overview' }, { design: true, id: 'd-berth', slug: 'berth-board', count: '3 drafts', words: 'design · steelman: discovery running', steps: [{ id: 'run-s', who: 'steelman', what: 'discovery · reading its three drafts' }], kids: [], go: 'steelman-running' },
      { design: true, id: 'd-quiet', slug: 'quiet-hours', words: 'design · questions asked', blocker: '2 questions open', kids: [], go: 'design-questions' }] };
  const TREE = { name: 'tidepool', path: '~/code', rows: [W.rows.beacon, TWO, W.steerers.offlineplan] };
  comp('InboxTree', 'who owns what, by nesting. A project is a card. A conversation is a row; with anything of its own it is a block headed by that row. A design is a block inside it, and the block’s head. A contract or an epic is a row in the well inside its design’s block; an epic with no design is a row of its conversation. A running thing is a small row under what it runs for', [
    ['OneConversationSeveralDesigns', O.dir(TREE, {}), 'side'], ['ConversationWithOneEpic', O.dir({ name: 'lighthouse', path: '~/code', rows: [W.rows.lamp, W.steerers.rotaplan] }, {}), 'side'],
  ], { cell: 360 });
  comp('InboxTree', 'the same tree on the phone', [['OneConversationSeveralDesigns', O.dir(TREE, {}), 'side']], { cell: 420, touch: true });
  const kid = (c) => ({ name: c.name, state: c.state, words: c.short, rim: c.rim, go: c.go, after: c.after.length ? `after ${c.after.map((a) => a.name).join(', ')}` : 'starts first' });
  comp('DesignCard', 'a design on its project’s page, under its conversation: the design’s mark and name a tab at the card’s head, and under the tab its page: what it is doing, then one line per contract, or per epic, each beginning under the design’s name (D18)', [
    ['Researching', O.designCard({ slug: D.SLUG, tone: 'live', state: 'research · 4m', now: 'Three scouts are back, one is still reading.', kids: [], asks: [], count: 'started 13:02', go: 'design-research' })],
    ['Proposed', O.designCard({ slug: D.SLUG, tone: 'attention', state: '4 contracts proposed', now: 'Closure came back ready. Nothing is built until a contract is accepted.', kids: D.list(D.PROPOSED).map(kid), asks: [{ text: 'Each contract has something for you', act: 'Open', go: 'design-overview' }], count: 'started 13:02 · 4 contracts', go: 'design-overview' })],
    ['Building', O.designCard({ slug: D.SLUG, tone: 'live', state: '1 released · 2 building', now: 'change-feed released v0.47.0. office-alerts and pilot-push are building.', kids: D.list(A.running).map(kid), asks: [], count: 'started 13:02 · all accepted', go: 'design-epics-running' })],
  ], { cell: 520 });

  // ---------- the design ----------
  h2('The design', 'The record of what the conversation settled. It is read far more than it is operated.');
  const tr = (at, tone, words) => O.dtrack(at, tone, words);
  comp('DesignTrack', 'six stages; one is now, in the colour of what it is doing', [
    ['Research', tr('Research', 'live', { Research: '3 back · 1 running', Questions: '4 asked in the conversation' })], ['Questions', tr('Questions', 'attention', D.words('Questions', '3 of 4 settled · Q3: you asked back'))], ['Design', tr('Design', 'live', D.words('Design', 'drafting 4 contracts'))],
    ['Steelman', tr('Steelman', 'attention', D.words('Steelman', '6 findings · 2 are yours'))], ['Closure', tr('Closure', 'live', D.words('Closure', 'running · 2:07'))], ['Proposed', tr('Proposed', 'attention', D.words('Proposed', '1 of 4 accepted'))],
    ['Done', tr('done', 'ok', D.words('done', '', { Proposed: '4 of 4 accepted' }))],
  ], { cell: 620 });
  comp('NeedsList', 'what in a design waits on you. Most lines lead to the conversation, since that is where he answers', [['Default', O.needs([{ icon: 'question', ids: ['Q5', 'Q6'], text: 'two choices the steelman raised, asked in the conversation at 14:20', act: 'Answer there', go: 'steelman-returned' }, { icon: 'doc', text: '**change-feed** has nothing left: accept it', act: 'Read', go: 'contract-ready' }])]], { cell: 560 });
  const R = D.research;
  comp('ResearchRow', 'one research step the Director started: its question, then its answer in a line. It has no control', [
    ['Running', O.researchList([R.push])], ['Returned', O.researchList([R.hash])], ['ReturnedOneNotFound', O.researchList([R.office])], ['NotFound', O.researchList([R.shift])], ['Blocked', O.researchList([R.stale])], ['Failed', O.researchList([R.failed])],
    ['StartedAgain', O.researchList([{ name: 'office volume', q: 'How many tables change on a normal day?', state: 'running', clock: '0:05', doing: 'starting', again: true }])],
  ], { cell: 520 });
  comp('ResearchReport', 'a report, opened: the answer, each claim with its file and line or its NOT FOUND, what was not inspected, what it became', [
    ['Found', O.report(R.hash)], ['FoundAndNotFound', O.report(R.office)], ['NotFound', O.report(R.shift)], ['Blocked', O.report(R.stale)], ['Failed', O.report(R.failed)],
  ], { cell: 620 });
  const T = (q, where = 'design') => O.qthread(q, { where });
  const BACK = D.Q3_ASKED_BACK;
  comp('QuestionThread', 'one question with its own small conversation, its own answer box, and Accept, which takes the recommendation. The same block in the transcript and in the design; an answer in either shows in both', [
    ['Open', T(D.Q.Q2)], ['OpenInTheConversation', T(D.Q.Q2, 'convo')], ['OnAContract', T(D.Q.Q3)], ['FromAFinding', T(D.Q.Q5)],
    ['Typing', T({ ...D.Q.Q2, draft: 'Office and the pilots on shift.', focused: true })], ['Sending', T({ ...D.Q.Q2, draft: 'Office and the pilots on shift.', sending: true })],
    ['DirectorIsReading', T({ ...D.Q.Q4, waiting: true, thread: [{ by: 'you', at: '13:21', where: 'the conversation', text: 'However many.' }] })],
    ['YouAskedDirectorAnswered', T(BACK)], ['AnswerAfterAskingBack', T({ ...BACK, draft: 'Two days then.', focused: true })],
    ['NotRecorded', T({ ...D.Q.Q2, draft: 'Office and the pilots on shift.', error: 'Not recorded: the server did not answer. Your words are kept; send again.' })],
    ['SettledByAccept', T(S.Q1())], ['SettledFromYourAnswer', T(S.Q2())], ['SettledFromAReplyInTheConversation', T(D.answered(D.Q.Q2, 'The office and the pilots on shift', 'you', { at: '13:21', how: 'reply', words: '2. Office and the pilots.' }))],
    ['SettledThreadFolded', T(S.Q4())], ['SettledThreadOpen', T({ ...S.Q3(), openThread: true })],
    ['SettledByDirector', T(D.answered(D.Q.Q3, 'The next two days only', 'director', { at: '14:22', reason: 'The office plans two days out, and fewer alerts is the stabler choice.' }))],
  ], { cell: 620 });
  comp('QuestionThread', 'the same on touch', [['Open', T(D.Q.Q3)], ['YouAskedDirectorAnswered', T(BACK)], ['SettledThreadOpen', T({ ...S.Q3(), openThread: true })]], { cell: 420, touch: true });
  comp('ApproachCompare', 'two or three ways to do it, the same facts for each. A record: the choice is made in the conversation', [
    ['Compared', O.approaches({ ...D.approaches, asked: '13:28' })], ['Chosen', O.approaches(D.CHOSEN)], ['ChosenByDirector', O.approaches({ ...D.approaches, chosen: 0, by: 'director', at: '14:01', reason: 'It is the only one that can send a missed change late.' })],
  ], { cell: 760 });
  comp('WhoTag', 'one of the three makers, as a tag of one shape, so a column of them lines up', [['You', O.who('you'), 'row'], ['Director', O.who('director'), 'row'], ['Orreryd', O.who('orrery'), 'row']], { cell: 180 });
  comp('Log', 'the design’s log. Every line has the same columns: when, who, what, and under the what, why', [
    ['Default', O.dlog(D.log('start', 'q124', 'approach', 'split', 'discovery', 'd1236', 'q56'), '4')],
    ['OneLineEach', O.dlog([{ at: '14:20', by: 'director', text: 'Adopted **D1**, **D2** and **D3**; deferred **D6**.', reason: 'Each needs only the text changed, or adds a row nobody asked for.' }, { at: '14:20', by: 'orrery', text: 'The steelman’s discovery returned: needs your decision · 6 findings.' }, { at: '13:19', by: 'you', text: 'Settled **Q1**: as guessed. You accepted the recommendation.' }, { at: '13:21', by: 'you', text: 'Settled **Q4**: let the research decide.', reason: 'However many.' }])],
  ], { cell: 620 });
  comp('Log', 'the same on touch: when and who on one line, then what, then why', [['Default', O.dlog(D.log('split', 'discovery', 'd1236', 'q56'))]], { cell: 420, touch: true });

  // ---------- the steelman ----------
  h2('The steelman', 'Both passes are run by the Director. No component here starts one.');
  comp('Verdict', 'a pass’s verdict, in plain words; the machine’s word is its title', Object.keys(O.VERDICTS).map((v) => [v.split('_').map((w) => w[0] + w.slice(1).toLowerCase()).join(''), O.verdict(v), 'row']), { cell: 240 });
  const B = D.BUDGET;
  comp('SteelmanBudget', 'one discovery, at most one closure: each cell says whether its pass is left, running, used, or will not be used', [
    ['BothLeft', O.budget(B.none)], ['DiscoveryRunning', O.budget(B.running)], ['DiscoveryUsed', O.budget(B.discovered())], ['DiscoveryReadyClosureNotNeeded', O.budget({ discovery: { state: 'used', at: '14:20', verdict: 'READY' }, closure: { state: 'unused', why: 'not used: nothing to check' } })],
    ['DiscoveryFailed', O.budget({ discovery: { state: 'failed', at: '14:09' }, closure: { state: 'left' } })], ['DiscoveryBlocked', O.budget({ discovery: { state: 'blocked', at: '14:11' }, closure: { state: 'left' } })],
    ['ClosureRunning', O.budget(B.closing)], ['ClosureReady', O.budget(B.closed('READY'))], ['ClosureStillOpen', O.budget(B.closed('STILL_OPEN'))], ['ClosureConcern', O.budget(B.closed('CHANGE_INDUCED_CONCERN'))],
    ['ClosureBlocked', O.budget({ discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'blocked', at: '14:58' } })], ['ClosureSkipped', O.budget(B.skipped)],
  ], { cell: 460 });
  const F = D.findings();
  const f = (i, over = {}, o = {}) => O.finding({ ...F[i], ...over }, o);
  comp('Finding', 'one numbered finding and its one disposition, with who gave it', [
    ['AdoptedByDirector', f(0, D.DISPOSED.D1)], ['AdoptedOpened', f(0, D.DISPOSED.D1, { fold: false })], ['WaitsOnAQuestion', f(3, { question: 'Q5' })], ['AdoptedByYou', f(3, D.DISPOSED.D4)], ['RejectedByYou', f(4, D.DISPOSED.D5)], ['DeferredByDirector', f(5, D.DISPOSED.D6)],
    ['Frozen', f(0, D.DISPOSED.D1, { frozen: true })], ['ClosureSatisfied', f(0, { ...D.DISPOSED.D1, closure: { state: 'satisfied', text: 'change-feed R2 compares the content hash.' } }, { frozen: true })],
    ['StillOpenRevisedAfter', f(2, { ...D.DISPOSED.D3, closure: { state: 'open', text: 'Its command still runs `./pilotpush`.' }, after: { state: 'revised', by: 'director', words: 'The command now runs `./alerts`. Revised 15:02; the budget is spent.' } }, { frozen: true })],
    ['StillOpenAcceptedRisk', f(1, { ...D.DISPOSED.D2, closure: { state: 'open', text: 'pilot-push’s title does not say “per channel”.' }, after: { state: 'risk', by: 'director', words: 'The requirement is what is tested; the title is not.' } }, { frozen: true })],
    ['SecondWayRejectForm', f(4, { question: 'Q6', form: 'reject', draft: 'They asked for both devices.' })], ['SecondWayDeferForm', f(5, { form: 'defer', draft: 'the history holds a year of rows.' })],
  ], { cell: 620 });
  comp('Ledger', 'every finding with its one disposition and who gave it, counted; frozen from the moment closure starts', [
    ['DirectorSortedTwoWait', O.ledger({ findings: D.disposed(D.DIRECTOR_ONLY) })], ['AllDecided', O.ledger({ findings: D.disposed(D.DISPOSED) })], ['Frozen', O.ledger({ findings: D.closedFindings(), frozen: 'frozen 14:50, when closure started', fold: true })],
  ], { cell: 620 });
  comp('SteelmanSection', 'the design’s Steelman section: the budget, each pass as it runs and as it returned, the ledger', [
    ['NotYet', O.steelman({ budget: B.none })], ['DiscoveryRunning', O.steelman(D.steel.running())], ['DiscoveryFailed', O.steelman({ budget: { discovery: { state: 'failed', at: '14:09' }, closure: { state: 'left' } }, discovery: { state: 'failed', at: '14:09', error: 'it ended with no return (the API refused the request).' } })],
    ['ClosureRunning', O.steelman(D.steel.closing())], ['Finished', O.steelman(D.steel.done())],
  ], { cell: 620 });

  // ---------- the contracts of a design ----------
  h2('The contracts of a design', 'The Director sets the division and the order, and says so in the conversation. Nothing here changes either.');
  comp('StartOrder', 'desk only: every contract a node in its state’s colour, a line from each to what starts after it. Read, never edited', [
    ['Drafts', O.orderMap(D.list(D.DRAFTS))], ['Proposed', O.orderMap(D.list(D.PROPOSED))], ['OneBuilding', O.orderMap(D.list(A.waiting))], ['NextStarted', O.orderMap(D.list(A.running))], ['Released', O.orderMap(D.list(A.released))],
    ['BrokenByGaps', O.orderMap(D.list(A.gaps))], ['BrokenBySetAside', O.orderMap(D.list({ feed: A.waiting.feed, office: A.waiting.office, pilots: { state: 'aside', version: 1 }, history: { state: 'proposed', version: 1 } }))],
  ], { cell: 660 });
  const rows = (states) => O.contractRows(D.list(states));
  comp('ContractRow', 'a contract in its design: before acceptance its document, after it its epic, with the epic hanging under it', [
    ['Drafting', rows({ feed: { state: 'drafting' } })], ['Proposed', rows({ office: D.PROPOSED.office })], ['Ready', rows({ feed: D.PROPOSED.feed })], ['Revising', rows({ pilots: { state: 'revising', version: 1 } })],
    ['Refused', rows({ office: { state: 'refused', blocker: 'R4 names no evidence' } })], ['Long', rows({ office: { state: 'proposed', version: 1, lines: 46 } })],
    ['EpicWaitsItsTurn', rows({ feed: A.waiting.feed, office: A.waiting.office })], ['EpicBuilding', rows({ feed: A.running.feed, office: A.running.office })], ['EpicReleased', rows({ feed: A.released.feed })],
    ['EpicEndedWithGaps', rows({ pilots: A.gaps.pilots })], ['EpicCannotStart', rows({ pilots: A.gaps.pilots, history: A.gaps.history })], ['SetAside', rows({ history: { state: 'aside', version: 1 } })],
  ], { cell: 760 });

  // ---------- a contract ----------
  h2('A contract');
  const band = D.band(D.PROPOSED, 'proposed · 0 of 4 accepted', 'each contract has something for you');
  comp('ContractBand', 'the band at a contract’s top: its design, and the design’s contracts as chips, this one marked; after acceptance each chip leads with its epic’s rim', [['Proposed', O.contractBand(band, 'office-alerts'), 'flush'], ['AfterAcceptance', O.contractBand(D.band(A.running, '1 released · 2 building · 1 waits', ''), 'office-alerts'), 'flush']], { cell: 760 });
  const office = D.office;
  comp('DecisionLine', 'what is approved, the level of care and the row that set it, the decisions open, the length, and the contract’s record', [
    ['Draft', O.dline(D.contract('office', { state: 'drafting', lines: 0, after: [], record: 'being drafted since 13:33 · not proposed yet' }))], ['Proposed', O.dline(office())], ['Long', O.dline(office({ lines: 47, lengthNote: '47 lines above the checks. Long contracts get scanned. To have it split, say so in the conversation.' }))],
    ['VersionsOpen', O.dline(D.office2(), { versions: true })], ['AcceptedInTheApp', O.dline(D.contract('feed', { state: 'accepted', version: 1, open: 0, record: 'v1 · accepted 15:04', acceptedBy: 'you', acceptedAt: '15:04', epic: 'building · 0 of 3 proven', versions: D.VERS1() }))],
    ['AcceptedFromYourWords', O.dline(D.office2({ state: 'accepted', record: 'v2 · accepted 15:12', acceptedBy: 'you', acceptedAt: '15:12 · in the conversation', acceptedWords: 'Accept office-alerts and pilot-push.', epic: 'waits for change-feed to release' }))],
    ['AcceptedForYou', O.dline(office({ state: 'accepted', open: 0, record: 'v1 · accepted 15:08', acceptedBy: 'director', acceptedAt: '15:08', acceptedWords: 'for you, under your words of 13:58: “Accept the contracts and start the epics.”', epic: 'building · 1 of 4 proven' }))],
    ['SetAside', O.dline(D.contract('history', { state: 'aside', version: 1, open: 0, record: 'v1 · set aside 15:10', asideBy: 'you', asideAt: '15:10', asideWords: 'Not now. The office can ask us.', versions: D.VERS1() }))],
  ], { cell: 700 });
  comp('VersionList', 'a contract’s versions: when, who, what changed, and which steelman pass read it', [['Default', O.versionList(D.VERS2())]], { cell: 760 });
  comp('ContractWork', 'the work, from the contract’s side: the epic, then each requirement with how the work on it stands', [
    ['Building', O.contractWork(D.workOffice())],
    ['HeldOnYou', O.contractWork(D.workOffice({ rim: { reqs: ['proven', 'held', 'flight', ''], centre: 'ask' }, state: 'building · held on a question', tone: 'attention', sentence: 'One requirement is proven, one is held on a question the Director could not settle, one is being worked on.', rows: D.workOffice().rows.map((r) => (r.id === 'R2' ? { ...r, state: 'held', note: 'dedupe asks: is a retry the office did receive a repeat? Asked in the conversation.' } : r)) }))],
    ['OneFailed', O.contractWork(D.workOffice({ rim: { reqs: ['proven', 'proven', 'failed', 'proven'] }, state: 'ended with gaps', tone: 'attention', sentence: 'Three requirements are proven. One failed and the epic ended without it.', rows: D.workOffice().rows.map((r) => (r.id === 'R3' ? { ...r, state: 'failed', green: 'fails', red: 'holds', note: 'The port is still read from the request on one path.', tasks: [{ name: 'port-from-table', place: 'green', tone: 'bad', words: 'green · fails' }] } : { ...r, state: 'proven', red: 'holds', green: 'passes', note: '', tasks: r.tasks.map((t) => ({ ...t, place: 'integrated', tone: 'ok', words: '' })) })) }))],
    ['Released', O.contractWork(D.workOffice({ rim: E.officeReleased.rim, state: 'released v0.48.0', tone: 'ok', sentence: 'All four requirements are proven, and the epic released.', rows: D.workOffice().rows.map((r) => ({ ...r, state: 'proven', red: 'holds', green: 'passes', note: '', tasks: r.tasks.map((t) => ({ ...t, place: 'integrated', tone: 'ok', words: '' })) })) }))],
  ], { cell: 820 });
  const NAMES = O.CONTRACT_SECTIONS;
  // sect gives one section of a contract's body: from its opening to where the next of the ten sections opens.
  const sect = (c, o, name) => {
    const html = O.contractBody(c, o);
    const at = html.indexOf(`<section aria-label="${name}">`);
    const next = NAMES.map((n) => html.indexOf(`<section aria-label="${n}">`, at + 1)).filter((i) => i > at);
    return html.slice(at, next.length ? Math.min(...next) : html.length);
  };
  comp('ContractSection', 'a section of the document, drawn from the contract’s rows', [
    ['Failures', sect(office(), {}, NAMES[1])], ['FailuresRatedByYou', sect(office({}, { F2: { ratedBy: { who: 'you', at: '13:21', words: '1. Agreed. A wrong port is as bad as it gets.' } } }), {}, NAMES[1])], ['FailuresBeingWritten', sect(D.contract('office', { state: 'drafting', writing: NAMES[1] }, { F3: { pending: 'adding' } }), {}, NAMES[1])],
    ['AdditionUndecided', sect(office(), {}, NAMES[2])], ['AdditionKeptInYourWords', sect(office({}, { A1: D.KEPT }), {}, NAMES[2])], ['AdditionStruck', sect(office({}, { A1: { state: 'struck', by: 'you', at: '15:09', reason: 'Strike the retry.', struckNote: 'R4 exists only for this row. The Director is removing it, as v3.' } }), {}, NAMES[2])],
    ['AdditionKeptByDirector', sect(office({ state: 'accepted' }, { A1: { state: 'kept', by: 'director', at: '14:58', reason: 'A dropped send would lose an alert, and it costs one file.' } }), {}, NAMES[2])], ['AdditionsNone', sect(D.contract('feed', { state: 'proposed' }), {}, NAMES[2])],
    ['RequirementsChanged', sect(D.office2(), {}, NAMES[3])], ['RequirementRefused', sect(office({ refusals: [{ row: 'R4', why: 'it names no evidence. Every requirement names the test that proves it.' }] }, { R4: { test: '' } }), {}, NAMES[3])],
    ['RequirementBeingRemoved', sect(office({ state: 'revising' }, { R4: { pending: 'removing' } }), {}, NAMES[3])], ['RequirementTalkLit', sect(office(), { say: 'R4' }, NAMES[3])],
    ['AssumptionsNotFound', sect(D.contract('pilots', { state: 'proposed' }), {}, NAMES[4])],
    ['StepsUnread', sect(office(), { unread: true }, NAMES[7])], ['StepsRead', sect(office(), { unread: false }, NAMES[7])], ['StepsAccepted', sect(office({ state: 'accepted' }), {}, NAMES[7])],
    ['DecisionOpen', sect(office(), {}, NAMES[8])], ['DecisionSettledInYourWords', sect(D.office2(), {}, NAMES[8])],
    ['DecisionSettledByDirector', sect(office({ state: 'accepted', questions: [D.answered(D.Q.Q3, 'The next two days only', 'director', { at: '14:22', reason: 'The office plans two days out, and fewer alerts is the stabler choice.' })] }), {}, NAMES[8])], ['DecisionsNone', sect(office({ questions: [] }), {}, NAMES[8])],
    ['ChecksRefused', sect(office({ refusals: [{ section: 'checks', why: 'the gate “check” is not named in `.orrery/project.toml`.' }] }), {}, NAMES[9])],
  ], { cell: 760 });
  comp('AcceptBar', 'the bar at a contract’s foot: what is left and Accept, or what was done and how. Accept is one press', [
    ['Drafting', O.acceptBar({ state: 'drafting' }), 'flush'], ['Closed', O.acceptBar({ state: 'closed', left: D.OFFICE_LEFT }), 'flush'], ['Revising', O.acceptBar({ state: 'revising', version: 1 }), 'flush'], ['Ready', O.acceptBar({ state: 'ready', version: 1 }), 'flush'],
    ['Sending', O.acceptBar({ state: 'sending', version: 1 }), 'flush'], ['Refused', O.acceptBar({ state: 'error', version: 1, error: 'Not accepted: the server did not answer. Nothing changed.' }), 'flush'], ['NewerVersion', O.acceptBar({ state: 'newer', version: 1 }), 'flush'],
    ['AcceptedInTheApp', O.acceptBar({ state: 'accepted', version: 1, by: 'you', at: '15:04', via: 'the app' }), 'flush'], ['AcceptedFromYourWords', O.acceptBar({ state: 'accepted', version: 2, by: 'you', at: '15:12', via: 'the conversation', words: 'Accept office-alerts and pilot-push.' }), 'flush'],
    ['AcceptedForYou', O.acceptBar({ state: 'accepted', version: 1, by: 'director', at: '15:08', words: 'For you, under your words of 13:58.' }), 'flush'],
    ['SetAsideForm', O.acceptBar({ state: 'asideForm', name: 'alert-history', draft: 'Not now. The office can ask us.' }), 'flush'],
    ['SetAside', O.acceptBar({ state: 'aside', at: '15:10', by: 'you', words: 'Not now. The office can ask us.' }), 'flush'], ['ConversationEnded', O.acceptBar({ state: 'noConversation', version: 1 }), 'flush'],
  ], { cell: 760 });

  // ---------- delegated work ----------
  h2('Delegated work', 'His words of delegation, and every decision made under them marked as the Director’s.');
  const WORDS = 'Decide the steelman’s findings the way I would: nobody is ever sent to a wrong port. Accept the contracts and start the epics.';
  comp('DelegatedBanner', 'at the top of a design or a contract whose decisions he handed to the Director', [
    ['JustSaid', O.delegated({ words: WORDS, at: '13:58', did: 'Nothing is decided under it yet. The steelman’s discovery is running.' })],
    ['After', O.delegated({ words: WORDS, at: '13:58', did: 'Under it the Director settled three questions, decided two findings that were choices, kept one added row and accepted three contracts. It held alert-history for you.', go: 'delegated-read-after' })],
  ], { cell: 620 });
  comp('DecidedList', 'every decision the Director made for him, by kind, with what it chose and its reason', [['Default', O.decided([
    { kind: 'Questions it settled', id: 'Q3', what: 'Every change, or only the next two days?', choice: 'The next two days only', reason: 'The office plans two days out.', c: 'office-alerts' },
    { kind: 'Findings it decided', id: 'D5', what: 'A pilot with two devices gets the change twice.', choice: 'Adopted', reason: 'You said nothing wakes a pilot who is off shift.', c: 'pilot-push', go: 'delegated-ledger' },
    { kind: 'Added rows it kept or struck', id: 'A1', what: 'Retry a failed send three times.', choice: 'Kept', reason: 'A dropped send would lose an alert.', c: 'office-alerts' },
    { kind: 'Contracts it accepted or set aside', what: 'office-alerts v1', choice: 'Accepted 15:08', reason: 'Closure was ready and nothing was left.' },
  ])]], { cell: 900 });

  // ---------- proposals ----------
  h2('Proposals, not his process', 'Drawn only by the two proposal scenarios. Neither is a default.');
  const ASK = { state: 'asking', ask: true, name: 'change-feed', version: 1, next: 'Its epic starts at once: nothing waits ahead of it.', record: 'accepted change-feed v1 · by you · in the app' };
  comp('AcceptConfirm', 'proposal P1: Accept asks first', [['Asking', O.acceptBar(ASK), 'flush']], { cell: 760 });
  comp('Digest', 'proposal P2: a contract’s digest, built from its rows', [['Default', O.digest({ reqs: D.BASE.office.reqs, steps: D.BASE.office.steps, left: ['1 decision (Q3)', '1 added row (A1)'] })]], { cell: 620 });

  document.querySelector('[data-catalog]').innerHTML = out.join('');
})();
