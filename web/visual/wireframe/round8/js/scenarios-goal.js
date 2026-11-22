// Round 8 wireframe: a goal-file run. The same flow with nobody present: the conversation answers its own questions,
// decides each finding and each added row with its reason, and accepts. You read it afterwards, so every decision it
// made for you is marked as the conversation's, with its reason, and counted until you have looked at it.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const goal = D.reg('A goal-file run');

  const FILE = 'goals/tide-alerts.md';
  const GOAL_IDEA = 'Tell the harbour office and the pilots on shift when a published tide table changes, and say what changed. A wrong port in an alert is severe. Do not change how tables are published.';
  const TITLE = 'Tide alerts, from a goal file';
  const CONVO = `tidepool · ${TITLE}`;
  const QA = (q, i, reason, unseen = true) => D.answered(q, i, 'convo', { reason, unseen });
  const QS = [
    QA(D.Q.Q5, 0, 'each line of the split is a dependency, and the severe row sits in two short contracts.'),
    QA(D.Q.Q4, 0, 'the goal says “told when a table changes”; a late alert still tells them.'),
    QA(D.Q.Q3, 1, 'the goal says “when a published table changes” and names no window, so every change keeps the scope.'),
    QA(D.Q.Q2, 2, 'the goal file says so: “A wrong port in an alert is severe.”'),
    QA(D.Q.Q1, 1, 'the goal file names both: “the harbour office and the pilots on shift”.'),
  ];
  const work = (o = {}) => ({ goal: `${FILE}: tell the office and the pilots on shift when a published table changes`, designs: [{ slug: D.SLUG, cap: 'tide', grid: o.grid || [], asks: [], live: o.live, state: o.state || 'running from a goal file', go: 'goal-read-after' }], epics: o.epics || [] });
  const self = (text, more) => ({ k: 'design', v: 'started', label: 'Decided', text, more, slug: D.SLUG, go: 'goal-running' });
  const RUNNING = [
    { k: 'event', at: '02:10', from: 'from a goal file', text: [`Run \`${FILE}\`. Nobody is present: answer your own questions from the goal and your research, give each decision its reason, and accept.`] },
    { k: 'design', v: 'started', text: 'Started a design from the goal file.', slug: D.SLUG, go: 'goal-running' },
    { k: 'tools', list: [{ name: 'step_start', arg: 'research · How is a table published, and what identifies one?' }, { name: 'step_start', arg: 'research · Which pilots are on shift, and where is that stored?' }] },
    self('Answered Q1 itself: the office and the pilots on shift.', 'the goal file names both'),
    self('Answered Q2 itself: severe.', 'the goal file says so'),
    self('Chose the approach itself: a sender on the change record.', 'the only one that can send a missed change'),
    { k: 'reply', at: '02:31', md: ['Drafting. Where the goal leaves a choice I am taking the one that keeps its scope, and writing down why.'] },
  ];
  const banner = (n, unseen, ended) => ({ file: FILE, n, unseen, ended, go: 'goal-read-after' });

  goal('goal-running', 'A goal-file run, in flight', 'A goal file drives an ordinary conversation, started by an event instead of your words. It asks nothing: each question it would have asked is answered by itself, and the transcript keeps one line for each, labelled Decided. The dock says nobody is asked; a message from you is still read. On the design, each answer is marked as the conversation’s, with its reason, in the engine’s colour.', () => ({
    convo: { title: TITLE, items: RUNNING, work: work({ live: true, grid: ['live'] }), here: D.SLUG, dock: { ...D.DOCK.working('contract_row', 'R4 A changed table alerts the office within a minute.', '0:03'), note: 'Running from a goal file: it will not ask you anything. A message from you is still read.' } }, tone: 'live',
    record: () => O.designPage(D.design({ idea: GOAL_IDEA, conversation: CONVO, conversationGo: 'goal-running', goal: banner(3, 3, ''), stage: 'Draft', tone: 'live', pills: [['running from a goal file', 'engine'], ['drafting · 4m', 'live']], stageWords: D.words('Draft', 'writing what will be true when done'),
      now: 'The run is drafting. It has answered two questions and chosen the approach itself.', contracts: [{ name: 'tide-alerts', title: 'The harbour office and the pilots on shift hear when a published tide table changes.', care: 'severe', after: [], state: 'drafting', go: 'contract-drafting' }], contractsNote: '1 · being drafted',
      approaches: { ...D.approaches, chosen: 0, by: 'convo', at: '02:29', reason: 'it is the only one of the three that can send a change missed while the watcher was down.' }, questions: QS.slice(3), research: D.researchAll(), researchNote: '4 returned · 1 blocked',
      log: [{ at: '02:29', by: 'convo', text: 'Chose the approach: a sender on the change record.' }, { at: '02:24', by: 'convo', text: 'Answered **Q1** and **Q2**.' }, { at: '02:10', text: 'Started from `goals/tide-alerts.md`.' }] })),
  }));

  const DECIDED = [
    ...QS.slice().reverse().map((q) => ({ kind: 'Questions it answered', id: q.id, what: q.short || q.q, choice: q.answer, reason: q.reason, c: q.contract, unseen: true, go: 'goal-contract' })),
    { kind: 'Assumptions it made', id: 'P1', what: 'A published table has one content hash.', choice: 'Assumed; what was asked for survives if wrong', reason: 'seen at `tables/publish.go:41`.', c: 'change-feed', unseen: true },
    { kind: 'Assumptions it made', id: 'P2', what: 'The office’s endpoint answers within five seconds.', choice: 'Assumed; survives if wrong', reason: 'measured over 100 test sends.', c: 'office-alerts', unseen: true },
    { kind: 'Assumptions it made', id: 'P3', what: 'The rota service says who is on shift.', choice: 'Assumed on a NOT FOUND; cannot survive if wrong', reason: 'research found no rota in this repository; the goal names “pilots on shift”, so something must know.', c: 'pilot-push', unseen: true },
    { kind: 'Assumptions it made', id: 'P4', what: 'Pilots’ phones already receive pushes.', choice: 'Assumed; survives if wrong', reason: 'seen at `push/send.go:12`.', c: 'pilot-push', unseen: true },
    { kind: 'Findings it decided', id: 'D1', what: 'A republish with the same content would be a change.', choice: 'Adopted', reason: 'the evidence is a line of code; the change is one row.', c: 'change-feed', unseen: true, go: 'goal-ledger' },
    { kind: 'Findings it decided', id: 'D2', what: '“One alert per table” holds per channel only.', choice: 'Adopted', reason: 'it is what the goal asks for, said plainly.', c: 'office-alerts, pilot-push', unseen: true, go: 'goal-ledger' },
    { kind: 'Findings it decided', id: 'D3', what: 'The port is tested on one path only.', choice: 'Adopted', reason: 'the goal rates a wrong port severe.', c: 'office-alerts', unseen: true, go: 'goal-ledger' },
    { kind: 'Findings it decided', id: 'D4', what: 'A missed change: sent late, or reported?', choice: 'Adopted, as Q4: sent late', reason: 'a late alert still tells them.', c: 'change-feed', unseen: true, go: 'goal-ledger' },
    { kind: 'Findings it decided', id: 'D5', what: 'A pilot with two devices gets the change twice.', choice: 'Rejected', reason: 'the goal says each pilot on shift is told; one device could be the one left at home.', c: 'pilot-push', unseen: true, go: 'goal-ledger' },
    { kind: 'Findings it decided', id: 'D6', what: 'The history grows without end.', choice: 'Rejected', reason: 'A2 was struck, so there is no history to grow.', c: 'alert-history', unseen: true, go: 'goal-ledger' },
    { kind: 'Added rows it kept or struck', id: 'A1', what: 'Retry a failed send three times.', choice: 'Kept', reason: 'the goal says the office must be told; 2 of 100 test sends were dropped.', c: 'office-alerts', unseen: true },
    { kind: 'Added rows it kept or struck', id: 'A2', what: 'A history of alerts.', choice: 'Struck', reason: 'the goal asks for no history; R10 and R11 went with it.', c: 'alert-history', unseen: true },
    { kind: 'Contracts it accepted or set aside', what: 'change-feed v2', choice: 'Accepted 03:02', reason: 'nothing was left to settle; closure returned ready.', unseen: true },
    { kind: 'Contracts it accepted or set aside', what: 'office-alerts v3', choice: 'Accepted 03:03', reason: 'nothing was left to settle. Step 2 cannot be undone, and the goal file asks for it by name.', unseen: true, go: 'goal-contract' },
    { kind: 'Contracts it accepted or set aside', what: 'pilot-push v2', choice: 'Accepted 03:03', reason: 'nothing was left to settle. It rests on P3, which rests on a NOT FOUND.', unseen: true },
    { kind: 'Contracts it accepted or set aside', what: 'alert-history v1', choice: 'Set aside 03:03', reason: 'striking A2 left it empty.', unseen: true },
  ];
  const BYC = (reason) => ({ by: 'convo', reason, unseen: true });
  const GDISP = {
    D1: { disp: 'adopted', ...BYC('The evidence is a line of code; the change is one row.'), revised: 'change-feed v2 changed R2 and F1.' },
    D2: { disp: 'adopted', ...BYC('It is what the goal asks for, said plainly.'), revised: 'office-alerts v2 changed F2 and R5; pilot-push v2 changed R8.' },
    D3: { disp: 'adopted', ...BYC('The goal rates a wrong port severe.'), revised: 'office-alerts v2 changed R6.' },
    D4: { disp: 'adopted', ...BYC('Q4: a late alert still tells them.'), revised: 'change-feed v2 changed R3.' },
    D5: { disp: 'rejected', ...BYC('The goal says each pilot on shift is told; one device could be the one left at home.') },
    D6: { disp: 'rejected', ...BYC('A2 was struck, so there is no history to grow.') },
  };
  const G = D.AFTER;
  const RAN = { ...G.waiting, feed: { ...G.waiting.feed }, history: { state: 'aside', version: 1, words: 'set aside', go: 'contract-set-aside' } };
  const steel = () => ({ budget: D.BUDGET.closed('READY'), discovery: D.discovery({ at: '02:48', decisions: [{ id: 'Q4', text: 'A change missed while down: sent late. The conversation answered it itself.', answered: true }] }), ledger: { findings: D.disposed(GDISP), frozen: 'frozen 02:56, when closure started', fold: false }, closure: D.closure({ at: '03:01' }), end: 'Both passes are used. The steelman is finished for this design.', endKind: 'ok' });
  const after = (over = {}) => D.design({ idea: GOAL_IDEA, conversation: CONVO, conversationGo: 'goal-running', goal: banner(21, 21, 'ended 03:03, 53 minutes after it started'), stage: 'Build', tone: 'live', pills: [['ran from a goal file · 21 decisions not looked at', 'engine'], ['change-feed is building', 'live']],
    stageWords: { ...D.WORDS, Accept: '3 accepted, 1 set aside, by the conversation', Build: '1 building · 2 wait their turn' }, now: 'The run accepted three contracts and set one aside, at 03:03. change-feed is building. Nothing waits on you; 21 decisions were made for you.',
    decided: DECIDED, contracts: D.list(RAN), contractsNote: '3 accepted · 1 set aside · by the conversation', steelman: steel(), approaches: { ...D.approaches, chosen: 0, by: 'convo', at: '02:29', reason: 'it is the only one of the three that can send a change missed while the watcher was down.' }, questions: QS, research: D.researchAll(), researchNote: '4 returned · 1 blocked',
    log: [{ at: '03:03', by: 'convo', text: 'Accepted office-alerts v3 and pilot-push v2; set alert-history aside.' }, { at: '03:02', by: 'convo', text: 'Accepted change-feed v2. Its epic started.' }, { at: '03:01', text: 'The steelman’s closure returned: ready.' }], logMore: '19', ...over });
  const readConvo = { title: TITLE, items: RUNNING.slice(0, 2).concat([self('Accepted change-feed v2 itself.', 'nothing was left to settle'), self('Accepted office-alerts v3 and pilot-push v2 itself; set alert-history aside.', 'A2 was struck, which left it empty'), { k: 'reply', at: '03:03', md: ['The run is finished. Three contracts are accepted and one is set aside. I made 21 decisions for you; each is on the design with my reason, under “Decided without you”.'] }]),
    work: work({ grid: ['live', 'quiet', 'quiet', 'draft'], state: 'ran from a goal file', epics: [D.EPICS.feedBuilding, D.EPICS.officeWaiting, { slug: 'pilot-push', state: 'waits for change-feed to release', gauge: { done: 0, started: 0, total: 0, tone: '' }, go: 'design-epics-waiting' }] }), here: D.SLUG, dock: D.DOCK.done('03:03') };

  goal('goal-read-after', 'A goal-file run, read afterwards', 'The design opens with what happened: it ran from a goal file, nobody was asked, and how many decisions were made for you. “Decided without you” lists every one by kind: the questions it answered, the assumptions it made, the findings it decided, the added rows it kept or struck, the contracts it accepted. Each has its choice and its reason and leads to its row. A dot marks the ones you have not looked at, and the count falls as you do.', () => ({
    convo: readConvo, tone: 'live', record: () => O.designPage(after()),
  }), { differs: ['On touch each decision stacks: what, then the choice and its reason.'] });
  goal('goal-ledger', 'The ledger of a goal-file run', 'No finding stays open in a goal-file run. Each disposition is the conversation’s, in the engine’s colour, with its reason under it, and wears the dot until you have looked.', () => ({
    convo: readConvo, tone: 'live', record: () => O.designPage(after({ scrollTo: '#steelman' })),
  }));
  const office = () => D.contract('office', { state: 'accepted', pill: 'accepted', pillWords: 'accepted by the conversation · frozen at v3', version: 3, open: 0, record: 'v3 accepted 03:03 · first proposed 02:41', acceptedBy: 'convo', acceptedWords: 'Nothing was left to settle. Step 2 cannot be undone, and the goal file asks for it by name.', epic: 'waits for change-feed to release',
    intentBy: 'convo', intent: 'Tell the harbour office when a published tide table changes, and say what changed.',
    versions: [{ n: 3, at: '02:58', by: CONVO, what: `${O.idc('Q3')} answered by the conversation: every change. ${O.idc('A1')} kept by the conversation.`, read: 'closure', newest: true }, { n: 2, at: '02:52', by: CONVO, what: `${O.idc('F2')}, ${O.idc('R5')}, ${O.idc('R6')} (from ${O.idc('D2')}, ${O.idc('D3')}).`, read: 'closure' }, { n: 1, at: '02:41', by: CONVO, what: '<span class="ink-2">First proposed.</span>', read: 'discovery' }],
    questions: [QS[2]] },
  { F2: { changed: 2, from: ['D2'] }, F3: { from: ['Q2'], convo: true }, F6: { convo: true }, R5: { changed: 2, from: ['D2'] }, R6: { changed: 2, from: ['D3'] }, R4: { from: ['Q3'], convo: true },
    A1: { state: 'kept', by: 'convo', reason: 'The goal says the office must be told; 2 of 100 test sends were dropped.' }, P2: { convo: true, reason: 'Measured over 100 test sends; if it is wrong the sends queue and nothing is lost.' } });
  goal('goal-contract', 'A contract a goal-file run accepted', 'A contract the conversation accepted for you says so at its top, on its decision line and on its bar. Inside, every row it decided wears “decided by the conversation”: the rating it gave, the question it answered and the row that answer shaped, the added row it kept, the assumption it made. Each has its reason under it. “Read these first” counts them.', () => ({
    convo: { ...readConvo, here: 'office-alerts' }, tone: '', label: 'contract',
    record: () => O.contractPage(office(), { design: D.band(RAN, 'ran from a goal file · 3 accepted, 1 set aside', ''), goal: { file: FILE, n: 6, unseen: 6, ended: 'in this contract', go: 'goal-read-after' },
      readFirst: [{ icon: 'agent', text: '6 decisions the conversation made for you in this contract', ids: ['Q3', 'A1', 'F3', 'F6', 'P2'], tone: 'engine' }, { icon: 'warn', text: 'Step 2 cannot be undone, and it was accepted without you', ids: [], tone: 'bad' }],
      bar: { state: 'accepted', version: 3, by: 'convo', at: '03:03', epicWords: 'Open its epic' } }),
  }));
})();
