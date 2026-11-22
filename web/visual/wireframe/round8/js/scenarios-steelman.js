// Round 8 wireframe: the steelman. The Director runs both passes by itself: discovery when the drafts are whole,
// closure after it has revised them. It adopts every finding that only needs the text changed and brings him the
// choices, in the conversation, with its recommendation. The design's pane shows the passes while they run, what came
// back, and the ledger with who decided each finding. Nothing on it starts a pass.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const steel = D.reg('The steelman');

  const DRAFTED = { feed: { state: 'drafting', words: 'drafted' }, office: { state: 'drafting', words: 'drafted' }, pilots: { state: 'drafting', words: 'drafted' }, history: { state: 'drafting', words: 'drafted' } };
  const REST = () => ({ approaches: D.CHOSEN, research: D.researchAll(), researchNote: '4 returned · 1 blocked' });
  const base = (over = {}) => D.design({ stage: 'Steelman', contracts: D.list(DRAFTED), contractsNote: '4 drafted', questions: D.QS.answered(), ...REST(), log: D.log('start', 'q124', 'approach', 'split'), scrollTo: '#steelman', ...over });
  const work = (o) => D.work({ grid: ['draft', 'draft', 'draft', 'draft'], ...o });
  const stepLine = (clock) => ({ k: 'tools', list: [{ name: 'design_steelman', arg: 'discovery · the four drafts', status: 'running', clock }] });

  // ---------- discovery ----------

  steel('steelman-running', 'Discovery, running by itself', 'PROCESS.md 6 · correction 4 [C L2230 63c9ab18]',
    'When the drafts are whole the Director starts discovery and says so; it does not ask. The pass is visible while it runs: on the design’s tile, in the stage strip, and in the budget, with exactly what it is reading and for how long. He once could not tell whether it was running [T L748]. There is no Run button anywhere.', () => ({
      convo: { items: D.talk('split', 3).concat([stepLine('3:12')]), work: work({ live: true, state: 'steelman: discovery running' }), here: D.SLUG, dock: D.DOCK.working('design_steelman', 'discovery · the four drafts', '3:12') },
      record: () => O.designPage(base({ tone: 'live', pills: [['steelman: discovery · 3:12', 'live']], stageWords: D.words('Steelman', 'discovery running · 3:12'), now: 'The steelman’s discovery is reading the four drafts as one design. The Director started it when the drafts were whole.', steelman: D.steel.running() })),
    }));

  const retConvo = { items: D.talk('steelman', 3), work: work({ state: '2 decisions for you', asks: [{ name: D.SLUG, icon: 'steel', asks: 'the steelman is back: 2 decisions, answer by number', act: 'Open', go: 'steelman-returned' }] }), here: D.SLUG, dock: D.DOCK.waiting };
  const returned = (over = {}) => base({ tone: 'attention', pills: [['steelman: needs your decision', 'attention']], stageWords: D.words('Steelman', '6 findings · 4 handled · 2 are yours'),
    now: 'Discovery returned six findings. The Director adopted three that only need the text changed and deferred one. Two are choices, and it asked you both in the conversation.',
    needs: [{ icon: 'question', ids: ['Q5', 'Q6'], text: 'two choices the steelman raised, asked in the conversation at 14:20 with a recommendation each', act: 'Answer there', go: 'steelman-returned' }],
    steelman: D.steel.returned(), steelmanAttention: true, steelmanNote: 'discovery used · 2 findings wait on you', questions: D.QS.steel(), log: D.log('start', 'q124', 'approach', 'split', 'discovery', 'd1236'), ...over });
  steel('steelman-returned', 'Discovery returns: the Director sorts it and brings two choices', 'PROCESS.md 6',
    'The Director adopts every finding that needs only the text changed, and brings him the choices, numbered, its recommendation first, in the conversation: “Reply ‘agreed’ or change either by number.” The ledger shows all six with who decided each: four say the Director, in its colour, with its reason; two wait on a question and say where it was asked. The strongest case for the design and the strongest alternative are above the ledger.', () => ({
      convo: retConvo, record: () => O.designPage(returned()),
    }));
  steel('steelman-decided', 'He decides both in one message', 'PROCESS.md 6 · correction 4 [C L2230 63c9ab18]',
    '“1. Send it late. 2. Both, they asked for that.” The Director records both answers and the two dispositions that follow from them: D4 adopted, D5 rejected. Each says you, with the line it was taken from. The drafts are being revised, and closure will run by itself.', () => ({
      convo: { items: D.talk('decided', 4), work: D.work({ grid: ['live', 'live', 'live', 'live'], live: true, state: 'revising the drafts' }), here: D.SLUG, dock: D.DOCK.working('contract_revise', 'change-feed · R3', '0:09') },
      record: () => O.designPage(base({ tone: 'live', pills: [['revising after discovery', 'live']], stageWords: D.words('Steelman', '6 findings · all decided'), now: 'Every finding has its disposition: four by the Director, two by you. The Director is revising the drafts.',
        contracts: D.list(D.REVISING), contractsNote: '4 being revised', steelman: D.steel.decided(), steelmanNote: 'discovery used · closure left', questions: D.QS.decided(), log: D.log('start', 'q124', 'approach', 'split', 'discovery', 'd1236', 'q56') })),
    }));
  const formed = () => { const s = D.steel.returned(); s.ledger.findings = s.ledger.findings.map((f) => (f.id === 'D5' ? { ...f, form: 'reject', draft: 'They asked for both devices.' } : f)); return s; };
  steel('finding-on-page', 'The second way: a finding decided on the page', 'agreed [C L310], [C L580 queued] · ranked second by correction 4 [C L2230 63c9ab18]',
    'A finding can be decided where it is read: adopt, reject with a reason, or defer with the boundary that reopens it. The reason is his words, as a reply would be, and the Director is told. It is the second way: the control is quiet, and the first is still a line in the conversation.', () => ({
      convo: retConvo, record: () => O.designPage(returned({ steelman: formed(), scrollTo: '#D5' })),
    }));
  steel('steelman-ready', 'Discovery finds nothing', 'PROCESS.md 6 (verdict ready, 86 logs)',
    'A ready discovery has no findings, so closure has nothing to check and is not used. The Director proposes the contracts and says so. The case for the design and the alternative are still there to read.', () => ({
      convo: { items: D.talk('split', 2).concat([{ k: 'design', v: 'steelman', label: 'Steelman', text: 'Discovery returned: ready.', more: 'no findings', slug: D.SLUG, go: 'steelman-ready' }, { k: 'reply', at: '14:20', md: ['The steelman found nothing to change. Closure has nothing to check, so I am proposing all four now.'] }]), work: work({ live: true, state: 'proposing' }), here: D.SLUG, dock: D.DOCK.working('contract_propose', 'change-feed', '0:02') },
      record: () => O.designPage(base({ tone: 'ok', pills: [['steelman: ready', 'ok']], stageWords: D.words('Steelman', 'ready · no findings'), now: 'Discovery found nothing to change. The Director is proposing the four contracts.',
        steelman: { budget: { discovery: { state: 'used', at: '14:20', verdict: 'READY' }, closure: { state: 'unused', why: 'not used: nothing to check' } }, discovery: D.discovery({ verdict: 'READY' }) }, log: D.log('start', 'q124', 'approach', 'split') })),
    }));
  const reviseOnly = () => D.disposed(D.DIRECTOR_ONLY).filter((f) => f.disp);
  steel('steelman-revise', 'Discovery asks only for revisions', 'PROCESS.md 6 [D2 L5155], [S L1337]',
    'When every finding only needs the text changed, nothing reaches him as a question. The Director adopts them, says what it changed, and goes on. The ledger still shows each finding with the Director’s name and reason, so what was decided for him can be read later.', () => ({
      convo: { items: D.talk('split', 2).concat([{ k: 'design', v: 'steelman', label: 'Steelman', text: 'Discovery returned: revise.', more: '4 findings · none is a choice', slug: D.SLUG, go: 'steelman-revise' }, { k: 'reply', at: '14:20', md: ['The steelman is back with four findings, and none is a choice. I am adopting three from the code (D1 to D3) and deferring one that would add a row nobody asked for (D6). Revising now; closure runs after.'] }]), work: D.work({ grid: ['live', 'live', 'live', 'live'], live: true, state: 'revising the drafts' }), here: D.SLUG, dock: D.DOCK.working('contract_revise', 'change-feed · R2', '0:06') },
      record: () => O.designPage(base({ tone: 'live', pills: [['revising after discovery', 'live']], stageWords: D.words('Steelman', '4 findings · all handled by the Director'), now: 'Discovery asked only for revisions. The Director adopted three findings and deferred one; nothing waits on you.',
        contracts: D.list(D.REVISING), contractsNote: '4 being revised', steelman: { budget: D.BUDGET.discovered('REVISE'), discovery: D.discovery({ verdict: 'REVISE' }), ledger: { findings: reviseOnly() } }, log: D.log('start', 'q124', 'approach', 'split', 'd1236') })),
    }));
  steel('steelman-blocked', 'Discovery comes back blocked', 'PROCESS.md 6 (verdict blocked, 1 log)',
    'A blocked pass examined nothing, so it did not use the budget: the cell is red and says one is still left. What it was blocked on is said in a sentence. The Director writes the missing part and runs discovery again by itself; he is told, and asked nothing.', () => ({
      convo: { items: D.talk('split', 2).concat([{ k: 'design', v: 'steelman', label: 'Steelman', text: 'Discovery came back blocked.', more: 'pilot-push has no release steps', slug: D.SLUG, go: 'steelman-blocked' }, { k: 'reply', at: '14:11', md: ['The steelman would not read the drafts: pilot-push says nothing about what leaves this machine. That is my omission. I am writing its release steps and will run discovery again; the pass was not used.'] }]), work: work({ live: true, state: 'writing what the steelman needs' }), here: D.SLUG, dock: D.DOCK.working('contract_row', 'pilot-push · step 1', '0:04') },
      record: () => O.designPage(base({ tone: 'live', pills: [['steelman: blocked', 'bad'], ['the Director is fixing it', 'live']], stageWords: D.words('Steelman', 'blocked · the pass is still left'), now: 'Discovery came back blocked: pilot-push has no release steps. The Director is writing them and runs discovery again.',
        steelman: { budget: { discovery: { state: 'blocked', at: '14:11' }, closure: { state: 'left' } }, discovery: { state: 'used', verdict: 'BLOCKED', at: '14:11', read: D.READ1, blockedOn: 'pilot-push has no rows under “What leaves this machine or can’t be undone”.', again: 'The Director is writing them and runs discovery again.' } } })),
    }));

  // ---------- closure ----------

  const cbase = (over = {}) => D.design({ stage: 'Closure', contracts: D.list(D.REVISING), contractsNote: '4 revised', questions: D.QS.decided(), ...REST(), log: D.log('start', 'q124', 'approach', 'split', 'discovery', 'd1236', 'q56'), scrollTo: '#steelman', ...over });
  const REVISED = { feed: { state: 'drafting', words: 'revised' }, office: { state: 'drafting', words: 'revised' }, pilots: { state: 'drafting', words: 'revised' }, history: { state: 'drafting', words: 'revised' } };
  steel('closure-running', 'Closure, running on the frozen ledger', 'PROCESS.md 6 [T L720] · correction 4 [C L2230 63c9ab18]',
    'The Director starts the one closure pass when the drafts are revised. From then the ledger is frozen: every finding shows a lock and no control, and the line says when and why. Closure reads the revised drafts and the ledger, and nothing else.', () => ({
      convo: { items: D.talk('decided', 2).concat([{ k: 'tools', list: [{ name: 'design_steelman', arg: 'closure · the revised drafts and the ledger', status: 'running', clock: '2:07' }] }]), work: work({ live: true, state: 'steelman: closure running' }), here: D.SLUG, dock: D.DOCK.working('design_steelman', 'closure · the revised drafts and the ledger', '2:07') },
      record: () => O.designPage(cbase({ tone: 'live', pills: [['steelman: closure · 2:07', 'live']], stageWords: D.words('Closure', 'running · 2:07'), now: 'The steelman’s closure is checking the revisions against the ledger.', contracts: D.list(REVISED), steelman: D.steel.closing(), steelmanNote: 'discovery used · closure running' })),
    }));
  steel('closure-ready', 'Closure comes back ready', 'PROCESS.md 6 · PROCESS.md 7',
    'Every adopted finding is satisfied and the changes raised no concern. Both passes are used. The Director proposes the four contracts next, and its digest of them is the message he reads.', () => ({
      convo: { items: D.talk('closure', 4), work: work({ live: true, state: 'proposing' }), here: D.SLUG, dock: D.DOCK.working('contract_propose', 'change-feed · office-alerts · pilot-push · alert-history', '0:03') },
      record: () => O.designPage(cbase({ tone: 'ok', pills: [['steelman: ready', 'ok']], stageWords: D.words('Closure', 'ready'), now: 'Closure came back ready. The Director is proposing the four contracts.', contracts: D.list(REVISED), steelman: D.steel.done(), steelmanNote: 'discovery and closure used · ready', log: D.log('start', 'q124', 'approach', 'split', 'discovery', 'd1236', 'q56', 'closure') })),
    }));
  const afterClosure = (id, closure, after) => D.closedFindings().map((f) => (f.id === id ? { ...f, closure, after, open: true } : f));
  const pre = () => D.talk('decided', 1).concat([{ k: 'tools', list: [{ name: 'design_steelman', arg: 'closure · the revised drafts and the ledger' }] }]);
  const told = (at, text, more, go, md) => [{ k: 'design', v: 'steelman', label: 'Steelman', text, more, slug: D.SLUG, go }, { k: 'reply', at, md }];
  steel('closure-still-open', 'Closure finds one still open', 'PROCESS.md 6 [T L820 57a363e2]',
    'Closure is the last pass. When it finds an adopted finding still open, the Director revises and tells him the budget is spent: “These were the last revisions; the closure pass doesn’t get a second round.” The finding shows both facts: still open at closure, and revised after it with no pass reading the revision.', () => ({
      convo: { items: pre().concat(told('15:02', 'Closure returned: still open.', 'D3 · 1 of 4 adopted findings', 'closure-still-open', ['Closure found D3 still open: office-alerts R3 named the right test but its command still ran in ./pilotpush. I have fixed the command. These were the last revisions; the closure pass doesn’t get a second round. Proposing all four now.'])), work: work({ live: true, state: 'proposing' }), here: D.SLUG, dock: D.DOCK.working('contract_propose', 'office-alerts', '0:02') },
      record: () => O.designPage(cbase({ tone: 'live', pills: [['closure: still open', ''], ['revised after it', 'live']], stageWords: D.words('Closure', 'still open · revised after'), now: 'Closure found one finding still open. The Director revised it; no pass can read that revision.', contracts: D.list(REVISED),
        steelman: D.steel.done({ budget: D.BUDGET.closed('STILL_OPEN'), ledger: { findings: afterClosure('D3', { state: 'open', text: 'office-alerts R3 names TestPortFromTable, but its command still runs ./pilotpush.' }, { state: 'revised', by: 'director', words: 'The command now runs ./alerts. Revised 15:02; the budget is spent.' }), frozen: 'frozen 14:50, when closure started', fold: true },
          closure: D.closure({ verdict: 'STILL_OPEN', action: 'Make office-alerts R3’s command run on the office’s path.' }), end: 'Both passes are used. One finding was revised after closure, and no pass read that revision.', endKind: '' }), steelmanNote: 'discovery and closure used · 1 revised after closure' })),
    }));
  const CONCERN = { id: 'C1', consequence: 'Sending a missed change late makes one alert per missed table when the watcher starts: after a long outage the office could get forty at once.', evidence: 'change-feed R3 as revised; office-alerts R2', change: 'Late alerts go out as one per port, listing its changed tables.', affects: [{ c: 'change-feed', rows: ['R3'] }, { c: 'office-alerts', rows: ['R2'] }], disp: 'adopted', by: 'director', reason: 'It needs only the text changed.', after: { state: 'revised', by: 'director', words: 'office-alerts R2 revised 15:02; the budget is spent.' } };
  steel('closure-concern', 'A revision raised a new concern', 'PROCESS.md 6 (verdict change-induced concern, 135 logs)',
    'Closure may find that a change made for one finding raised something new. The concern is drawn as a finding of its own, with who handled it. The Director revises and tells him; there is no third pass.', () => ({
      convo: { items: pre().concat(told('15:02', 'Closure returned: a change raised a concern.', 'C1 · late alerts after a long outage', 'closure-concern', ['Closure is satisfied on all four adopted findings, and raised one concern about my own change: sending missed changes late could mean forty alerts at once after a long outage. I have made late alerts one per port. That is the last revision; closure does not get a second round.'])), work: work({ live: true, state: 'proposing' }), here: D.SLUG, dock: D.DOCK.working('contract_propose', 'office-alerts', '0:02') },
      record: () => O.designPage(cbase({ tone: 'live', pills: [['closure: a change raised a concern', ''], ['revised after it', 'live']], stageWords: D.words('Closure', '1 concern · revised after'), now: 'Closure raised one concern about a revision. The Director revised again; no pass can read that revision.', contracts: D.list(REVISED),
        steelman: D.steel.done({ budget: D.BUDGET.closed('CHANGE_INDUCED_CONCERN'), closure: D.closure({ verdict: 'CHANGE_INDUCED_CONCERN', concerns: [CONCERN] }), end: 'Both passes are used. One concern was revised after closure, and no pass read that revision.', endKind: '' }), steelmanNote: 'discovery and closure used · 1 concern' })),
    }));
  steel('closure-blocked', 'Closure comes back blocked', 'PROCESS.md 6 (verdict blocked)',
    'As with discovery: a blocked closure checked nothing, so the pass is still left, the cell is red, and the Director runs it again by itself.', () => ({
      convo: { items: pre().concat(told('14:58', 'Closure came back blocked.', 'the ledger names a finding that does not exist', 'closure-blocked', ['Closure would not run: my ledger named D7, and there are six findings. Corrected. Running closure again; the pass was not used.'])), work: work({ live: true, state: 'steelman: closure running again' }), here: D.SLUG, dock: D.DOCK.working('design_steelman', 'closure · the revised drafts and the ledger', '0:12') },
      record: () => O.designPage(cbase({ tone: 'live', pills: [['closure: blocked', 'bad'], ['running again', 'live']], stageWords: D.words('Closure', 'blocked · the pass is still left'), now: 'Closure came back blocked on the ledger. The Director corrected it and is running closure again.', contracts: D.list(REVISED),
        steelman: { budget: { discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'blocked', at: '14:58' } }, discovery: D.discovery(), ledger: { findings: D.disposed(D.DISPOSED), frozen: 'frozen 14:50, when closure started', fold: true }, closure: { state: 'used', verdict: 'BLOCKED', at: '14:58', read: D.READ2, blockedOn: 'the ledger names D7, and discovery returned six findings.' } }, steelmanNote: 'discovery used · closure still left' })),
    }));
  steel('closure-skipped', 'The Director skips closure', 'PROCESS.md 6 [G L2349 ff8fd8a3]',
    'Closure is the Director’s call. When nothing was left open it does not spend the pass, and says so. The budget’s second cell is locked with the reason, so a contract proposed without a closure never looks like one that had it.', () => ({
      convo: { items: D.talk('split', 1).concat(told('14:31', 'Closure skipped.', 'nothing was left open', 'closure-skipped', ['All four findings are adopted and revised, and none was a choice. I’m skipping the closure call rather than spending one on a ledger with nothing open. Proposing all four now.'])), work: work({ live: true, state: 'proposing' }), here: D.SLUG, dock: D.DOCK.working('contract_propose', 'change-feed', '0:02') },
      record: () => O.designPage(base({ stage: 'Closure', tone: 'live', pills: [['closure: skipped', '']], stageWords: D.words('Closure', 'skipped by the Director'), now: 'The Director skipped closure: nothing was left open. It is proposing the four contracts.', contracts: D.list(REVISED), contractsNote: '4 revised',
        steelman: { budget: D.BUDGET.skipped, discovery: D.discovery({ verdict: 'REVISE' }), ledger: { findings: reviseOnly(), frozen: 'frozen 14:31, when the Director skipped closure', fold: true }, end: 'Closure was skipped by the Director: “nothing was left open”. No pass read the revisions.' }, steelmanNote: 'discovery used · closure skipped', log: D.log('start', 'q124', 'approach', 'split', 'd1236') })),
    }));
  steel('closure-accepted-risk', 'A finding left open, accepted as a risk', 'PROCESS.md 6 (twelve logs record an accepted risk)',
    'Sometimes what closure leaves open is not worth another revision. The Director accepts it as a risk, with its reason, and tells him. The finding says so in words and names the Director; the contract it touches is proposed as it stands.', () => ({
      convo: { items: pre().concat(told('15:02', 'Closure returned: still open.', 'D2 · accepted as a risk', 'closure-accepted-risk', ['Closure still reads D2 as open: it wants “per channel” said in pilot-push’s title as well as in R1. The requirement is the part that is tested, so I am accepting that as a risk and not revising again. Tell me if you want the title changed. Proposing all four now.'])), work: work({ live: true, state: 'proposing' }), here: D.SLUG, dock: D.DOCK.working('contract_propose', 'pilot-push', '0:02') },
      record: () => O.designPage(cbase({ tone: 'live', pills: [['closure: still open', ''], ['1 accepted risk', '']], stageWords: D.words('Closure', 'still open · 1 accepted risk'), now: 'Closure left one finding open. The Director accepted it as a risk and told you why.', contracts: D.list(REVISED),
        steelman: D.steel.done({ budget: D.BUDGET.closed('STILL_OPEN'), ledger: { findings: afterClosure('D2', { state: 'open', text: 'pilot-push’s title does not say “per channel”; R1 does.' }, { state: 'risk', by: 'director', words: 'The requirement is what is tested; the title is not. Told you 15:02.' }), frozen: 'frozen 14:50, when closure started', fold: true },
          closure: D.closure({ verdict: 'STILL_OPEN', action: 'Say “per channel” in pilot-push’s title.' }), end: 'Both passes are used. One finding is accepted as a risk by the Director.', endKind: '' }), steelmanNote: 'discovery and closure used · 1 accepted risk' })),
    }));
})();
