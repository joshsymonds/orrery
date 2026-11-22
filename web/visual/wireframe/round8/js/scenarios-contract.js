// Round 8 wireframe: a contract, from proposed to accepted or set aside. Its versions, the decisions with their option
// controls, Keep and Strike, talking about a row, the steps that cannot be undone, the length signal, the checks'
// refusals, and Accept.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const con = D.reg('A contract');

  const band = (states = D.SETTLING) => D.band(states, '4 contracts · the steelman is finished', '3 need you');
  const office = D.office2;
  const convo = (here = 'office-alerts', extra = {}) => D.contractConvo(here, extra);
  const CLOSED = { state: 'closed', left: ['1 decision', '1 added row to keep or strike', 'read “can’t be undone”'] };
  const RF = [
    { icon: 'question', text: '1 decision is yours', ids: ['Q3'], tone: 'attention' },
    { icon: 'plus', text: '1 row you did not ask for', ids: ['A1'], tone: 'attention' },
    { icon: 'warn', text: 'Step 2 cannot be undone: alerts are turned on for the harbour office', ids: [], tone: 'bad' },
    { icon: 'edit', text: '4 rows changed in v2', ids: ['F2', 'R4', 'R5', 'R6'] },
  ];
  const page = (c, o = {}) => () => O.contractPage(c, { design: band(o.states), ...o });

  con('contract-before-steelman', 'A contract proposed before the steelman has run', 'A contract is a record from the moment it is proposed, so it can be read, talked about and settled at once. Accept stays closed, and says the first thing left: the steelman has not read this design.', () => ({
    convo: { items: D.talk('proposed'), work: D.work({ grid: D.GRID.proposed, state: 'proposed', asks: [{ name: 'tide-alerts', icon: 'steel', asks: 'four contracts are proposed; the steelman has not read them', act: 'Run it', go: 'steelman-not-run' }] }), here: 'office-alerts', dock: D.DOCK.done('14:02') }, tone: 'attention', label: 'contract',
    record: page(D.contract('office', { state: 'proposed', version: 1, age: '3m', open: 1, record: 'v1 proposed 14:02', versions: [{ ...D.versions.v1, newest: true, read: '' }], questions: [D.Q.Q3] }), { states: D.PROPOSED1, unread: true, readFirst: RF.slice(0, 3), bar: { state: 'closed', left: ['the steelman has not read this design', ...CLOSED.left] } }),
  }));

  con('contract-proposed', 'A contract, proposed', 'The decision line: what is approved, the level of care and the row that set it, the decisions still open, the length. Under it the contract’s own record, then “Read these first”: every row that deserves a second look, counted by kind, each a way to its row. Then the ten sections, drawn from the contract’s rows. What is yours to settle is in attention, and the bar at the foot says what is left.', () => ({
    convo: convo(), tone: 'attention', label: 'contract', record: page(office(), { unread: true, readFirst: RF, bar: CLOSED }),
  }), { differs: ['On touch a table’s row stacks, and a row’s controls are always shown.', 'The conversation is a sheet over the lower half, opened by Talk about it at the foot.'] });

  con('contract-versions', 'A contract’s versions', 'Each proposal after the first is a version: when, who wrote it, what changed, and which steelman pass read it, or that none did. The rows a version changed carry its mark, and a row a finding or a question shaped says which. A version written by you says “you”.', () => ({
    convo: convo(), tone: 'attention', label: 'contract',
    record: page(office({ versions: [{ ...D.versions.v2, newest: true, read: '' }, D.versions.v1] }), { versions: true, unread: true, bar: CLOSED,
      readFirst: [...RF, { icon: 'steel', text: 'v2 has not been read by a steelman pass: closure is still left', ids: [] }] }),
  }));

  con('contract-revising', 'A contract being revised', 'While the conversation changes a proposed contract, the changes are a working copy over the version you read: a row being changed is dashed and says so, and the page’s state is live. Accept is closed until the working copy is proposed as the next version, so what you accept is always a version you could read whole.', () => ({
    convo: convo('office-alerts', { items: D.talk('closure').concat([{ k: 'you', at: '15:05', text: ['About R4: make it “for a table in the next two days”, and say so in F2 as well.'] }, { k: 'tools', list: [{ name: 'contract_row', arg: 'office-alerts · R4', status: 'running', clock: '0:03' }] }]), work: D.work({ live: true, grid: ['attention', 'live', 'attention', 'attention'], state: 'revising office-alerts' }), dock: D.DOCK.working('contract_row', 'office-alerts · R4', '0:03') }), tone: 'live', label: 'contract',
    record: page(office({ pill: 'revising', pillWords: 'being revised · v2 stands' }, { R4: { changed: undefined, pending: 'changing' }, F2: { changed: undefined, pending: 'changing' } }), { states: { ...D.SETTLING, office: { state: 'revising', version: 2 } }, unread: true, bar: { state: 'revising', version: 2 } }),
  }));

  // ---------- decisions ----------

  const DEC = 'section[aria-label="Decisions I need from you"]';
  con('contract-decisions', 'A decision, with its options', 'A decision is answered on the page: its options are controls, each with what it does, the recommended one marked with its reason. Pick, then confirm; the line that will be recorded is shown first. “Something else” takes your own words. The question names the rows it concerns.', () => ({
    convo: convo(), tone: 'attention', label: 'contract', record: page(office(), { unread: true, bar: CLOSED, pickedQ: 0, scrollTo: DEC }),
  }));
  const v3 = { n: 3, at: '15:07', by: D.CONVO, what: `${O.idc('Q3')} answered by you: the next two days only. ${O.idc('R4')} now says so.`, read: '', newest: true };
  const office3 = (over = {}, marks = {}) => office({ version: 3, age: '5m', open: 0, record: 'v3 proposed 15:07 · first proposed 14:02', versions: [v3, { ...D.versions.v2, read: 'closure' }, D.versions.v1], questions: [D.answered(D.Q.Q3, 0, 'you', { at: '15:06' })], ...over },
    { R4: { changed: 3, from: ['Q3'], text: 'A changed table **in the next two days** alerts the office within a minute.', unread: true }, ...marks });
  con('contract-decision-answered', 'A decision, answered', 'The answer is kept on the record at once, as yours, and the section reads “None. Settled:” with it. The conversation is told and writes the rows the answer changes; they arrive as the next version, marked with the question they came from and with the fact that no steelman pass read them.', () => ({
    convo: convo('office-alerts', { items: D.talk('closure').concat([{ k: 'event', at: '15:06', from: 'from the design', text: ['You answered Q3: the next two days only.'] }, { k: 'tools', list: [{ name: 'contract_revise', arg: 'office-alerts · R4' }] }, { k: 'design', v: 'proposed', text: 'Proposed v3 of office-alerts.', more: 'from Q3', slug: 'office-alerts', go: 'contract-decision-answered' }]) }), tone: 'attention', label: 'contract',
    record: page(office3(), { states: { ...D.SETTLING, office: { ...D.SETTLING.office, version: 3, blocker: '1 added row · read “can’t be undone”' } }, unread: true, bar: { state: 'closed', left: CLOSED.left.slice(1) }, scrollTo: DEC }),
  }));

  // ---------- additions ----------

  const ADD = 'section[aria-label="Things you did not ask for"]';
  con('contract-additions', 'Things you did not ask for: Keep or Strike', 'Every row that traces to no sentence of yours is listed with why it is there, what it costs, and the rows that exist only because of it. Each is decided by itself, with two controls on its row. Until it is decided the row and the section are in attention.', () => ({
    convo: convo(), tone: 'attention', label: 'contract', record: page(office3(), { unread: true, bar: { state: 'closed', left: CLOSED.left.slice(1) }, scrollTo: ADD }),
  }));
  con('contract-addition-kept', 'An added row, kept', 'Kept is recorded as yours on the row. It can be changed until the contract is accepted.', () => ({
    convo: convo(), tone: 'attention', label: 'contract', record: page(office3({}, { A1: { state: 'kept', by: 'you' } }), { unread: true, bar: { state: 'closed', left: CLOSED.left.slice(2) }, scrollTo: ADD }),
  }));
  const v4 = { n: 4, at: '15:09', by: 'you', what: `${O.idc('A1')} struck by you. ${O.idc('R7')} and its test went with it.`, read: '', newest: true };
  con('contract-addition-struck', 'An added row, struck', 'Striking a row removes it and what exists only because of it, at once and without waiting on the conversation: the row named its dependants when it was added. The struck rows stay in view, crossed out, in the version that struck them, and that version is yours.', () => ({
    convo: convo('office-alerts', { items: D.talk('closure').concat([{ k: 'event', at: '15:09', from: 'from the design', text: ['You struck A1 from office-alerts. R7 went with it.'] }]) }), tone: 'attention', label: 'contract',
    record: page(office3({ version: 4, record: 'v4 proposed 15:09 by you · first proposed 14:02', versions: [v4, { ...v3, newest: false }, { ...D.versions.v2, read: 'closure' }, D.versions.v1], lines: 28 }, { A1: { state: 'struck', by: 'you', struckNote: 'Struck in v4. R7 and TestRetryThrice went with it.' }, R7: { struck: true, changed: 4 } }), { unread: true, bar: { state: 'closed', left: CLOSED.left.slice(2) }, scrollTo: ADD }),
  }));
  const history = (over = {}, marks = {}) => D.contract('history', { state: 'proposed', version: 1, age: '1h', open: 0, record: 'v1 proposed 14:02', versions: [{ n: 1, at: '14:02', by: D.CONVO, what: '<span class="ink-2">First proposed: one way it could go wrong, two requirements, and the whole of it listed as a thing you did not ask for.</span>', read: 'discovery and closure', newest: true }], questions: [], ...over }, marks);
  con('contract-addition-whole', 'A contract that is itself an addition', 'Nobody asked for a history, so the conversation listed the whole contract as a thing you did not ask for. The row says what striking it would do: its two requirements go with it, nothing is left, and the contract would be set aside. A finding deferred with a boundary stays in view where it applies.', () => ({
    convo: convo('alert-history'), tone: 'attention', label: 'contract',
    record: page(history({}, { A2: { struckNote: '' } }), { unread: false, bar: { state: 'closed', left: ['1 added row to keep or strike'] }, readFirst: [{ icon: 'plus', text: 'The whole contract was not asked for. Striking A2 removes R10 and R11: nothing would be left', ids: ['A2'], tone: 'attention' }, { icon: 'clock', text: 'A finding is deferred until the history holds a year of rows', ids: ['D6'] }] }),
  }));

  // ---------- talk ----------

  const ABOUT = `${O.idc('F2')} The office received the same alert many times.`;
  const TALKED = [{ k: 'you', at: '15:03', text: ['Why three retries and not one?'] }, { k: 'reply', at: '15:03', md: ['The office’s endpoint dropped 2 of the last 100 test sends. Three tries put a missed alert under one in a hundred thousand; one try leaves it at one in fifty.'] }];
  const talkDock = { state: 'done', what: '· 15:03', name: 'tidepool', placeholder: 'Ask for a change, or ask why', about: ABOUT, focused: true, draft: 'Should a retry that the office did receive count as a repeat?' };
  con('contract-talk', 'Talking about a row', 'Every row has Talk. It puts the row on the message as what the message is about, and the conversation that works the design answers in the middle, with the contract still in view. Asking for a change is a message; the change comes back as a version.', () => ({
    convo: convo('office-alerts', { items: D.talk('closure', 4).concat(TALKED), dock: talkDock }), tone: 'attention', label: 'contract',
    record: page(office(), { unread: true, bar: CLOSED, say: 'F2', scrollTo: '#F2' }),
    phoneOver: () => O.sheet(`<div class="flat">${O.items(TALKED)}</div>${O.dock(talkDock).replace('class="dock"', 'class="dock flat"')}`, { title: D.TITLE, sub: 'tidepool · the conversation that works this design' }),
  }), { differs: ['On touch the conversation rises as a sheet over the lower half, so the row stays in view above it.'] });

  // ---------- what cannot be undone ----------

  const STEPS = 'section[aria-label="What leaves this machine or can’t be undone"]';
  con('contract-irreversible', 'Steps that leave the machine, or cannot be undone', 'Every step names what it does and why, where it lands, and how it is undone. A step with no undo is marked in red on its row and counted in the section’s head and in “Read these first”. While any step cannot be undone, the section must have been on your screen before Accept opens; it says so until it has.', () => ({
    convo: convo(), tone: 'attention', label: 'contract', record: page(office3({}, { A1: { state: 'kept', by: 'you' } }), { unread: true, bar: { state: 'closed', left: CLOSED.left.slice(2) }, scrollTo: STEPS }),
  }));

  // ---------- length ----------

  const QUIET = [['R12', 'No alert is sent between 22:00 and 05:00 unless the table is for that night.'], ['R13', 'A held alert is sent at 05:00.'], ['R14', 'A held alert for a table that changed again sends only the newest change.'], ['R15', 'The office can turn quiet hours off for one night.'], ['R16', 'Quiet hours follow the port’s own time zone.'], ['R17', 'A held alert says how long it was held.']]
    .map(([id, text]) => ({ id, text, test: `Test${id}`, cmd: `go test ./alerts -run ${id}`, proves: 'As the row says.' }));
  con('contract-long', 'A contract that has grown long', 'Length is a meter on the decision line: the lines of rows and prose above the checks. From 41 it is yellow and says “long”; from 61, red. It never refuses anything. When a contract is long the line under the meter says which section made it so and where a real dependency line runs, and offers to ask for that split; the overview carries the same mark on its row.', () => ({
    convo: convo(), tone: 'attention', label: 'contract',
    record: () => { const c = office3({ lines: 46, lengthNote: '“What will be true when done” has 10 rows. R12 to R17 are all about quiet hours and depend only on R4: they could be a contract of their own that starts after this one.', lengthAct: 'Ask for that split' }, { A1: { state: 'kept', by: 'you' } }); c.reqs = c.reqs.concat(QUIET.map((r) => ({ ...r, changed: 3, unread: true }))); return page(c, { states: { ...D.SETTLING, office: { ...D.SETTLING.office, version: 3, lines: 46 } }, unread: true, bar: { state: 'closed', left: CLOSED.left.slice(2) }, readFirst: [{ icon: 'ruler', text: 'Long: 46 lines above the checks', ids: [] }, { icon: 'edit', text: '6 rows added in v3, read by no steelman pass', ids: ['R12', 'R13', 'R14', 'R15', 'R16', 'R17'] }, RF[2]] })(); },
  }));

  // ---------- refusals ----------

  con('contract-refused', 'The checks refused a version', 'The server checks a contract when it is proposed and at every version. A refusal is shown where it belongs: under the row it names, or under the section. The working copy stays as it was written, the last good version stands, and Accept is closed. The conversation was told the same reasons.', () => ({
    convo: convo('office-alerts', { items: D.talk('closure').concat([{ k: 'tools', list: [{ name: 'contract_propose', arg: 'office-alerts · v3', status: 'failed', open: true, result: 'refused: R6 names no evidence · step 2 has no undo · the gate “check” is not in .orrery/project.toml' }] }, { k: 'reply', at: '15:11', md: ['The checks refused v3 for three reasons. I am putting R6’s test back and naming the undo.'] }]), work: D.work({ live: true, grid: ['attention', 'live', 'attention', 'attention'], state: 'office-alerts refused by the checks' }), dock: D.DOCK.working('contract_row', 'office-alerts · R6', '0:02') }), tone: 'live', label: 'contract',
    record: () => { const c = office({ pill: 'refused', pillWords: 'v3 refused by the checks · v2 stands', refusals: [{ row: 'R6', why: 'R6 names no evidence. A requirement needs the test or the observable result that proves it.' }, { row: 'step2', why: 'step 2 has no undo. Say how it is undone, or “none”.' }, { section: 'checks', why: 'the gate “check” is not named in .orrery/project.toml.' }] }, { R6: { test: '', cmd: '', proves: '', pending: 'changing', changed: undefined } }); c.steps[1].undo = ''; return page(c, { states: { ...D.SETTLING, office: { state: 'refused', version: 2, blocker: '3 refusals from the checks' } }, unread: true, bar: { state: 'closed', left: ['3 refusals from the checks', ...CLOSED.left] },
      readFirst: [{ icon: 'cross', text: 'The checks refused v3 in 3 places', ids: ['R6'], tone: 'bad' }, ...RF.slice(0, 3)] })(); },
  }));

  // ---------- accept ----------

  const feed2 = (over = {}) => D.contract('feed', { state: 'proposed', pill: 'ready', version: 2, age: '21m', open: 0, record: 'v2 proposed 14:41 · first proposed 14:02', versions: [{ n: 2, at: '14:41', by: D.CONVO, what: `${O.idc('R2')} compares the content hash (from ${O.idc('D1')}). ${O.idc('R3')} sends a missed change late, marked late (from ${O.idc('D4')}, ${O.idc('Q4')}).`, read: 'closure', newest: true }, { n: 1, at: '14:02', by: D.CONVO, what: '<span class="ink-2">First proposed.</span>', read: 'discovery' }],
    questions: [D.answered(D.Q.Q4, 0, 'you', { at: '14:36' })], ...over }, { R2: { changed: 2, from: ['D1'] }, F1: { changed: 2, from: ['D1'] }, R3: { changed: 2, from: ['D4', 'Q4'] } });
  con('contract-ready', 'A contract with nothing left to settle', 'Every decision is answered, nothing was added, no finding that touches it is open, and no step is without an undo. The bar says so in green, and Accept is the one primary action on the page.', () => ({
    convo: convo('change-feed'), tone: 'attention', label: 'contract', record: page(feed2(), { bar: { state: 'ready', version: 2 }, readFirst: [{ icon: 'edit', text: '3 rows changed in v2, read by closure', ids: ['F1', 'R2', 'R3'] }] }),
  }));
  const officeReady = (over = {}) => office3({ pill: 'ready', ...over }, { A1: { state: 'kept', by: 'you' } });
  const READY_STATES = { ...D.SETTLING, feed: { state: 'building', version: 2, gauge: { done: 0, started: 1, total: 5, tone: 'live' }, short: 'building', go: 'design-epics-waiting' }, office: { state: 'ready', version: 3, go: 'contract-ready' } };
  const ASK = { name: 'office-alerts', version: 3, next: 'It becomes an epic, steered from this conversation. Orrery holds it until **change-feed** has released.', undo: 'Step 2 cannot be undone: alerts are turned on for the harbour office.', record: 'office-alerts v3 accepted by you' };
  con('contract-accept-confirm', 'Accept asks first', 'Accept is pick, then confirm, like every decision that is recorded. The confirm says what acceptance does: the contract freezes at this version and becomes an epic; when that epic starts; the step that cannot be undone, in red; and the line that will be recorded.', () => ({
    convo: convo('office-alerts'), tone: 'attention', label: 'contract', record: page(officeReady(), { states: READY_STATES, unread: false, bar: { state: 'asking', ...ASK } }),
    phoneOver: () => O.acceptSheet({ state: 'asking', ...ASK }),
  }), { differs: ['On touch the confirm is a sheet with the same words.'] });
  con('contract-accept-refused', 'Accept, refused by the server', 'The server decides whether a contract can be accepted, not the page. When it refuses, nothing shows as accepted, and its reason is on the confirm.', () => ({
    convo: convo('office-alerts'), tone: 'attention', label: 'contract', record: page(officeReady(), { states: READY_STATES, unread: false, bar: { state: 'error', ...ASK, error: 'Refused: finding C1 was recorded against office-alerts at 15:11 and is open. Nothing was accepted.' } }),
    phoneOver: () => O.acceptSheet({ state: 'error', ...ASK, error: 'Refused: finding C1 was recorded against office-alerts at 15:11 and is open. Nothing was accepted.' }),
  }));
  con('contract-newer', 'Accept found a newer version', 'The page re-reads the contract at the press. If a version arrived while you were reading, nothing is accepted: you accept only a version you were shown.', () => ({
    convo: convo('office-alerts'), tone: 'attention', label: 'contract', record: page(officeReady(), { states: READY_STATES, unread: false, bar: { state: 'newer', version: 3 } }),
  }));
  const ACCEPTED_STATES = { ...READY_STATES, office: { state: 'waiting', version: 3, short: 'waits for change-feed', gauge: { done: 0, started: 0, total: 0, tone: '' }, go: 'contract-accepted' } };
  con('contract-accepted', 'A contract, accepted', 'Accepted, the contract is frozen at its version: no row can change, and the controls are gone. The decision line says who accepted it and when, and names its epic; the bar opens the epic. The steps that leave the machine stay marked, since the epic will stop before any step the contract did not name.', () => ({
    convo: convo('office-alerts', { items: D.talk('closure').concat([{ k: 'design', v: 'accepted', text: 'You accepted office-alerts v3.', more: 'its epic waits for change-feed', slug: 'office-alerts', go: 'contract-accepted' }, { k: 'epicevent', v: 'created', text: 'Created the epic from the accepted contract. It waits for change-feed to release.', slug: 'office-alerts', gauge: D.EPICS.officeWaiting.gauge, go: 'design-epics-waiting' }]), work: D.work({ grid: ['live', 'quiet', 'attention', 'attention'], state: '2 of 4 accepted', epics: [D.EPICS.feedBuilding, D.EPICS.officeWaiting] }) }), tone: '', label: 'contract',
    record: page(officeReady({ state: 'accepted', pill: 'accepted', pillWords: 'accepted · frozen at v3', record: 'v3 accepted 15:12 · first proposed 14:02', acceptedBy: 'you', epic: 'waits for change-feed to release', commit: '9f2c1ab' }), { states: ACCEPTED_STATES, bar: { state: 'accepted', version: 3, by: 'you', at: '15:12', epicWords: 'Open its epic' } }),
  }));

  // ---------- set aside, reopen ----------

  const ASIDE = { name: 'alert-history', draft: 'Not until the office asks for a history again.' };
  con('contract-set-aside-form', 'Setting a contract aside, with words', 'Set aside takes your words: why. Nothing is built from a contract set aside; it keeps its versions and can be reopened. The button is closed until there are words.', () => ({
    convo: convo('alert-history'), tone: 'attention', label: 'contract', record: page(history(), { bar: { state: 'asideForm', ...ASIDE } }),
    phoneOver: () => O.asideSheet(ASIDE),
  }), { differs: ['On touch the form is a sheet.'] });
  const ASIDE_STATES = { ...D.SETTLING, history: { state: 'aside', version: 1, go: 'contract-set-aside' } };
  con('contract-set-aside', 'A contract set aside', 'Not accepted, and not gone. The decision line and the bar say who set it aside, when, and in what words. It stays in its design’s overview and under its project, in a lower ink. Reopen proposes it again as it was.', () => ({
    convo: convo('alert-history', { items: D.talk('closure').concat([{ k: 'design', v: 'aside', text: 'You set alert-history aside.', more: '“Not until the office asks for a history again.”', slug: 'alert-history', go: 'contract-set-aside' }]) }), tone: '', label: 'contract',
    record: page(history({ state: 'aside', pillWords: 'set aside · 2d', record: 'v1 set aside Thu 15:14', asideBy: 'you', asideWords: 'Not until the office asks for a history again.' }), { states: ASIDE_STATES, bar: { state: 'aside', at: 'Thu 15:14', by: 'you', words: 'Not until the office asks for a history again.' } }),
  }));
  con('contract-reopened', 'A contract, reopened', 'Reopened, it is proposed again at the version it was set aside at, and its record keeps both the words it was set aside with and the reopening. If the design’s other contracts moved on while it was aside, it says which of its rows they have changed since.', () => ({
    convo: convo('alert-history', { items: D.talk('closure').concat([{ k: 'design', v: 'proposed', text: 'You reopened alert-history.', more: 'proposed again at v1', slug: 'alert-history', go: 'contract-reopened' }]) }), tone: 'attention', label: 'contract',
    record: page(history({ age: '1m', record: 'v1 proposed again Sat 10:02 by you · set aside Thu 15:14 with “Not until the office asks for a history again.”' }), { bar: { state: 'closed', left: ['1 added row to keep or strike'] }, readFirst: [{ icon: 'retry', text: 'Reopened by you after 2 days aside', ids: [] }, { icon: 'plus', text: 'The whole contract was not asked for: keep or strike A2', ids: ['A2'], tone: 'attention' }] }),
  }));
})();
