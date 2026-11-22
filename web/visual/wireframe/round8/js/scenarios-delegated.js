// Round 8 wireframe: delegated work. He hands the contract stage to the Director with a principle to decide by, in a
// message, and reads what was done afterwards as the Director's report. There is no "goal file" to run: that was the
// Director's own brief to a sub-agent. What the record must do is show his words of delegation and mark every decision
// made under them as the Director's.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const del = D.reg('Delegated work');
  const E = D.EPICS;

  const WORDS = 'I’m going to bed. Decide the steelman’s findings the way I would: nobody is ever sent to a wrong port, and nothing wakes a pilot who is off shift. Accept the contracts and start the epics. Hold anything you are not sure of for the morning.';
  const SAID = [
    { k: 'you', at: '13:58', text: [WORDS] },
    { k: 'tools', list: [{ name: 'design_delegate', arg: 'tide-alerts · findings, decisions, added rows, acceptance · “I’m going to bed. Decide the steelman’s findings the way I would…”' }] },
    { k: 'design', v: 'delegated', label: 'Delegated', text: 'You handed this design’s decisions to the Director.', more: 'in your words, 13:58', slug: D.SLUG, go: 'delegated-told' },
    { k: 'reply', at: '13:58', md: ['Understood. I’ll decide toward no wrong port and no woken pilot, accept what comes back ready, start the epics, and hold for you anything I am not sure of. Every decision I make will carry my name and its reason.'] },
  ];
  const DRAFTED = { feed: { state: 'drafting', words: 'drafted' }, office: { state: 'drafting', words: 'drafted' }, pilots: { state: 'drafting', words: 'drafted' }, history: { state: 'drafting', words: 'drafted' } };
  del('delegated-told', 'He hands the decisions to the Director', 'PROCESS.md 9 [D1 L2387 e7779681], [N L1300], [H L25432 queued] · correction 2 [C L2230 63c9ab18]',
    'Delegation is a message: what to decide, and the principle to decide by. The Director records it with a tool, and from then the design carries his words at its top, quoted, with when he said them. Nothing else changes: the same passes run, the same record is kept. There is no mode to enter and no file to run.', () => ({
      convo: { items: D.talk('split', 1).concat(SAID), work: D.work({ grid: ['draft', 'draft', 'draft', 'draft'], live: true, state: 'steelman: discovery running' }), here: D.SLUG, dock: D.DOCK.working('design_steelman', 'discovery · the four drafts', '0:20') },
      record: () => O.designPage(D.design({ stage: 'Steelman', tone: 'live', pills: [['decisions delegated', 'engine'], ['steelman: discovery · 0:20', 'live']], stageWords: D.words('Steelman', 'discovery running'),
        delegated: { words: WORDS, at: '13:58', did: 'Nothing is decided under it yet. The steelman’s discovery is running.' },
        now: 'You handed this design’s decisions to the Director at 13:58. Discovery is reading the four drafts.', contracts: D.list(DRAFTED), contractsNote: '4 drafted', steelman: D.steel.running(), approaches: D.CHOSEN, questions: D.QS.answered(), research: D.researchAll(), researchNote: '4 returned · 1 blocked',
        log: [{ at: '13:58', by: 'you', text: 'Delegated this design’s decisions to the Director.', reason: WORDS }, ...D.log('start', 'q124', 'approach', 'split')] })),
    }));

  // What the Director decided overnight, each with its reason.
  const DQ = { Q3: D.answered(D.Q.Q3, 'The next two days only', 'director', { at: '14:22', reason: 'The office plans two days out, and fewer alerts is the stabler choice.' }),
    Q5: D.answered(D.Q.Q5, 'Send it late, marked late', 'director', { at: '14:22', reason: 'A late alert still stops a berth planned from the old table.' }),
    Q6: D.answered(D.Q.Q6, 'The device used last', 'director', { at: '14:22', reason: 'You said nothing wakes a pilot who is off shift; a tablet at home is that.' }) };
  const LEDGER = { ...D.DIRECTOR_ONLY, D4: { disp: 'adopted', by: 'director', at: '14:22', reason: 'Decided under your words of 13:58: a missed change is sent late, marked late.', revised: 'change-feed R3 changed; office-alerts R1 changed.' },
    D5: { disp: 'adopted', by: 'director', at: '14:22', reason: 'Decided under your words of 13:58: “nothing wakes a pilot who is off shift”. One push per pilot, to the device used last.', revised: 'pilot-push R1 changed.' } };
  const ACC = (at) => ({ acceptedBy: 'director', acceptedAt: at, acceptedWords: 'for you, under your words of 13:58: “Accept the contracts and start the epics.”' });
  const STATES = {
    feed: { ...D.AFTER.running.feed },
    office: { ...D.AFTER.running.office, version: 1, go: 'delegated-contract' },
    pilots: { ...D.AFTER.running.pilots },
    history: { state: 'proposed', version: 1, blocker: '1 added row waits for you', go: 'history-added-row' },
  };
  const DECIDED = [
    { kind: 'Questions it settled', id: 'Q3', what: 'Every change, or only the next two days?', c: 'office-alerts', choice: 'The next two days only', reason: DQ.Q3.reason, go: 'delegated-contract' },
    { kind: 'Questions it settled', id: 'Q5', what: 'A change missed while down: send it late, or report it?', c: 'change-feed', choice: 'Send it late, marked late', reason: DQ.Q5.reason, go: 'delegated-ledger' },
    { kind: 'Questions it settled', id: 'Q6', what: 'Two devices: both, or the one used last?', c: 'pilot-push', choice: 'The device used last', reason: DQ.Q6.reason, go: 'delegated-ledger' },
    { kind: 'Findings it decided', id: 'D4', what: 'A missed change is recorded, and nothing says whether it is sent.', choice: 'Adopted', reason: 'Follows from Q5.', go: 'delegated-ledger' },
    { kind: 'Findings it decided', id: 'D5', what: 'A pilot with two devices gets the change twice.', choice: 'Adopted', reason: 'Follows from Q6.', go: 'delegated-ledger' },
    { kind: 'Added rows it kept or struck', id: 'A1', what: 'Retry a failed send three times.', c: 'office-alerts', choice: 'Kept', reason: 'A dropped send would lose an alert, and it costs one file.', go: 'delegated-contract' },
    { kind: 'Contracts it accepted or set aside', what: 'change-feed v1', choice: 'Accepted 15:04', reason: 'Closure was ready and nothing was left.', go: 'delegated-contract' },
    { kind: 'Contracts it accepted or set aside', what: 'office-alerts v1', choice: 'Accepted 15:08', reason: 'Closure was ready; its one decision and its added row are above.', go: 'delegated-contract' },
    { kind: 'Contracts it accepted or set aside', what: 'pilot-push v1', choice: 'Accepted 15:08', reason: 'Closure was ready. It rests on the rota service, which research could not see.', go: 'delegated-contract' },
  ];
  const REPORT = [
    { k: 'reply', at: '15:10', md: ['Three contracts are written and accepted on your behalf, with every steelman finding decided toward no wrong port and no woken pilot. alert-history waits on one row for you.',
      { ul: ['**Running:** change-feed (building).', '**Queued:** office-alerts and pilot-push start when change-feed releases.', '**Needs you:** one row in alert-history traces to nothing you said: failed sends are listed as well as sent ones. I was not sure you would want it, so alert-history waits until you keep or strike that row.', '**Decided for you:** three questions, two findings that were choices, one added row. The one you might have gone the other way on: a pilot with two devices now gets one push, on the device used last, because you said nothing wakes a pilot off shift.', '**Problems found:** pilot-push rests on the rota service, which research could not see in this repository.'] },
      'Each of these is in the design under “Decided for you”, with my reason.'] },
    { k: 'epicevent', v: 'release', text: 'Released v0.47.0. office-alerts and pilot-push have started.', slug: 'change-feed', rim: E.feedReleased.rim, go: 'design-epics-running' },
  ];
  const afterConvo = (here) => ({ items: REPORT, work: D.work({ grid: D.grid(STATES), state: '3 accepted for you · 1 waits on a row', asks: [{ name: D.SLUG, asks: 'alert-history: keep or strike its one added row', act: 'Open', go: 'delegated-read-after' }], epics: [E.feedReleased, E.officeBuilding, E.pilotsBuilding] }), here, dock: D.DOCK.done('15:58') });
  const DEL = { words: WORDS, at: '13:58', did: 'Under it the Director settled three questions, decided two findings that were choices, kept one added row and accepted three contracts. alert-history waits on one added row for you.', go: 'delegated-read-after' };
  const after = (over = {}) => D.design({ stage: 'done', tone: 'attention', pills: [['3 accepted for you', 'engine'], ['1 waits on a row for you', 'attention']], stageWords: D.words('done', '', { Questions: '6 settled · 3 by the Director', Steelman: '6 findings · all decided by the Director', Proposed: '3 accepted for you · 1 waits on a row' }),
    delegated: DEL, now: 'The Director accepted three contracts for you and held one. change-feed has released; office-alerts and pilot-push are building.',
    needs: [{ icon: 'plus', ids: ['A1'], text: '**alert-history**: one added row, failed sends listed too. Keep it or strike it', act: 'Decide', go: 'history-added-row' }],
    decided: DECIDED, contractsName: 'Contracts and their epics', contracts: D.list(STATES), contractsNote: '3 accepted for you · 1 waits on a row',
    steelman: D.steel.done({ ledger: { findings: D.disposed(LEDGER).map((f) => (f.disp === 'adopted' ? { ...f, closure: { state: 'satisfied', text: 'Checked against the revised drafts.' } } : f)), frozen: 'frozen 14:50, when closure started', fold: true } }), steelmanNote: 'discovery and closure used · ready',
    approaches: D.CHOSEN, questions: [DQ.Q3, DQ.Q5, DQ.Q6, D.SETTLED.Q1(), D.SETTLED.Q2(), D.SETTLED.Q4()], research: D.researchAll(), researchNote: '4 returned · 1 blocked',
    log: [{ at: '15:08', by: 'director', text: 'Accepted office-alerts v1 and pilot-push v1 for you.', reason: 'Under your words of 13:58.' }, { at: '15:04', by: 'director', text: 'Accepted change-feed v1 for you.', reason: 'Under your words of 13:58.' }, { at: '15:03', by: 'director', text: 'Held alert-history for you.', reason: 'Nobody asked for it, and you said to hold what I am not sure of.' }, { at: '14:22', by: 'director', text: 'Settled **Q3**, **Q5** and **Q6**; so **D4** and **D5** are adopted.', reason: 'Under your words of 13:58.' }, { at: '13:58', by: 'you', text: 'Delegated this design’s decisions to the Director.', reason: WORDS }], logMore: '5', ...over });
  del('delegated-read-after', 'Reading afterwards what was decided for him', 'PROCESS.md 9 [D1 L3222 73551a9c], [D1 L3227], [D2 L3982] · correction 2 [C L2230 63c9ab18]',
    'He reads the result as the Director’s report in the conversation: what runs, what is queued, what needs him, what it decided for him, what problems it found. The design says the same from the record. His words of delegation head it; “Decided for you” lists every decision made under them by kind, each with what was chosen and the Director’s reason, and each leads to the row it touched. Every such decision says the Director, in the engine’s colour, wherever it appears. None is ever recorded as his [D2 L3982].', () => ({
      convo: afterConvo(D.SLUG), record: () => O.designPage(after()),
    }));
  const officeDel = () => D.contract('office', { state: 'accepted', version: 1, pillWords: 'accepted for you · v1 · its epic is building', open: 0, record: 'v1 · accepted 15:08', ...ACC('15:08'), epic: 'building · 1 of 4 proven', epicGo: 'epic-from-design', versions: D.VERS1(), questions: [DQ.Q3] },
    { R1: { text: 'A changed table for the next two days alerts the office within a minute.' }, A1: { state: 'kept', by: 'director', at: '14:58', reason: 'A dropped send would lose an alert, and it costs one file.' } });
  del('delegated-contract', 'A contract accepted for him', 'PROCESS.md 9 (Hookshot-0440738/longshot-port/decisions.md:1) · correction 2 [C L2230 63c9ab18]',
    'A contract the Director accepted under his delegation says so in three places: the banner at its top with his words, the record line, and the foot. Inside it, the decision it settled and the added row it kept each carry the Director’s name and reason where his own words would be. It is otherwise the same contract, with the same view of the work.', () => ({
      convo: afterConvo('office-alerts'),
      record: () => O.contractPage(officeDel(), { design: D.band(STATES, '3 accepted for you · 1 waits on a row', 'alert-history waits on one added row for you'), delegated: { ...DEL, did: 'Under it the Director settled Q3, kept A1 and accepted this contract at 15:08.' }, work: D.workOffice(), bar: { state: 'accepted', version: 1, by: 'director', at: '15:08', words: 'For you, under your words of 13:58.', epicGo: 'epic-from-design' } }),
    }));
  del('delegated-ledger', 'The ledger, when the Director decided all of it', 'PROCESS.md 6 (980 adopted, 26 rejected, 17 deferred) · PROCESS.md 9',
    'Under delegation the two findings that were choices are the Director’s too. Each says which of his words it was decided under. The ledger is frozen, so nothing here can be changed; what he can do is say so in the conversation, and the Director amends the contract as a new version.', () => ({
      convo: afterConvo(D.SLUG), record: () => O.designPage(after({ scrollTo: '#D4', steelman: D.steel.done({ ledger: { findings: D.disposed(LEDGER).map((f) => (f.id === 'D4' || f.id === 'D5' ? { ...f, open: true, closure: { state: 'satisfied', text: 'Checked against the revised drafts.' } } : f)), frozen: 'frozen 14:50, when closure started' } }) })),
    }));
})();
