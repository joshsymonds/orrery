// Round 8 wireframe: a conversation's subject and its activity. The owner removed the action bar: "a lot of dead space
// for something pretty opaque", and tabs at the top were wrong "because the most important thing about a conversation
// is its director view/chat". So the bar's parts are on the page. What the conversation works on is the subject in
// its head; a pane opened from it hangs from the subject's row. What runs under it is a line above the composer, in
// words, and takes no room when nothing runs.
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
    'A conversation that works a design names it in its title row, after its own title: the design’s face (a dot for each contract, in the contract’s colour) and its name, a plain link. There is no “Working on” row, no pill and no chevron, so nothing looks like a menu. Where the design stands is read in its pane; what it asks of him reaches him in the chat, where the Director asks, and in the inbox. Pressing the name opens the design: at the desk in the middle, with this conversation on the right and the design current in the inbox’s tree (D10); on the phone as a sheet (D9).', () => ({
      convo: propConvo(), phone: () => D.convo(propConvo()),
    }), { narrow: 'Under 1250 the subject is the same line; its words shorten before its name does.', differs: ['On touch the subject is the line under the title, and wraps to a second line when its words are long.'] });

  const runWork = (over = {}) => D.work({ grid: D.grid(A.running), state: '1 released · 2 building', epics: D.epicsOf(A.running), ...over });
  const runConvo = (over = {}) => ({ items: D.talk('released', 3), work: runWork(), dock: D.DOCK.done('15:58'), ...over });
  const built = () => D.design({ stage: 'done', tone: 'live', pills: [['1 of 4 released', 'ok'], ['2 building', 'live']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted' }), now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.',
    contractsName: 'Contracts and their epics', contracts: D.list(A.running), contractsNote: '4 accepted · 1 released · 2 building · 1 waits', ...D.FULL(), questions: D.QS.all(), log: D.log('acceptFeed') });
  head('subject-design-epics', 'After acceptance', `${CH} · correction 6 [C L2230 63c9ab18]`,
    'The title is the same once the contracts are epics: the design’s face changes as its contracts become epics, and the name stays one link. Epics are not listed in the head. They are the design’s children and are reached through it, as the inbox’s tree has them.', () => ({
      convo: runConvo(), phone: () => D.convo(runConvo()),
    }));
  const NARROW = 'Under 1250 the pane lies over the chat from the right edge, inside the same bracket: the band above it, the spine down its left, the foot under it.';
  const DIFF = ['On touch the record is a sheet over the chat, on the side’s ground, in the same bracket: the subject’s band directly above it, a spine down its left edge, a foot under it.'];
  head('subject-open', 'The design, open from its name in the title', `${CH} · correction 3 [C L2230 63c9ab18]`,
    'At the desk the design now opens in the middle, with this conversation on the right (D10); this scenario still draws the phone’s sheet that way. On the phone, pressing the name opens the design over the chat. Two things then say, without a word, that this pane is that name. The name is lit on the raised surface, the system’s ground for an open row, and a band of that surface runs under the head, down the pane’s left side and under it: the pane sits in a bracket that begins at the name. The machine’s band lies between the title and the bracket’s band; QUESTIONS.md 3b asks whether the machine row stays in every head.', () => ({
      convo: runConvo(), record: () => O.designPage(built(), { close: 'subject-design-epics' }),
    }), { narrow: NARROW, differs: DIFF });
  head('subject-contract', 'A contract, reached through its design', `${CH} · correction 6 [C L2230 63c9ab18]`,
    'A contract is inside its design’s pane. The name in the title stays lit, and the pane’s head says the way: working on, the design’s name, then this contract. Going up a level is the design’s name.', () => ({
      convo: runConvo(),
      record: () => O.contractPage(D.office2({ state: 'accepted', pillWords: 'accepted · v2 · its epic is building', record: 'v2 · accepted 15:12', acceptedBy: 'you', acceptedAt: '15:12 · in the conversation', acceptedWords: 'Accept office-alerts and pilot-push.', epic: 'building · 1 of 4 proven' }, { A1: D.KEPT }), { design: D.band(A.running, '1 released · 2 building · 1 waits', ''), work: D.workOffice(), close: 'subject-design-epics', bar: { state: 'accepted', version: 2, by: 'you', at: '15:12', via: 'the conversation', words: 'Accept office-alerts and pilot-push.' } }),
    }), { narrow: NARROW, differs: DIFF });
  head('subject-epic', 'An epic, reached through its design', `${CH} · correction 6 [C L2230 63c9ab18]`,
    'An epic that came from a design’s contract is the design’s child. It has no place of its own in the head: it is opened from its row in the design, the design’s name stays lit in the title because the epic is part of what the conversation is working on, and the pane’s head leads with the design’s name.', () => ({
      convo: runConvo(), on: 'office-alerts', label: 'epic',
      record: () => O.epicPage(D.epicOffice({ up: D.SLUG }), { record: true, close: 'subject-open' }),
    }), { narrow: NARROW, differs: DIFF });
  const rota = () => ({ title: { dir: 'lighthouse', here: 'Planned the rota export, and steers its epic', strip: W.strip(W.ctx.mid), cmds: O.convoCmds() }, items: W.rotaplan, dock: { state: 'done', what: '· 14:06', name: 'lighthouse' }, work: W.workRota });
  head('subject-epic-alone', 'An epic steered without a design', `${CH} · round 6 flows.md 4`,
    'Epics that exist today came from no design. Such an epic is named in the title the same way: its mark and its name, a plain link. It opens as round 6’s epic page, in the middle at the desk with this conversation on the right.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-epic', side: 'panel', pages: [O.convoPage({ ...rota(), on: 'rota-export', panel: O.sidePane({ label: 'epic', page: O.epicPage(W.epic.question, { record: true, close: 'convo-epic', face: O.gauge(W.epics.rota.gauge) }) }) })] }),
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
    }), { narrow: 'Under 1250 the list keeps its three; each state shortens before its name does.', differs: ['On touch the line names the first design and says “and 3 more · all 4”.'] });
  head('subject-many-open', 'All of a conversation’s designs', `${CH} · QUESTIONS.md 1 · correction 6 [C L2230 63c9ab18]`,
    'The list opens from “+N” in the title like any pane opened from a name, lit and held in the same bracket. It lists each design with where it stands, and under a design, from a line, its epics: the inbox’s tree for this conversation. A row opens that design in the same pane. A starts-after line runs only between contracts of one design, never across two, as he decided.', () => ({
      convo: manyConvo({ allGo: 'subject-many-open' }), on: 'all', label: 'what this conversation is working on',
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
  head('activity-open', 'Opening a running thing', CH,
    'Pressing a line opens its detail beside the chat: what it is for, and what it is doing now, as tool lines. The line is lit on the raised surface, and the pane is a card on the side’s ground with a spine of that surface; its head repeats the line: its glyph, “running”, who and what. It cannot sit in a bracket, since its line is at the foot of the chat.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: 'convo-working', side: 'panel', pages: [oneLamp({ on: AGENT.desc, paneKind: 'act', panel: O.sidePane({ kind: 'act', label: 'running now', page: O.activityPage(DETAIL, { close: 'activity-one' }) }) })] }),
      phone: () => oneLamp({ on: AGENT.desc, paneKind: 'act', over: O.activityPage(DETAIL, { close: 'activity-one' }) }),
    }), { narrow: 'Under 1250 the detail lies over the chat from the right edge; the lit line stays under it at the chat’s foot.', differs: ['On touch the detail is a sheet over the chat.'] });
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

  // The same open pane three times: the default, then two other candidates, each named by its tokens. A candidate is
  // drawn by naming it on the frame (data-bracket), which sets the bracket's two variables in css/design.css.
  const cmp = D.reg(O.COMPARE);
  const CB = 'owner’s review [C L2488 7487fffb] · QUESTIONS.md 3a';
  const tinted = (html, name, open) => (name ? html.replace(open, `${open.slice(0, -7)}data-bracket="${name}" class="`) : html);
  [['raised', '', 'the default: surface-raised, with ink-1 and ink-2 on it', 'The bracket is the raised surface, the ground the system gives “the open row”, with the ordinary inks on it. It has no hue: it is lifted from the page and darker than nothing around it, so the link is carried by the shape and by the pill on the pane’s ground. This is the default in every scenario.'],
    ['tint', 'tint', 'role-focus-fill over surface-page, outlined with role-focus-line', 'The bracket is the system’s tint of the focus colour: the fill at a tenth over the page’s ground, and a hairline at a third around the pane. It says “your hand is here” in the colour the focus outline has, and is the faintest of the three.'],
    ['firm', 'firm', 'surface-pressed, the colour of line-firm, with ink-1 and ink-2 on it', 'The bracket is the pressed surface, which is also the colour of a firm line: it reads as one thick outline running from the subject around the pane. No hue; the strongest of the three against the page.']]
    .forEach(([id, name, tokens, note]) => cmp(`compare-bracket-${id}`, `The bracket in ${tokens.split(',')[0].replace('the default: ', '')}`, CB,
      `${note} Tokens: ${tokens}.`, () => ({
        desk: () => tinted(D.pair(runConvo(), { label: 'design', page: O.designPage(built(), { close: 'subject-design-epics' }) }, {}), name, '<div class="'),
        phone: () => tinted(D.convo({ ...runConvo(), on: D.SLUG, over: O.designPage(built(), { close: 'subject-design-epics' }) }), name, '<section class="'),
      }), { narrow: 'Under 1250 the pane lies over the chat in the same bracket, in this colour.', differs: ['On touch the sheet sits in the same bracket, in this colour.'] }));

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
      desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, side: 'panel', pages: [oldTide({ on: D.SLUG, panel: O.sidePanel({ label: 'design', page: O.page({ label: 'design', class: 'rpage', title: O.recordTitle({ kind: 'design', face: O.designFace(D.grid(A.running)), here: D.SLUG, one: true, close: 'baseline-bar-design', state: O.designPills(built()) }), body: `<div class="spage"><div class="inner">${O.designBody(built())}</div></div>` }) }) })] }),
      phone: () => O.oldRecordPhone({ work: runWork(), on: D.SLUG, title: D.TITLE, kind: 'design', face: O.designFace(D.grid(A.running)), here: D.SLUG, state: O.designPills(built()), body: O.designBody(built()) }),
    }));
})();
