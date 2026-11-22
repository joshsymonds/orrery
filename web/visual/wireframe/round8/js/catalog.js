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

  out.push(`<h1>Catalogue, round 8</h1><p class="wf-lede">What the contract stage adds to round 6’s catalogue, and what it changes in it. Everything else is as <a href="../round6/catalog.html">round 6’s catalogue</a> draws it.</p>`);

  // ---------- foundations ----------
  h2('Foundations');
  out.push(`<section><h3>Type<small>two faces: Inter for reading text, Orrery Mono for machine text. Five sizes, as before.</small></h3><div class="specimen">${each([
    ['label', 'mono · 12 / 16 bold caps', '<span class="t-label">Section head · READ THESE FIRST</span>'],
    ['small', 'Inter · 13 / 18', '<span class="t-small">A chip, a button, a second line, a reason under a decision.</span>'],
    ['small, machine', 'mono · 13 / 20', '<span class="mono">go test ./alerts -run PortFromTable · tables/publish.go:41</span>'],
    ['body', 'Inter · 15 / 21', '<span class="t-body">Reading text: a reply, your words, a contract’s rows, a question.</span>'],
    ['title', 'Inter · 18 / 24 semibold', '<span class="t-title">The steelman returned: needs your decision.</span>'],
    ['display', 'Inter · 28 / 34 semibold', '<span class="t-display">The harbour office hears within a minute.</span>'],
  ], ([k, v, html]) => `<span class="k">${esc(k)}</span><span class="k">${esc(v)}</span>${html}`)}</div></section>`);
  comp('IdChip', 'a row’s id for life, coloured by kind. Q is new; a finding (D, C) is neutral, since it is not a contract’s row', ['R4', 'F3', 'P3', 'A1', 'Q3', 'D4', 'C1'].map((id) => [id[0], O.idc(id), 'row']), { cell: 120 });
  comp('CareChip', 'a failure’s rating, and a contract’s level of care', [['Limited', O.careChip('limited'), 'row'], ['Serious', O.careChip('serious'), 'row'], ['Severe', O.careChip('severe'), 'row']], { cell: 160 });

  // ---------- marks ----------
  h2('Marks', 'Who decided, and why a row deserves a second look.');
  comp('ByMark', 'who made a decision. Yours is quiet; the conversation’s is in the engine’s colour', [
    ['You', O.by('you'), 'row'], ['YouWithVerb', O.by('you', { verb: 'Accepted', at: '15:12' }), 'row'], ['YouWithWords', `<div>${O.by('you', { verb: 'Rejected', reason: 'Pilots asked for both.' })}</div>`],
    ['Conversation', O.by('convo'), 'row'], ['ConversationWithReason', `<div>${O.by('convo', { verb: 'Kept', reason: 'The goal says the office must be told; 2 of 100 test sends were dropped.' })}</div>`], ['Orrery', O.by('orrery', { verb: 'Removed' }), 'row'],
  ], { cell: 320 });
  comp('RowFlag', 'a mark on a row that says why to look twice. Each is a Chip', [
    ['Changed', O.flags({ changed: 2 }), 'row'], ['FromFinding', O.flags({ from: ['D2'] }), 'row'], ['FromQuestion', O.flags({ from: ['Q3'] }), 'row'], ['RestsOnNotFound', O.flags({ notFound: 'who is on shift' }), 'row'],
    ['Inferred', O.flags({ inferred: true }), 'row'], ['DecidedByConversation', O.flags({ convo: true }), 'row'], ['Moved', O.flags({ moved: 'moved from office-alerts in v3' }), 'row'], ['AlsoIn', O.flags({ also: ['pilot-push'] }), 'row'],
    ['NoPassReadIt', O.flags({ unread: true }), 'row'], ['AcceptedRisk', O.flags({ risk: true }), 'row'], ['BeingRevised', O.flags({ pending: 'changing' }), 'row'], ['BeingAdded', O.flags({ pending: 'adding' }), 'row'],
    ['CannotBeUndone', O.chip('none: cannot be undone', 'bad', 'warn'), 'row'], ['Unseen', '<span class="udot"></span> <span class="t-small ink-2">not looked at</span>', 'row'], ['Seen', '<span class="udot seen"></span> <span class="t-small ink-2">looked at</span>', 'row'],
  ], { cell: 260 });
  comp('LengthMeter', 'a contract’s length above its checks. A warning from 41 lines, a stronger one from 61, never a refusal', [
    ['Ok', O.lengthMeter(31), 'row'], ['Long', O.lengthMeter(46), 'row'], ['VeryLong', O.lengthMeter(84), 'row'], ['Bare', O.lengthMeter(46, { bare: true }), 'row'],
  ], { cell: 260 });

  // ---------- the shell, changed ----------
  h2('Shell: what round 8 changes', 'Round 7’s head and collapsed inbox are drawn in round 6’s components here, and a design joins what a conversation holds.');
  comp('TitleRow', 'round 7 (A4): the project, the title at body size, the context before Find and More, the machine in its own band', [
    ['Conversation', O.titleRow({ dir: 'tidepool', here: D.TITLE, strip: W.strip(W.ctx.low), cmds: O.convoCmds() }), 'flush'],
    ['Design', O.recordTitle({ close: 'rail-design', here: 'tide-alerts', one: true, state: O.pill('3 contracts need you', 'attention') + O.pill('revising pilot-push', 'live'), cmds: O.designCmds({}) }), 'flush'],
    ['Contract', O.recordTitle({ up: 'design-overview', close: 'rail-design', crumbs: [{ t: 'tide-alerts', go: 'design-overview' }], here: 'office-alerts', one: true, state: O.pill('proposed · v2 · 26m', 'attention'), cmds: O.contractCmds({ state: 'proposed' }) }), 'flush'],
  ], { cell: 620 });
  const railOf = (work, on) => `<div class="app" data-inbox="rail" data-side="rail"><span class="grow"></span>${O.workRail(work, on)}</div>`;
  comp('Tile', 'a design’s tile on the right rail: one dot per contract, in the contract’s colour; a question mark while anything in it waits on you', [
    ['DesignNoContracts', railOf(D.work({ live: true })), 'side flush'], ['DesignDrafting', railOf(D.work({ live: true, grid: ['live'] })), 'side flush'],
    ['DesignNeedsYou', railOf(D.work({ grid: D.GRID.settling, asks: [{ asks: 'ready to accept' }] })), 'side flush'], ['DesignLit', railOf(D.work({ grid: D.GRID.settling, asks: [{ asks: 'ready to accept' }] }), D.SLUG), 'side flush'],
    ['DesignBuilding', railOf(D.work({ grid: ['ok', 'live', 'live', 'quiet'] })), 'side flush'], ['DesignReleased', railOf(D.work({ grid: ['ok', 'ok', 'ok', 'ok'] })), 'side flush'],
    ['DesignWithEpics', railOf(D.work({ grid: ['ok', 'live', 'live', 'quiet'], epics: [D.EPICS.feedReleased, D.EPICS.officeBuilding, D.EPICS.pilotsBuilding, D.EPICS.historyWaiting] })), 'side flush'],
    ['DesignOfOne', railOf({ designs: [{ slug: 'port-names', cap: 'port', grid: ['attention'], asks: [{ asks: 'ready to accept' }], go: 'design-of-one' }] }), 'side flush'],
  ], { cell: 150 });
  const needs = [{ name: 'tide-alerts', asks: 'asks: who should hear about a change?', act: 'Answer', go: 'design-questions' }];
  comp('SubjectBand', 'what a design needs from you, in words, one line each, with the way to it', [
    ['DesignAsks', O.subject(D.work({ asks: needs })), 'flush'],
    ['FindingsToDecide', O.subject(D.work({ asks: [{ name: 'tide-alerts', icon: 'steel', asks: '6 findings to decide', act: 'Decide', go: 'steelman-needs-decision' }] })), 'flush'],
    ['ContractReady', O.subject(D.work({ asks: [{ name: 'change-feed', icon: 'doc', slug: 'change-feed', asks: 'ready to accept', act: 'Read', go: 'contract-ready' }] })), 'flush'],
    ['OpenOnRight', O.subject(D.work({ asks: [{ name: 'office-alerts', icon: 'doc', slug: 'office-alerts', asks: '1 decision · 1 added row · read “can’t be undone”', act: 'Read and decide', go: 'contract-proposed' }] }), 'office-alerts'), 'flush'],
    ['CannotStart', O.subject(D.work({ asks: [{ name: 'alert-history', icon: 'warn', slug: 'alert-history', asks: 'cannot start: office-alerts is set aside', act: 'Choose', go: 'successor-set-aside' }] })), 'flush'],
    ['GoalRun', O.subject({ goal: 'goals/tide-alerts.md: tell the office and the pilots on shift when a published table changes', designs: [] }), 'flush'],
  ], { cell: 520 });
  comp('DesignBlock', 'a design’s line in the transcript: where it was started, asked, read by the steelman, proposed, decided', [
    ['Started', one({ k: 'design', v: 'started', text: 'Started a design from what you asked for.', slug: 'tide-alerts', go: 'design-first-moment' })],
    ['Asks', one({ k: 'design', v: 'asks', text: 'Asks you 2 questions.', more: 'Q1 who should hear · Q2 how bad is a wrong port', slug: 'tide-alerts', go: 'design-questions' })],
    ['Proposed', one({ k: 'design', v: 'proposed', text: 'Proposed four contracts, v1 each.', slug: 'tide-alerts', go: 'design-overview' })],
    ['SteelmanNeedsYou', one({ k: 'design', v: 'steelman', attention: true, label: 'Steelman', text: 'Discovery returned: needs your decision.', more: '6 findings · 1 decision', slug: 'tide-alerts', go: 'steelman-needs-decision' })],
    ['SteelmanReady', one({ k: 'design', v: 'steelman', label: 'Steelman', text: 'Closure returned: ready.', slug: 'tide-alerts', go: 'closure-ready' })],
    ['Accepted', one({ k: 'design', v: 'accepted', text: 'You accepted change-feed v2.', more: 'its epic started', slug: 'change-feed', go: 'contract-accepted' })],
    ['SetAside', one({ k: 'design', v: 'aside', text: 'You set alert-history aside.', more: '“Not until the office asks for a history again.”', slug: 'alert-history', go: 'contract-set-aside' })],
    ['Moved', one({ k: 'design', v: 'moved', text: 'Took over tide-alerts from “Tide alerts for the office and the pilots”.', slug: 'tide-alerts', go: 'design-taken-over' })],
    ['Refused', one({ k: 'design', v: 'refused', text: 'This conversation cannot change tide-alerts: another conversation works it.', slug: 'tide-alerts', go: 'design-two-convos' })],
    ['DecidedForYou', one({ k: 'design', v: 'started', label: 'Decided', text: 'Answered Q1 itself: the office and the pilots on shift.', more: 'the goal file names both', slug: 'tide-alerts', go: 'goal-running' })],
  ], { cell: 560 });
  comp('Dock', 'a goal-file run says nobody is asked', [['GoalRun', O.dock({ ...D.DOCK.working('contract_row', 'R4 A changed table alerts the office within a minute.', '0:03'), note: 'Running from a goal file: it will not ask you anything. A message from you is still read.' }).replace('class="dock"', 'class="dock flat"')],
    ['AboutARow', O.dock({ state: 'done', what: '· 15:03', name: 'tidepool', about: `${O.idc('F2')} The office received the same alert many times.`, focused: true, draft: 'Should a retry that the office did receive count as a repeat?' }).replace('class="dock"', 'class="dock flat"')]], { cell: 560 });
  comp('EndedBar', 'where the dock was, when the conversation ended with its design open', [['DesignOpen', O.endedBar({ when: '· 2d ago', text: 'This conversation has ended, and tide-alerts is still open: change-feed is ready to accept, and office-alerts has a decision for you.', acts: O.btn('Continue in a new conversation', { variant: 'primary', icon: 'plus' }) + O.btn('Work it from another…', { variant: 'quiet' }) }).replace('class="dock"', 'class="dock flat"')]], { cell: 620 });
  const N = (x) => O.notice(x);
  comp('Notice', 'what a design tells you when you are elsewhere', [
    ['DesignAsks', N({ tone: 'attention', icon: 'question', dir: 'tidepool', title: 'tide-alerts asks: who should hear about a change?', body: 'Q1 of 2 · it recommends the office and the pilots on shift', when: 'now', act: 'Answer' })],
    ['SteelmanReturned', N({ tone: 'attention', icon: 'steel', dir: 'tidepool', title: 'tide-alerts: the steelman returned', body: 'needs your decision · 6 findings to decide', when: '2m', act: 'Decide' })],
    ['ContractReady', N({ tone: 'attention', icon: 'doc', dir: 'tidepool', title: 'change-feed is ready to accept', body: 'tide-alerts · serious care · nothing left to settle', when: '1m', act: 'Read' })],
    ['ContractWaits', N({ tone: 'attention', icon: 'doc', dir: 'tidepool', title: 'office-alerts waits for you', body: 'severe care · 1 decision · a step that cannot be undone', when: '1m', act: 'Read and decide' })],
    ['CannotStart', N({ tone: 'attention', icon: 'warn', dir: 'tidepool', title: 'alert-history cannot start', body: 'it starts after pilot-push, which ended with gaps', when: 'Sat', act: 'Choose' })],
    ['NextStarted', N({ tone: 'ok', gauge: { done: 5, total: 5, tone: 'ok', inner: 'check' }, dir: 'tidepool', title: 'change-feed released v0.47.0', body: 'office-alerts and pilot-push have started', when: '15:58', act: 'Open' })],
    ['GoalRunFinished', N({ icon: 'agent', dir: 'tidepool', title: 'A goal-file run finished: tide-alerts', body: '3 contracts accepted, 1 set aside · 21 decisions were made for you', when: '03:03', act: 'Read what it decided' })],
    ['SteelmanBlocked', N({ tone: 'bad', icon: 'steel', dir: 'tidepool', title: 'tide-alerts: the steelman came back blocked', body: 'pilot-push has no release steps · the pass is still left', when: '14:11', act: 'Open' })],
  ], { cell: 460 });
  const inboxOf = (row) => O.convoRow(row, {});
  comp('DesignRow', 'a design in the inbox, under the conversation that works it, with its contracts or their epics under it', [
    ['NeedsYou', inboxOf(D.row()), 'side'],
    ['Drafting', inboxOf(D.row({ state: 'working', l2kind: 'live', l2: 'R5 One table makes one alert.', design: { count: '1 contract', words: 'design · drafting · 6m', blocker: '', waits: 0, kids: [], fold: '' } })), 'side'],
    ['Epics', inboxOf(D.row({ state: 'done', l2kind: '', l2: 'change-feed released. office-alerts and pilot-push have started.', design: { count: '4 accepted', words: 'design · 1 released · 2 building', blocker: '', waits: 0, fold: 'alert-history waits its turn · change-feed released',
      kids: [{ id: 'e1', slug: 'office-alerts', count: '1 of 4 proven', words: 'building · 12m · 1 of 6 tasks done', gauge: D.EPICS.officeBuilding.gauge, go: 'design-epics-running' }, { id: 'e2', slug: 'pilot-push', count: '0 of 2 proven', words: 'building · 12m · 0 of 4 tasks done', gauge: D.EPICS.pilotsBuilding.gauge, go: 'design-epics-running' }] } })), 'side'],
    ['SetAside', inboxOf(D.row({ state: 'done', l2kind: '', l2: 'Set aside.', design: { count: '', words: 'design · set aside 2d ago', blocker: '', waits: 0, kids: [], fold: '' } })), 'side'],
  ], { cell: 360 });
  const kid = (c) => ({ name: c.name, state: c.state, words: c.short, gauge: c.gauge, go: c.go, after: c.after.length ? `after ${c.after.map((a) => a.name).join(', ')}` : '' });
  comp('DesignCard', 'a design on its project’s page, under its conversation: one line per contract, or per epic', [
    ['NeedsYou', O.designCard({ slug: D.SLUG, tone: 'attention', state: '3 contracts need you', now: 'The steelman is finished. Nothing is built until you accept a contract.', kids: D.list(D.SETTLING).map(kid), asks: [{ text: 'change-feed is ready to accept', act: 'Read', go: 'contract-ready' }], count: 'started 13:02 · 4 contracts', go: 'design-overview' })],
    ['Building', O.designCard({ slug: D.SLUG, tone: 'live', state: '1 released · 2 building', now: 'change-feed released v0.47.0. office-alerts and pilot-push are building.', kids: D.list(D.AFTER.running).map(kid), asks: [], count: 'started 13:02 · all accepted', go: 'design-epics-running' })],
    ['Exploring', O.designCard({ slug: D.SLUG, tone: 'live', state: 'exploring · 8m', now: 'Three research reports are back, one is still reading.', kids: [], asks: [], count: 'started 13:02', go: 'design-research' })],
  ], { cell: 520 });
  comp('StartForm', 'starting a design: in a directory, from a goal file, or from the conversation you are in', [
    ['Empty', O.startBody({ mode: 'design', dir: '~/code/tidepool', idea: '' })], ['Filled', O.startBody({ mode: 'design', dir: '~/code/tidepool', idea: D.IDEA, back: 'Other results' })],
    ['SwitchOff', O.startBody({ mode: 'design', dir: '~/code/tidepool', idea: D.IDEA, design: false })], ['Starting', O.startBody({ mode: 'design', dir: '~/code/tidepool', idea: D.IDEA, starting: true })],
    ['Refused', O.startBody({ mode: 'design', dir: '~/code/tidepol', idea: D.IDEA, dirError: 'No such directory on halyard. Nothing was started.' })],
    ['FromAConversation', O.startBody({ mode: 'convert', name: 'tide-alerts', idea: D.IDEA })],
    ['GoalFile', O.startBody({ mode: 'goal', dir: '~/code/tidepool', file: 'goals/tide-alerts.md', preview: '# Tide alerts\n\nTell the harbour office and the pilots on shift when a published\ntide table changes, and say what changed.', previewNote: '4 of 19 lines' })],
    ['GoalFileMissing', O.startBody({ mode: 'goal', dir: '~/code/tidepool', file: 'goals/tide-alert.md', fileError: 'No file at ~/code/tidepool/goals/tide-alert.md. Nothing was started.' })],
  ], { cell: 520 });

  // ---------- the design ----------
  h2('The design');
  const tr = (at, tone, words) => O.dtrack(at, tone, words);
  comp('DesignTrack', 'six stages; one is now, in the colour of what it is doing', [
    ['Exploring', tr('Explore', 'live', { Explore: '3 reports back · 1 reading' })], ['Asking', tr('Explore', 'attention', { Explore: 'asks you 2 questions' })], ['Approach', tr('Approach', 'attention', D.words('Approach', 'three compared · yours to choose'))],
    ['Drafting', tr('Draft', 'live', D.words('Draft', 'writing what will be true when done'))], ['Steelman', tr('Steelman', 'attention', D.words('Steelman', '6 findings open'))], ['Accept', tr('Accept', 'attention', D.words('Accept', '1 of 4 accepted'))],
    ['Build', tr('Build', 'live', D.words('Build', '1 released · 2 building'))], ['Done', tr('done', 'ok', { ...D.WORDS, Build: '4 of 4 released' })], ['SetAside', tr('Approach', 'quiet', D.words('Approach', 'set aside'))],
  ], { cell: 620 });
  comp('NeedsList', 'what in a design waits on you, each with the way to it', [['Default', O.needs([{ icon: 'question', ids: ['Q4'], text: 'A change missed while down: send it late, or report it?', act: 'Answer', go: 'contract-decisions' }, { icon: 'steel', text: '6 findings to decide', act: 'Decide', go: 'finding-dispose' }, { icon: 'doc', text: '**change-feed** is ready to accept', act: 'Read', go: 'contract-ready' }, { icon: 'warn', text: '**alert-history** cannot start', act: 'Choose', go: 'successor-set-aside' }])]], { cell: 520 });
  const R = D.research;
  comp('ResearchRow', 'one research step: its question, then its answer in a line', [
    ['Running', O.researchList([R.push])], ['Returned', O.researchList([R.hash])], ['ReturnedOneNotFound', O.researchList([R.office])], ['NotFound', O.researchList([R.shift])], ['Blocked', O.researchList([R.stale])], ['Failed', O.researchList([R.failed])],
  ], { cell: 520 });
  comp('ResearchReport', 'a report, opened: the answer, each claim with its file and line or its NOT FOUND, what was not inspected, what it became', [
    ['Found', O.report(R.hash)], ['FoundAndNotFound', O.report(R.office)], ['NotFound', O.report(R.shift)], ['Blocked', O.report(R.stale)], ['Failed', O.report(R.failed)],
  ], { cell: 620 });
  comp('Question', 'a question the conversation asks through the design: the Ask, pick then confirm', [
    ['Open', O.question(D.Q.Q3)], ['OneOfTwo', O.question(D.Q.Q1, { n: 1, of: 2 })], ['Picked', O.question(D.Q.Q3, { picked: 0 })], ['SomethingElse', O.question(D.Q.Q3, { other: 'The next two days, and any table for today.' })],
    ['Sending', O.question(D.Q.Q3, { picked: 0, state: 'sending' })], ['Error', O.question(D.Q.Q3, { picked: 0, state: 'error', error: 'Not recorded: the server did not answer. Your choice is kept; try again.' })],
  ], { cell: 560 });
  comp('QuestionLine', 'a settled question, and who answered it', [
    ['You', O.qline(D.answered(D.Q.Q1, 1, 'you', { at: '13:21' }))], ['YouWithWords', O.qline(D.answered(D.Q.Q2, 2, 'you', { at: '13:21', reason: 'A pilot could be sent to the wrong berth.' }))],
    ['ConversationUnseen', O.qline(D.answered(D.Q.Q3, 1, 'convo', { reason: 'the goal names no window, so every change keeps the scope.', unseen: true }))], ['ConversationSeen', O.qline(D.answered(D.Q.Q3, 1, 'convo', { reason: 'the goal names no window, so every change keeps the scope.' }))],
    ['OpenInList', O.questionList([D.Q.Q4])],
  ], { cell: 560 });
  comp('ApproachCompare', 'two or three ways to do it, the same facts for each; pick, then confirm', [
    ['Open', O.approaches(D.approaches)], ['Picked', O.approaches({ ...D.approaches, picked: 0 })], ['Chosen', O.approaches(D.CHOSEN)], ['ChosenByConversation', O.approaches({ ...D.approaches, chosen: 0, by: 'convo', reason: 'it is the only one that can send a change missed while the watcher was down.' })],
  ], { cell: 760 });

  // ---------- the steelman ----------
  h2('The steelman');
  comp('Verdict', 'a pass’s verdict, in plain words; the machine’s word is its title', Object.keys(O.VERDICTS).map((v) => [v.split('_').map((w) => w[0] + w.slice(1).toLowerCase()).join(''), O.verdict(v), 'row']), { cell: 240 });
  const B = D.BUDGET;
  comp('SteelmanBudget', 'one discovery, at most one closure: each cell says whether its pass is left, running, used, or will not be used', [
    ['BothLeft', O.budget(B.none)], ['DiscoveryRunning', O.budget(B.running)], ['DiscoveryUsed', O.budget(B.discovered())], ['DiscoveryReadyClosureNotNeeded', O.budget({ discovery: { state: 'used', at: '14:20', verdict: 'READY' }, closure: { state: 'unused', why: 'not needed: nothing to check' } })],
    ['DiscoveryFailed', O.budget({ discovery: { state: 'failed', at: '14:09' }, closure: { state: 'left' } })], ['DiscoveryBlocked', O.budget({ discovery: { state: 'blocked', at: '14:11' }, closure: { state: 'left' } })],
    ['ClosureRunning', O.budget(B.closing)], ['ClosureReady', O.budget(B.closed('READY'))], ['ClosureStillOpen', O.budget(B.closed('STILL_OPEN'))], ['ClosureConcern', O.budget(B.closed('CHANGE_INDUCED_CONCERN'))],
    ['ClosureBlocked', O.budget({ discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'blocked', at: '15:02' } })], ['ClosureNotUsed', O.budget(B.skipped)],
  ], { cell: 460 });
  const F = D.findings();
  const f = (i, over = {}, o = {}) => O.finding({ ...F[i], ...over }, o);
  comp('Finding', 'one numbered finding and its one disposition', [
    ['Open', f(0)], ['OpenWithQuestion', f(3)], ['RejectFormEmpty', f(4, { form: 'reject' })], ['RejectFormTyped', f(4, { form: 'reject', draft: 'Pilots asked for both.' })], ['DeferForm', f(5, { form: 'defer', draft: 'the history holds a year of rows.' })],
    ['Adopted', f(0, D.DISPOSED.D1)], ['AdoptedOpened', f(0, D.DISPOSED.D1, { fold: false })], ['Rejected', f(4, D.DISPOSED.D5)], ['Deferred', f(5, D.DISPOSED.D6)],
    ['Frozen', f(0, D.DISPOSED.D1, { frozen: true })], ['ClosureSatisfied', f(0, { ...D.DISPOSED.D1, closure: { state: 'satisfied', text: 'R2 compares the content hash.' } }, { frozen: true })],
    ['ClosureStillOpen', f(2, { ...D.DISPOSED.D3, closure: { state: 'open', text: 'The fixture still takes the port from the request.' }, residual: { state: 'choose' } }, { frozen: true })],
    ['RiskForm', f(2, { ...D.DISPOSED.D3, closure: { state: 'open', text: 'The fixture still takes the port from the request.' }, residual: { state: 'riskForm', draft: 'I have read that code myself.' } }, { frozen: true })],
    ['BeingRevised', f(2, { ...D.DISPOSED.D3, closure: { state: 'open', text: 'The fixture still takes the port from the request.' }, residual: { state: 'revise', version: 'office-alerts v3' } }, { frozen: true })],
    ['RevisedUnread', f(2, { ...D.DISPOSED.D3, closure: { state: 'open', text: 'The fixture still takes the port from the request.' }, residual: { state: 'revised', words: 'office-alerts v3 changed R6’s fixture. No steelman pass read it.' } }, { frozen: true })],
    ['AcceptedRisk', f(2, { ...D.DISPOSED.D3, closure: { state: 'open', text: 'The fixture still takes the port from the request.' }, residual: { state: 'risk', at: '15:05', words: 'I have read that code myself.' } }, { frozen: true })],
    ['ByConversationUnseen', f(4, { disp: 'rejected', by: 'convo', reason: 'The goal says each pilot on shift is told.', unseen: true })], ['ByConversationSeen', f(4, { disp: 'rejected', by: 'convo', reason: 'The goal says each pilot on shift is told.' })],
    ['Concern', f(0, { id: 'C1', impact: 'A late alert for a table that has changed again since names the old change.', evidence: 'the delta: R3, R4, R8', change: 'R4 and R8 send only the newest change of a table.', affects: [{ c: 'office-alerts', rows: ['R4'] }], residual: { state: 'choose' }, open: true }, { frozen: true, fold: false })],
  ], { cell: 620 });
  comp('Ledger', 'every finding with its one disposition, counted; frozen from the moment closure starts', [
    ['AllOpen', O.ledger({ findings: F.slice(0, 2) })], ['Mixed', O.ledger({ findings: D.disposed({ D1: D.DISPOSED.D1, D5: D.DISPOSED.D5 }).filter((x) => ['D1', 'D4', 'D5'].includes(x.id)) })],
    ['Frozen', O.ledger({ findings: D.disposed(D.DISPOSED).slice(0, 3), frozen: 'frozen 14:50, when closure started' })],
  ], { cell: 620 });

  // ---------- the contracts of a design ----------
  h2('The contracts of a design');
  const A = D.AFTER;
  comp('StartOrder', 'desk only: every contract a node in its state’s colour, a line from each to what starts after it', [
    ['Proposed', O.orderMap(D.list(D.PROPOSED1))], ['Settling', O.orderMap(D.list(D.SETTLING))], ['OneBuilding', O.orderMap(D.list(A.waiting))], ['NextStarted', O.orderMap(D.list(A.running))], ['Released', O.orderMap(D.list(A.released))],
    ['BrokenByGaps', O.orderMap(D.list(A.gaps))], ['BrokenBySetAside', O.orderMap(D.list({ feed: A.running.feed, office: { state: 'aside', version: 3 }, pilots: A.running.pilots, history: { state: 'blocked', version: 2, short: 'cannot start' } }))],
    ['WouldBe', O.orderMap(D.list({ feed: { state: 'drafting', short: '22 lines' }, office: { state: 'drafting', short: '31 lines' }, pilots: { state: 'drafting', short: '19 lines' }, history: { state: 'drafting', short: '12 lines' } }))],
  ], { cell: 660 });
  const rows = (states, o) => O.contractRows(D.list(states), o);
  comp('ContractRow', 'a contract in its design’s overview: before acceptance its document, after it its epic', [
    ['Drafting', rows({ feed: { state: 'drafting' } })], ['Proposed', rows({ office: D.SETTLING.office })], ['Ready', rows({ feed: D.SETTLING.feed })], ['Revising', rows({ pilots: D.SETTLING.pilots })],
    ['Refused', rows({ office: { state: 'refused', version: 2, blocker: '3 refusals from the checks' } })], ['Long', rows({ office: { state: 'proposed', version: 3, lines: 46 } })], ['VeryLong', rows({ office: { state: 'drafting', lines: 84 } })],
    ['WaitsItsTurn', rows({ feed: A.waiting.feed, office: A.waiting.office })], ['Building', rows({ feed: A.running.feed, office: A.running.office })], ['Released', rows({ feed: A.released.feed })],
    ['EndedWithGaps', rows({ pilots: A.gaps.pilots })], ['CannotStart', rows({ pilots: A.gaps.pilots, history: A.gaps.history })], ['SetAside', rows({ history: { state: 'aside', version: 2 } })],
    ['ChangingTheOrder', rows(D.SETTLING, { edit: true })],
  ], { cell: 760 });
  comp('EdgeMenu', 'adding a start-after: the design’s other contracts; one that would make a loop is closed and says why', [['Open', O.edgeMenu({ name: 'pilot-push' }, [{ name: 'change-feed', have: true }, { name: 'office-alerts', sub: 'severe care · 4 requirements', hover: true }, { name: 'alert-history', loop: true }])]], { cell: 460 });
  comp('MoveMenu', 'moving a row to another contract of the design, or holding it in one more', [
    ['Row', O.rowMoreMenu({ id: 'R6' })], ['FailureRow', O.rowMoreMenu({ id: 'F3' })],
    ['Move', O.moveMenu({ id: 'R6', targets: [{ name: 'change-feed', sub: 'serious care · 3 requirements' }, { name: 'pilot-push', sub: 'severe care · 2 requirements', hover: true }] })],
    ['AlsoHold', O.moveMenu({ id: 'F3', also: true, targets: [{ name: 'change-feed', sub: 'serious care · 3 requirements' }, { name: 'pilot-push', has: true }, { name: 'alert-history', sub: 'limited care · 2 requirements' }] })],
  ], { cell: 420 });
  comp('SplitForm', 'splitting a contract yourself: tick the rows that go to a new one', [['Default', O.splitForm({ from: 'office-alerts', name: 'office-retries', lines: [25, 8], care: ['severe', 'serious'], order: '**office-retries** would start after **office-alerts**: `R7` retries the send that `R4` makes.',
    groups: [{ name: 'What will be true when done', rows: [{ id: 'R4', text: 'A changed table alerts the office within a minute.' }, { id: 'R7', text: 'A failed send is retried three times.', on: true }] }, { name: 'Things you did not ask for', rows: [{ id: 'A1', text: 'Retry a failed send three times.', on: true, note: 'R7 goes with it' }] }] })]], { cell: 620 });

  // ---------- a contract ----------
  h2('A contract');
  const band = D.band(D.SETTLING, '4 contracts · the steelman is finished', '3 need you');
  comp('ContractBand', 'the band at a contract’s top: its design, and the design’s contracts as chips, this one marked', [['Default', O.contractBand(band, 'office-alerts'), 'flush'], ['AfterAcceptance', O.contractBand(D.band(A.running, '1 released · 2 building', ''), 'office-alerts'), 'flush']], { cell: 700 });
  const office = D.office2;
  comp('DecisionLine', 'what is approved, the level of care and the row that set it, the decisions open, the length, and the contract’s record', [
    ['Draft', O.dline(D.contract('office', { state: 'drafting', lines: 0, after: [], record: 'being drafted since 13:33 · not proposed yet' }))], ['Proposed', O.dline(office())], ['Long', O.dline(office({ lines: 46, lengthNote: '“What will be true when done” has 10 rows. R12 to R17 depend only on R4: they could be a contract of their own.', lengthAct: 'Ask for that split' }))],
    ['VersionsOpen', O.dline(office(), { versions: true })], ['Accepted', O.dline(office({ state: 'accepted', open: 0, record: 'v3 accepted 15:12 · first proposed 14:02', acceptedBy: 'you', epic: 'waits for change-feed to release', commit: '9f2c1ab' }))],
    ['AcceptedByConversation', O.dline(office({ state: 'accepted', open: 0, record: 'v3 accepted 03:03 · first proposed 02:41', acceptedBy: 'convo', acceptedWords: 'Nothing was left to settle.', epic: 'waits for change-feed to release' }))],
    ['SetAside', O.dline(office({ state: 'aside', record: 'v2 set aside Thu 15:14', asideBy: 'you', asideWords: 'Not until the office asks again.' }))], ['WithAcceptedRisk', O.dline(office({ risks: 1 }))], ['ChangingTheOrder', O.dline(office(), { editAfter: true })],
  ], { cell: 700 });
  comp('VersionList', 'a contract’s versions: when, who, what changed, and which steelman pass read it', [['Default', O.versionList([{ ...D.versions.v3, newest: true }, { ...D.versions.v2, read: 'closure' }, D.versions.v1])]], { cell: 760 });
  comp('ReadFirst', 'every row that deserves a second look, counted by kind, each the way to its row', [
    ['Proposed', O.readFirst([{ icon: 'question', text: '1 decision is yours', ids: ['Q3'], tone: 'attention' }, { icon: 'plus', text: '1 row you did not ask for', ids: ['A1'], tone: 'attention' }, { icon: 'warn', text: 'Step 2 cannot be undone: alerts are turned on for the harbour office', ids: [], tone: 'bad' }, { icon: 'warn', text: '1 assumption rests on something research did not find', ids: ['P3'] }, { icon: 'edit', text: '4 rows changed in v2', ids: ['F2', 'R4', 'R5', 'R6'] }, { icon: 'ruler', text: 'Long: 46 lines above the checks', ids: [] }])],
    ['GoalRun', O.readFirst([{ icon: 'agent', text: '6 decisions the conversation made for you in this contract', ids: ['Q3', 'A1', 'F3', 'F6', 'P2'], tone: 'engine' }, { icon: 'warn', text: 'Step 2 cannot be undone, and it was accepted without you', ids: [], tone: 'bad' }])],
    ['Refused', O.readFirst([{ icon: 'cross', text: 'The checks refused v3 in 3 places', ids: ['R6'], tone: 'bad' }])],
  ], { cell: 620 });
  const NAMES = O.CONTRACT_SECTIONS;
  // sect gives one section of a contract's body: from its opening to where the next of the ten sections opens.
  const sect = (c, o, name) => {
    const html = O.contractBody(c, o);
    const at = html.indexOf(`<section aria-label="${name}">`);
    const next = NAMES.map((n) => html.indexOf(`<section aria-label="${n}">`, at + 1)).filter((i) => i > at);
    return html.slice(at, next.length ? Math.min(...next) : html.length);
  };
  comp('ContractSection', 'a section of the document, drawn from the contract’s rows', [
    ['FailuresPlain', sect(office({}, { F2: { changed: undefined, from: undefined } }), {}, NAMES[1])], ['FailuresRatingInferred', sect(office({}, { F6: { inferred: true } }), { ratingMenu: 'F6' }, NAMES[1])], ['FailuresBeingWritten', sect(D.contract('office', { state: 'drafting', writing: NAMES[1] }, { F6: { pending: 'adding' } }), {}, NAMES[1])],
    ['AdditionUndecided', sect(office(), {}, NAMES[2])], ['AdditionKept', sect(office({}, { A1: { state: 'kept', by: 'you' } }), {}, NAMES[2])], ['AdditionStruck', sect(office({}, { A1: { state: 'struck', by: 'you', struckNote: 'Struck in v4. R7 and TestRetryThrice went with it.' } }), {}, NAMES[2])],
    ['AdditionKeptByConversation', sect(office({ state: 'accepted' }, { A1: { state: 'kept', by: 'convo', reason: 'The goal says the office must be told.' } }), {}, NAMES[2])], ['AdditionsNone', sect(D.contract('feed', { state: 'proposed' }), {}, NAMES[2])],
    ['RequirementsChanged', sect(office(), {}, NAMES[3])], ['RequirementRefused', sect(office({ refusals: [{ row: 'R6', why: 'R6 names no evidence. A requirement needs the test or the observable result that proves it.' }] }, { R6: { test: '', pending: 'changing', changed: undefined } }), {}, NAMES[3])],
    ['RequirementStruck', sect(office({}, { R7: { struck: true, changed: 4 } }), {}, NAMES[3])], ['RequirementTalkLit', sect(office(), { say: 'R5' }, NAMES[3])], ['RequirementMenu', sect(office(), { menuFor: 'R6', menu: O.rowMoreMenu({ id: 'R6' }) }, NAMES[3])],
    ['AssumptionsNotFound', sect(D.contract('pilots', { state: 'proposed' }), {}, NAMES[4])],
    ['StepsUnread', sect(office(), { unread: true }, NAMES[7])], ['StepsRead', sect(office(), { unread: false }, NAMES[7])], ['StepsAccepted', sect(office({ state: 'accepted' }), {}, NAMES[7])],
    ['DecisionOpen', sect(office(), {}, NAMES[8])], ['DecisionPicked', sect(office(), { pickedQ: 0 }, NAMES[8])], ['DecisionsSettled', sect(office({ questions: [D.answered(D.Q.Q3, 0, 'you', { at: '15:06' })] }), {}, NAMES[8])],
    ['DecisionsSettledByConversation', sect(office({ state: 'accepted', questions: [D.answered(D.Q.Q3, 1, 'convo', { reason: 'the goal names no window.', unseen: true })] }), {}, NAMES[8])], ['DecisionsNone', sect(office({ questions: [] }), {}, NAMES[8])],
    ['ChecksRefused', sect(office({ refusals: [{ section: 'checks', why: 'the gate “check” is not named in .orrery/project.toml.' }] }), {}, NAMES[9])],
  ], { cell: 760 });
  const ASK = { name: 'office-alerts', version: 3, next: 'It becomes an epic, steered from this conversation. Orrery holds it until **change-feed** has released.', undo: 'Step 2 cannot be undone: alerts are turned on for the harbour office.', record: 'office-alerts v3 accepted by you' };
  comp('AcceptBar', 'the bar at a contract’s foot: what is left, Accept and its confirm, or what was done', [
    ['Drafting', O.acceptBar({ state: 'drafting' }), 'flush'], ['Closed', O.acceptBar({ state: 'closed', left: ['1 decision', '1 added row to keep or strike', 'read “can’t be undone”'] }), 'flush'],
    ['ClosedSteelmanNotRun', O.acceptBar({ state: 'closed', left: ['the steelman has not read this design'] }), 'flush'], ['ClosedFindingOpen', O.acceptBar({ state: 'closed', left: ['D4 is open and affects this contract'] }), 'flush'],
    ['ClosedRefused', O.acceptBar({ state: 'closed', left: ['3 refusals from the checks'] }), 'flush'], ['Revising', O.acceptBar({ state: 'revising', version: 2 }), 'flush'], ['Ready', O.acceptBar({ state: 'ready', version: 3 }), 'flush'],
    ['Asking', O.acceptBar({ state: 'asking', ...ASK }), 'flush'], ['Sending', O.acceptBar({ state: 'sending', ...ASK }), 'flush'], ['Refused', O.acceptBar({ state: 'error', ...ASK, error: 'Refused: finding C1 was recorded against office-alerts at 15:11 and is open. Nothing was accepted.' }), 'flush'],
    ['NewerVersion', O.acceptBar({ state: 'newer', version: 3 }), 'flush'], ['Accepted', O.acceptBar({ state: 'accepted', version: 3, by: 'you', at: '15:12' }), 'flush'], ['AcceptedByConversation', O.acceptBar({ state: 'accepted', version: 3, by: 'convo', at: '03:03' }), 'flush'],
    ['SetAsideForm', O.acceptBar({ state: 'asideForm', name: 'alert-history', draft: 'Not until the office asks for a history again.' }), 'flush'],
    ['SetAsideFormWarns', O.acceptBar({ state: 'asideForm', name: 'office-alerts', draft: '', undo: 'alert-history starts after this one. Its epic will not start until this is reopened, or until that start-after is taken off.' }), 'flush'],
    ['SetAside', O.acceptBar({ state: 'aside', at: 'Thu 15:14', by: 'you', words: 'Not until the office asks for a history again.' }), 'flush'], ['ConversationEnded', O.acceptBar({ state: 'noConversation', version: 2 }), 'flush'],
  ], { cell: 760 });

  // ---------- a goal-file run ----------
  h2('A goal-file run');
  comp('GoalBanner', 'at the top of a design or a contract a goal file drove', [
    ['Running', O.goalBanner({ file: 'goals/tide-alerts.md', n: 3, unseen: 3 })], ['Finished', O.goalBanner({ file: 'goals/tide-alerts.md', n: 21, unseen: 21, ended: 'ended 03:03, 53 minutes after it started', go: 'goal-read-after' })],
    ['PartlyLookedAt', O.goalBanner({ file: 'goals/tide-alerts.md', n: 21, unseen: 6, ended: 'ended 03:03' })], ['AllLookedAt', O.goalBanner({ file: 'goals/tide-alerts.md', n: 21, unseen: 0, ended: 'ended 03:03' })],
  ], { cell: 560 });
  comp('DecidedList', 'every decision the conversation made for you, by kind, with its choice and its reason', [['Default', O.decided([
    { kind: 'Questions it answered', id: 'Q3', what: 'Alert on every change, or only the next two days?', choice: 'Every change', reason: 'the goal names no window.', c: 'office-alerts', unseen: true },
    { kind: 'Questions it answered', id: 'Q2', what: 'How bad is an alert that names the wrong port?', choice: 'Severe', reason: 'the goal file says so.', unseen: false },
    { kind: 'Assumptions it made', id: 'P3', what: 'The rota service says who is on shift.', choice: 'Assumed on a NOT FOUND; cannot survive if wrong', reason: 'research found no rota in this repository.', c: 'pilot-push', unseen: true },
    { kind: 'Findings it decided', id: 'D5', what: 'A pilot with two devices gets the change twice.', choice: 'Rejected', reason: 'the goal says each pilot on shift is told.', c: 'pilot-push', unseen: true },
    { kind: 'Added rows it kept or struck', id: 'A2', what: 'A history of alerts.', choice: 'Struck', reason: 'the goal asks for no history.', c: 'alert-history', unseen: true },
    { kind: 'Contracts it accepted or set aside', what: 'office-alerts v3', choice: 'Accepted 03:03', reason: 'nothing was left to settle. Step 2 cannot be undone, and the goal file asks for it by name.', unseen: true },
  ])]], { cell: 900 });
  comp('Log', 'the design’s log: what was decided, when, and by whom', [['Default', O.dlog([{ at: '15:08', by: 'you', text: 'Made pilot-push start after office-alerts.' }, { at: '14:41', text: 'The conversation proposed v2 of three contracts.' }, { at: '14:25', by: 'you', text: 'Rejected **D5**.', reason: 'Pilots asked for both.' }, { at: '02:24', by: 'convo', text: 'Answered **Q1**.', reason: 'the goal file names both.' }], '12')]], { cell: 620 });

  document.querySelector('[data-catalog]').innerHTML = out.join('');
})();
