// Round 8 wireframe: a contract. Read in its design's pane with the conversation in the middle; every decision on it
// is made by saying so in the conversation, and the controls on the page are the second way. Accepted on its own, in
// the conversation or here.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const con = D.reg('A contract');
  const S = D.SETTLED;

  const band = (states = D.PROPOSED) => D.band(states, 'proposed · 0 of 4 accepted', 'each contract has something for you');
  const convo = (here, over = {}) => D.propConvo({ here, ...over });
  const closedBar = (left = D.OFFICE_LEFT) => ({ state: 'closed', left, name: 'office-alerts', version: 1 });
  const page = (c, o = {}) => O.contractPage(c, { design: band(o.states), ...o });

  // ---------- reading it ----------

  con('contract-proposed', 'A proposed contract', 'PROCESS.md 7 · round 6 flows.md 7 · agreed [C L1925], [C L1976]',
    'The contract is the document he approved: one page, headings that are questions, tables, plain words. The line under its name says what is approved, the level of care and the row that set it, how many decisions are open and its length. What is his to settle is in attention where it stands in the document: one added row, the steps that cannot be undone, one decision with its own box. There is no list of rows to read first and no mark on a line for where it came from: he turned both down [G L2169]. The foot says what is left.', () => ({
      convo: convo('office-alerts'), record: () => page(D.office(), { bar: closedBar(), unread: true }),
    }), { differs: ['On touch the foot’s bar adds Talk about it, which opens the conversation with this contract as what the message is about.'] });
  con('contract-versions', 'A contract’s versions', 'round 6 flows.md 7',
    'Every change is a version with its time, who wrote it, what changed, and which steelman pass read it. A version no pass read says so. Rows a version changed carry its number.', () => ({
      convo: convo('office-alerts', { items: D.talk('q3', 4) }), record: () => page(D.office2(), { versions: true, bar: closedBar(['1 added row (A1)', 'read “can’t be undone”']), unread: true }),
    }));
  con('contract-revising', 'A contract while the Director revises it', 'PROCESS.md 3 · round 6 flows.md 7',
    'He said “Two days then.” and the Director is writing v2. The row being changed is dashed and says so; Accept is closed until v2 is proposed, so nothing is ever accepted that is about to change.', () => ({
      convo: convo('office-alerts', { items: D.talk('q3', 3).slice(0, 2), work: D.work({ grid: ['attention', 'live', 'attention', 'attention'], live: true, state: 'revising office-alerts' }), dock: D.DOCK.working('contract_revise', 'office-alerts v2 · R1', '0:03') }),
      record: () => page(D.office({ state: 'revising', questions: [S.Q3()], open: 0 }, { R1: { pending: 'changing' } }), { states: { ...D.PROPOSED, office: { state: 'revising', version: 1, go: 'contract-revising' } }, bar: { state: 'revising', version: 1 } }),
    }));
  const RATED = { F2: { ratedBy: { who: 'you', at: '13:21', words: '1. Agreed. A wrong port is as bad as it gets.' } } };
  con('contract-failures', 'What could go wrong, and how much we care', 'PROCESS.md 7 [G L2270], [G L2169] · PROCESS.md 3',
    'Risk is a table, in English, as he asked: what could happen, how bad it would be, what is done about it. The worst row sets the level of care, and the row that set it says who rated it and in what words. The rating was his answer to the Director’s first question.', () => ({
      convo: convo('office-alerts'), record: () => page(D.office({}, RATED), { bar: closedBar(), unread: true, scrollTo: '[aria-label^="What could go wrong"]' }),
    }));
  const pilots = (over = {}) => D.contract('pilots', { state: 'proposed', version: 1, age: '6m', open: 0, record: 'v1 · proposed 15:03, after the steelman’s closure', versions: D.VERS1(), questions: [S.Q6()], ...over });
  con('contract-assumptions', 'What it assumes, and what research could not see', 'PROCESS.md 2 · PROCESS.md 7',
    'An assumption says what happens if it is wrong, and whether what he asked for survives. pilot-push rests on a rota service research could not find in this repository; the row says so in words, and that if it is wrong this contract stops and the office’s alerts are untouched.', () => ({
      convo: convo('pilot-push'), record: () => page(pilots(), { bar: { state: 'closed', left: ['read “can’t be undone”'], name: 'pilot-push', version: 1 }, unread: true, scrollTo: '[aria-label="What I’m assuming"]' }),
    }));

  // ---------- deciding ----------

  con('contract-decisions', 'A decision the contract needs', 'PROCESS.md 3 · owner’s feedback [C L2290 d4bc3c81]',
    'A decision is a question of the design that this contract carries, so it is the same thread here: the question, its options, what he asked about it and what the Director answered, and its own box with Accept. He is typing his answer in it.', () => ({
      convo: convo('office-alerts'), record: () => page(D.office({ questions: [{ ...D.Q3_ASKED_BACK, draft: 'Two days then.', focused: true }] }), { bar: closedBar(), unread: true, scrollTo: '[aria-label="Decisions I need from you"]', qChat: 'design-questions-answered' }),
    }));
  con('contract-decision-answered', 'He settles it in three words', 'PROCESS.md 3 · owner’s feedback [C L2290 d4bc3c81]',
    '“Two days then.”, typed in the question’s box on the contract. The Director reads it as his answer to Q3, records it and revises the row it concerns, as v2, and says so in the thread. The decision folds to one line with the whole thread behind it, drawn open here: his question, the Director’s answer, his decision, what was recorded. R1 says which version changed it.', () => ({
      convo: convo('office-alerts', { items: D.talk('q3', 4), dock: D.DOCK.done('15:07') }),
      record: () => page(D.office2({ questions: [{ ...S.Q3(), openThread: true }] }), { states: { ...D.PROPOSED, office: { ...D.PROPOSED.office, version: 2, blocker: '1 added row · read “can’t be undone”' } }, bar: { ...closedBar(['1 added row (A1)', 'read “can’t be undone”']), version: 2 }, unread: true, scrollTo: '[aria-label="Decisions I need from you"]', qChat: 'design-questions-answered' }),
    }));
  con('contract-additions', 'A row nobody asked for', 'PROCESS.md 8 [H L9846], decisions.md:14 · agreed [C L310], [C L580 queued]',
    'Anything the Director added is listed in its own section with why and what it costs, and is his to keep or strike. He usually says it in the conversation (“Sure yes, add it.”); Keep and Strike are also on the row.', () => ({
      convo: convo('office-alerts'), record: () => page(D.office(), { bar: closedBar(), unread: true, scrollTo: '[aria-label="Things you did not ask for"]' }),
    }));
  const kept2 = () => D.office2({}, { A1: D.KEPT });
  con('contract-addition-kept', 'Kept, in his words', 'PROCESS.md 8 · correction 4 [C L2230 63c9ab18]',
    '“Keep the retry.” The row says kept, by him, when, and the words. One reply kept this row and the history contract together.', () => ({
      convo: convo('office-alerts', { items: D.talk('kept', 4), dock: D.DOCK.done('15:09') }),
      record: () => page(kept2(), { bar: { ...closedBar(['read “can’t be undone”']), version: 2 }, unread: true, scrollTo: '[aria-label="Things you did not ask for"]' }),
    }));
  con('contract-addition-struck', 'Struck, and what goes with it', 'PROCESS.md 8 · round 6 flows.md 7',
    'Had he said “Strike the retry.”, the row is struck through with his words, and the requirement that existed only for it is being removed by the Director as the next version. Accept stays closed until that version is proposed.', () => ({
      convo: convo('office-alerts', { items: D.talk('q3', 3).concat([{ k: 'you', at: '15:09', text: ['Strike the retry.'] }, { k: 'tools', list: [{ name: 'contract_strike', arg: 'office-alerts A1 · struck · “Strike the retry.”' }, { name: 'contract_revise', arg: 'office-alerts v3 · R4 removed', status: 'running', clock: '0:02' }] }]), work: D.work({ grid: ['attention', 'live', 'attention', 'attention'], live: true, state: 'revising office-alerts' }), dock: D.DOCK.working('contract_revise', 'office-alerts v3 · R4 removed', '0:02') }),
      record: () => page(D.office2({ state: 'revising' }, { A1: { state: 'struck', by: 'you', at: '15:09', reason: 'Strike the retry.', struckNote: 'R4 exists only for this row. The Director is removing it, as v3.' }, R4: { pending: 'removing' } }), { states: { ...D.PROPOSED, office: { state: 'revising', version: 2, go: 'contract-revising' } }, bar: { state: 'revising', version: 2 }, scrollTo: '[aria-label="Things you did not ask for"]' }),
    }));
  const history = (over = {}, marks = {}) => D.contract('history', { state: 'proposed', version: 1, age: '6m', open: 0, record: 'v1 · proposed 15:03, after the steelman’s closure', versions: D.VERS1(), questions: [], ...over }, { A1: { asked: '15:03' }, ...marks });
  con('history-added-row', 'alert-history with one added row', 'PROCESS.md 5 [D2 L4564] · PROCESS.md 8 · owner, round 8 review',
    'alert-history is one of the design’s four contracts, and like the others it is asked for because it is part of the design: splitting is the Director’s. Its one added row, listing failed sends as well as sent ones, traces to nothing he said, so that row is his to keep or strike. Striking it removes R2 and nothing else.', () => ({
      convo: convo('alert-history'), record: () => page(history(), { bar: { state: 'closed', left: ['1 added row (A1)'], name: 'alert-history', version: 1 } }),
    }));
  con('contract-talk', 'Talking about one row', 'round 6 flows.md 7',
    'A row’s one control puts the row on the next message as what the message is about, as round 6 has it. He can as well name the row by its id: the Director reads “R4” in a reply the same way.', () => ({
      convo: convo('office-alerts', { dock: { state: 'done', what: '· 15:03', name: 'tidepool', about: '<b>office-alerts R4</b> · A failed send is retried three times.', draft: 'Three is arbitrary. What does the office’s endpoint do on a retry?', focused: true } }),
      record: () => page(D.office(), { bar: closedBar(), unread: true, say: 'R4', scrollTo: '#R4' }),
    }), { differs: ['On touch, Talk opens the conversation as a sheet over the lower half, with the row quoted above the box.'] });

  // ---------- before accepting ----------

  con('contract-irreversible', 'A step that cannot be undone', 'built: web/src/contracts.ts:51-53 · PROCESS.md 7 [G L2169]',
    'At severe care the product already holds Accept until “What leaves this machine or can’t be undone” has been on screen. The section says so in words on its own heading, the step that cannot be undone says “none: cannot be undone” in its undo column, and the foot counts it as the one thing left.', () => ({
      convo: convo('pilot-push'), record: () => page(pilots(), { bar: { state: 'closed', left: ['read “can’t be undone”'], name: 'pilot-push', version: 1 }, unread: true, scrollTo: '[aria-label^="What leaves this machine"]' }),
    }));
  con('contract-long', 'A contract that runs long', 'PROCESS.md 7 [G L2332], [C L580 queued] · agreed [C L1925], [C L1976]',
    'Length is a warning, never a refusal: “The longer this is the more likely I am to just scan it.” From 41 lines the meter turns yellow and says long; from 61, red. The Director usually splits a long contract by itself and tells him; when it did not, the contract says how long it is and that he can ask for a split.', () => ({
      convo: convo('office-alerts'), record: () => page(D.office({ lines: 47, lengthNote: '47 lines above the checks. Long contracts get scanned. The Director kept this as one because every row is about the office’s endpoint; to have it split, say so in the conversation.' }), { bar: closedBar(), unread: true }),
    }));
  con('contract-refused', 'A proposal the checks refused', 'round 6 flows.md 7 · PROCESS.md 5 [D2 L4907]',
    'Orrery checks a contract when it is proposed. A refused one is not proposed: the refusal is on the row it concerns, in red, in a sentence, and the Director fixes it without asking him. Accept is closed.', () => ({
      convo: convo('office-alerts', { items: D.talk('closure', 2).concat([{ k: 'tools', list: [{ name: 'contract_propose', arg: 'office-alerts', status: 'failed', open: true, result: 'refused: R4 names no evidence. Every requirement names the test that proves it.' }] }, { k: 'reply', at: '15:03', md: ['office-alerts was refused: R4 had lost its test when I revised it. Putting it back and proposing again.'] }]), work: D.work({ grid: ['attention', 'live', 'attention', 'attention'], live: true, state: 'fixing office-alerts' }), dock: D.DOCK.working('contract_row', 'office-alerts · R4', '0:02') }),
      record: () => page(D.office({ state: 'refused', version: 0, pillWords: 'refused by the checks · not proposed', record: 'not proposed · refused 15:03', versions: [], refusals: [{ row: 'R4', why: 'it names no evidence. Every requirement names the test that proves it.' }] }, { R4: { test: '', cmd: '', proves: '' } }), { states: { ...D.PROPOSED, office: { state: 'refused', go: 'contract-refused' } }, bar: { state: 'drafting' }, scrollTo: '#R4' }),
    }));

  // ---------- accepting ----------

  const feed = (over = {}) => D.contract('feed', { state: 'ready', version: 1, age: '6m', open: 0, record: 'v1 · proposed 15:03, after the steelman’s closure', versions: D.VERS1(), questions: [S.Q5()], ...over });
  con('contract-ready', 'Nothing left: ready to accept', 'PROCESS.md 8 [T L820 57a363e2]',
    'When nothing is left the foot says so and Accept is one press, as it is in the product. The same sentence says the other way: say so in the conversation. He read the Director’s digest before he came here; the page is where he presses.', () => ({
      convo: convo('change-feed'), record: () => page(feed(), { bar: { state: 'ready', name: 'change-feed', version: 1 } }),
    }));
  const ACC1 = { ...D.PROPOSED, feed: { ...D.AFTER.waiting.feed } };
  con('contract-accepted', 'Accepted in the app', 'PROCESS.md 8 [T L828], decisions.md:18-19',
    'Accepted, the contract is frozen at that version and its epic exists at once. The foot says who accepted it, when and where; the record line links its epic; the band’s chip for it now leads with the epic’s mark. One line in the conversation tells the Director.', () => ({
      convo: convo('change-feed', { items: D.talk('accepted', 3), work: D.work({ grid: D.grid(ACC1), state: '1 of 4 accepted', asks: [{ name: D.SLUG, asks: '3 contracts still have something for you', act: 'Open', go: 'design-overview' }], epics: [D.EPICS.feedWaitingFirst] }), dock: D.DOCK.done('15:04') }),
      record: () => page(feed({ state: 'accepted', record: 'v1 · accepted 15:04', acceptedBy: 'you', acceptedAt: '15:04', epic: 'building · 0 of 3 proven', epicGo: 'design-epics-waiting' }), { states: ACC1, bar: { state: 'accepted', version: 1, by: 'you', at: '15:04', via: 'the app', epicGo: 'design-epics-waiting' } }),
    }));
  const ACC3 = { ...D.PROPOSED, feed: D.AFTER.waiting.feed, office: D.AFTER.waiting.office, pilots: D.AFTER.waiting.pilots };
  con('contract-accept-chat', 'Accepted by saying so', 'PROCESS.md 8 [N L878], [T L820] · correction 4 [C L2230 63c9ab18]',
    '“Accept office-alerts and pilot-push.” The Director accepts both for him with a tool that carries his words, and the record says exactly that: accepted by you, in the conversation, with the reply quoted. It is his acceptance, not the Director’s, because he said it.', () => ({
      convo: convo('office-alerts', { items: D.talk('acceptChat', 4), work: D.work({ grid: D.grid(ACC3), state: '3 of 4 accepted', asks: [{ name: D.SLUG, asks: 'alert-history is still open', act: 'Open', go: 'design-overview' }], epics: [D.EPICS.feedWaitingFirst, D.EPICS.officeWaiting, D.EPICS.pilotsWaiting] }), dock: D.DOCK.done('15:12') }),
      record: () => page(D.office2({ state: 'accepted', record: 'v2 · accepted 15:12', acceptedBy: 'you', acceptedAt: '15:12 · in the conversation', acceptedWords: 'Accept office-alerts and pilot-push.', epic: 'waits for change-feed to release', epicGo: 'design-epics-waiting' }, { A1: D.KEPT }), { states: ACC3, bar: { state: 'accepted', version: 2, by: 'you', at: '15:12', via: 'the conversation', words: 'Accept office-alerts and pilot-push.', epicGo: 'design-epics-waiting' } }),
    }));
  con('contract-accept-refused', 'Accept that did not go through', 'round 6 flows.md 7',
    'If the server refuses, nothing is accepted and the foot says why in red, with Accept still there.', () => ({
      convo: convo('change-feed'), record: () => page(feed(), { bar: { state: 'error', name: 'change-feed', version: 1, error: 'Not accepted: the server did not answer. Nothing changed.' } }),
    }));
  con('contract-newer', 'A newer version arrived while he read', 'round 6 flows.md 7',
    'Accept names the version it accepts. If the Director proposed a newer one meanwhile, the press accepts nothing and says so; the way on is to read what changed.', () => ({
      convo: convo('office-alerts', { items: D.talk('q3', 4) }), record: () => page(D.office({ open: 0, questions: [S.Q3()] }), { bar: { state: 'newer', name: 'office-alerts', version: 1 } }),
    }));

  // ---------- setting aside ----------

  const ASIDE = { name: 'alert-history', draft: 'Not now. The office can ask us.', next: 'Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again. The other three contracts do not start after it.' };
  con('contract-set-aside-form', 'Setting a contract aside', 'round 6 flows.md 7 · PROCESS.md 8',
    'Set aside is the other end of a proposal, and it takes his words, as a reply would. The same is done by saying “leave the history out” in the conversation. The form says what follows for the contracts that start after this one.', () => ({
      convo: convo('alert-history'), record: () => page(history(), { bar: { state: 'asideForm', ...ASIDE } }), phoneOver: () => O.asideSheet(ASIDE),
    }), { differs: ['On touch the form is a sheet.'] });
  const ASIDED = { ...D.PROPOSED, history: { state: 'aside', version: 1, go: 'contract-set-aside' } };
  con('contract-set-aside', 'A contract set aside', 'round 6 flows.md 7',
    'Set aside, nothing is built from it. It stays in its design, greyed, with its versions and the words it was set aside with, and Reopen is at its foot.', () => ({
      convo: convo('alert-history', { work: D.work({ grid: D.grid(ASIDED), state: '3 contracts proposed · 1 set aside', asks: D.PROP_ASK }) }),
      record: () => page(history({ state: 'aside', record: 'v1 · set aside 15:10', asideBy: 'you', asideAt: '15:10', asideWords: 'Not now. The office can ask us.' }), { states: ASIDED, bar: { state: 'aside', at: '15:10', by: 'you', words: 'Not now. The office can ask us.' } }),
    }));
  con('contract-reopened', 'Reopened', 'round 6 flows.md 7',
    'Reopen proposes the same version again. Its log keeps both: when it was set aside and with what words, and when it was reopened.', () => ({
      convo: convo('alert-history'), record: () => page(history({ record: 'v1 · set aside 15:10 · reopened 15:40' }), { bar: { state: 'closed', left: ['1 added row (A1)'], name: 'alert-history', version: 1 }, notice: O.inote('Reopened 15:40. It was set aside at 15:10: “Not now. The office can ask us.”') }),
    }));
})();
