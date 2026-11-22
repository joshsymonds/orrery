// Round 8 wireframe: the contracts of a design. Splitting it into contracts, the order they start in, moving a row
// between them, and the overview that shows every contract and its state.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const split = D.reg('Contracts of a design');

  const BASE = { approaches: D.CHOSEN, research: D.researchAll(), researchNote: '4 returned · 1 blocked' };
  const HOLDS = { feed: ['R1', 'R2', 'R3', 'F1', 'F5', 'P1'], office: ['R4', 'R5', 'R6', 'R7', 'F2', 'F3', 'F6', 'P2', 'A1'], pilots: ['R8', 'R9', 'F3', 'F4', 'P3', 'P4'], history: ['R10', 'R11', 'F7', 'A2'] };
  const preview = () => {
    const list = D.list({ feed: { state: 'drafting', short: '22 lines' }, office: { state: 'drafting', short: '31 lines' }, pilots: { state: 'drafting', short: '19 lines' }, history: { state: 'drafting', short: '12 lines' } });
    return `<div class="splitprev">${O.orderMap(list)}${O.tbl('minmax(0, 1fr) minmax(0, 2fr) auto auto', O.touch() ? null : ['would be', 'would hold', 'care', 'length'], D.KEYS.map((k, i) => ({
      cells: [`<span class="strong wide">${O.esc(list[i].name)}<span class="ans">${O.afterChips(list[i])}</span></span>`, `<span class="wide ids">${HOLDS[k].map((id) => O.idc(id)).join(' ')}</span>`, `<span>${O.careChip(list[i].care)}</span>`, `<span class="end">${O.lengthMeter(list[i].lines, { bare: true })}</span>`],
    })), 'minmax(0, 1fr) auto')}</div>`;
  };
  split('split-proposed', 'A split, proposed', 'Splitting is the conversation’s proposal and your choice: a question, with the split drawn under it before you answer. Each would-be contract shows what it would hold, its level of care and its length, and the lines between them are what depends on what. The options are real alternatives, each with its cost in lines and care.', () => ({
    convo: { items: D.talk('split'), work: D.work({ grid: ['attention'], state: 'asks about a split', asks: [{ name: 'tide-alerts', asks: 'asks: split this into four contracts?', act: 'Answer', go: 'split-proposed' }] }), here: D.SLUG, dock: D.DOCK.waiting }, tone: 'attention',
    record: () => O.designPage(D.design({ stage: 'Draft', tone: 'attention', pills: [['asks about a split · 2m', 'attention']], stageWords: D.words('Draft', 'one contract of 84 lines · a split is proposed'),
      now: 'The draft is whole, and long: 84 lines at severe care. The conversation proposes dividing it where one part depends on another.', ask: O.question(D.Q.Q5), nowExtra: preview(),
      contracts: [{ name: 'tide-alerts', title: 'The harbour office and the pilots on shift hear when a published tide table changes.', care: 'severe', lines: 84, after: [], state: 'drafting', go: 'contract-drafting' }], contractsNote: '1 · being drafted',
      ...BASE, questions: D.QS12, log: D.log('start', 'q12', 'approach') })),
  }), { differs: ['On touch the order is not drawn as a map: each would-be contract names what it starts after.'] });

  const overConvo = (asks) => ({ items: D.talk('closure'), work: D.work({ grid: D.GRID.settling, state: 'ready to settle', asks: asks || [{ name: 'change-feed', icon: 'doc', slug: 'change-feed', asks: 'ready to accept', act: 'Read', go: 'contract-ready' }, { name: 'office-alerts', icon: 'doc', slug: 'office-alerts', asks: '1 decision · 1 added row · read “can’t be undone”', act: 'Read and decide', go: 'contract-proposed' }, { name: 'alert-history', icon: 'doc', slug: 'alert-history', asks: '1 added row: keep or strike A2', act: 'Decide', go: 'contract-addition-whole' }] }), here: D.SLUG, dock: D.DOCK.done('15:02') });
  const STEEL_DONE = D.steelDone = () => ({ budget: D.BUDGET.closed('READY'), discovery: D.discovery({ decisions: [] }), ledger: { findings: D.disposed(D.DISPOSED), frozen: 'frozen 14:50, when closure started' }, closure: D.closure(), end: 'Both passes are used. The steelman is finished for this design.', endKind: 'ok' });
  D.overview = (over = {}) => D.design({ stage: 'Accept', tone: 'attention', pills: [['3 contracts need you', 'attention'], ['revising pilot-push', 'live']], stageWords: { ...D.words('Accept', '0 of 4 accepted'), Steelman: 'closure: ready' },
    now: 'The steelman is finished. Three contracts need you; pilot-push is being revised.',
    needs: [{ icon: 'doc', text: '**change-feed** is ready to accept', act: 'Read', go: 'contract-ready' }, { icon: 'doc', text: '**office-alerts**: 1 decision, 1 added row, read “can’t be undone”', act: 'Read and decide', go: 'contract-proposed' }, { icon: 'doc', text: '**alert-history**: 1 added row, keep or strike A2', act: 'Decide', go: 'contract-addition-whole' }],
    contracts: D.list(D.SETTLING), contractsNote: '4 · 1 ready to accept', contractsRest: O.touch() ? '' : O.btn('Change the order', { variant: 'quiet', icon: 'after', go: 'edge-add' }),
    steelman: STEEL_DONE(), ...BASE, questions: [D.answered(D.Q.Q4, 0, 'you', { at: '14:36' }), ...D.QS5], log: D.log('start', 'q12', 'approach', 'split', 'proposed', 'discovery', 'd13', 'd5', 'd6', 'q4', 'v2', 'closure'), logMore: '', ...over });
  split('design-overview', 'The design’s overview', 'Every contract of the design, in the order they can start. At the desk the order is a small map: a node for each contract in its state’s colour, a line from each to what starts after it. Under it, a row each: what is approved, the level of care, a length mark when it is long, what it starts after, its state, and in attention what it needs from you. A row opens its contract in the same panel.', () => ({
    convo: overConvo(), tone: 'attention', record: () => O.designPage(D.overview()),
  }), { differs: ['On touch there is no map: the rows are in start order, and each says what it starts after.'] });

  const OTHERS = [{ name: 'change-feed', have: true }, { name: 'office-alerts', sub: 'severe care · 4 requirements', hover: true }, { name: 'alert-history', loop: true }];
  split('edge-add', 'Adding a start-after', 'Change the order puts a control on every start-after: a cross takes one off, and “after…” opens the design’s other contracts. One that would make a loop is closed and says why. A start-after is a fact about the epics: Orrery holds a contract’s epic until every epic it starts after has released.', () => ({
    convo: overConvo(), tone: 'attention',
    record: () => O.designPage(D.overview({ edit: true, menuOn: O.touch() ? undefined : 'pilot-push', others: OTHERS, contractsRest: O.btn('Done', { variant: 'quiet', icon: 'check', go: 'design-overview' }), scrollTo: '#contracts' })),
    phoneOver: () => O.sheet(O.edgeMenu({ name: 'pilot-push' }, OTHERS), { title: 'Start pilot-push after', sub: 'Orrery holds its epic until that one has released.' }),
  }), { differs: ['On touch the list of contracts is a sheet.'] });
  const added = () => { const s = D.list(D.SETTLING); s[2].after.push({ name: 'office-alerts', why: 'You added it at 15:08.' }); s[2].state = 'proposed'; s[2].version = 3; return s; };
  split('edge-added', 'A start-after, added by you', 'The map and the rows follow at once. What you do to the record yourself is yours: it is on the design’s log with your name, the contract gains a version that says so, and the conversation is told as an event.', () => ({
    convo: { ...overConvo(), items: D.talk('closure').concat([{ k: 'event', at: '15:08', from: 'from the design', text: ['You made pilot-push start after office-alerts.'] }]) }, tone: 'attention',
    record: () => O.designPage(D.overview({ contracts: added(), pills: [['3 contracts need you', 'attention']], now: 'The steelman is finished. Three contracts need you.', contractsAfter: O.inote('pilot-push now starts after office-alerts as well as change-feed. Its v3 says so; no steelman pass read v3.'), log: [{ at: '15:08', by: 'you', text: 'Made pilot-push start after office-alerts.' }, ...D.log('start', 'q12', 'approach', 'split', 'proposed', 'discovery', 'd13', 'd5', 'd6', 'q4', 'v2', 'closure')], scrollTo: '#contracts' })),
  }));

  // ---------- moving a row ----------

  const band = () => D.band(D.SETTLING, '4 contracts · the steelman is finished', '3 need you');
  const office = (over = {}, marks = {}) => D.contract('office', { state: 'proposed', version: 2, age: '26m', open: 1, record: 'v2 proposed 14:41 · first proposed 14:02', versions: [{ ...D.versions.v2, newest: true, read: 'closure' }, D.versions.v1], questions: [D.Q.Q3], ...over },
    { F2: { changed: 2, from: ['D2'] }, R5: { changed: 2, from: ['D2'] }, R6: { changed: 2, from: ['D3'] }, R4: { changed: 2, from: ['D4'] }, ...marks });
  D.office2 = office;
  D.contractConvo = (here, extra = {}) => ({ ...overConvo(), here, ...extra });
  const TARGETS = [{ name: 'change-feed', sub: 'serious care · 3 requirements' }, { name: 'pilot-push', sub: 'severe care · 2 requirements', hover: true }, { name: 'alert-history', sub: 'limited care · 2 requirements' }];
  const CLOSED = { state: 'closed', left: ['1 decision', '1 added row to keep or strike', 'read “can’t be undone”'] };
  split('row-move', 'Moving a requirement to another contract', 'A row’s More holds Move to another contract. A requirement lives in exactly one contract, so it moves; a failure or an assumption can also be held by a second contract that needs it. A row keeps its id for life: R6 is R6 wherever it is, so the ledger and every “from” mark still point at it.', () => ({
    convo: D.contractConvo('office-alerts'), tone: 'attention', label: 'contract',
    record: () => O.contractPage(office(), { design: band(), bar: CLOSED, unread: true, menuFor: O.touch() ? undefined : 'R6', menu: O.moveMenu({ id: 'R6', targets: TARGETS }), scrollTo: '#R5' }),
    phoneOver: () => O.sheet(O.moveMenu({ id: 'R6', targets: TARGETS }), { title: 'R6 The alert names the table’s own port.', sub: 'in office-alerts' }),
  }), { differs: ['On touch a row’s More and its targets are sheets.'] });
  const HOLD = [{ name: 'change-feed', sub: 'serious care now · severe with F3' }, { name: 'pilot-push', has: true }, { name: 'alert-history', sub: 'limited care now · severe with F3', hover: true }];
  split('row-hold', 'Holding a failure in a second contract', 'A failure can threaten more than one contract, so it can be held by more than one: the row’s More has Also hold in another contract. Each target says what the failure would do to its level of care, since the worst failure a contract holds sets it. A contract that already holds the row is closed in the menu.', () => ({
    convo: D.contractConvo('office-alerts'), tone: 'attention', label: 'contract',
    record: () => O.contractPage(office(), { design: band(), bar: CLOSED, unread: true, menuFor: O.touch() ? undefined : 'F3', menu: O.moveMenu({ id: 'F3', also: true, targets: HOLD }), scrollTo: '#F2' }),
    phoneOver: () => O.sheet(O.moveMenu({ id: 'F3', also: true, targets: HOLD }), { title: 'F3 An alert named the wrong port, and a pilot was sent to it.', sub: 'severe · held by office-alerts and pilot-push' }),
  }), { differs: ['On touch the targets are a sheet.'] });
  const pilots3 = () => {
    const c = D.contract('pilots', { state: 'proposed', version: 3, age: '1m', open: 0, record: 'v3 proposed 15:09 by you · first proposed 14:02', versions: [{ n: 3, at: '15:09', by: 'you', what: `${O.idc('R6')} moved here from office-alerts.`, read: '', newest: true }, { n: 2, at: '14:41', by: D.CONVO, what: `${O.idc('R8')} says one push per change and device (from ${O.idc('D2')}).`, read: 'closure' }, { n: 1, at: '14:02', by: D.CONVO, what: '<span class="ink-2">First proposed.</span>', read: 'discovery' }] }, { R8: { changed: 2, from: ['D2'] } });
    c.reqs.push({ id: 'R6', text: 'The alert names the table’s own port.', test: 'TestPortFromTable', cmd: 'go test ./alerts -run PortFromTable', proves: 'The port in the alert is the one in the table.', moved: 'moved from office-alerts in v3', unread: true,
      hint: 'R6’s test runs in ./alerts, which office-alerts builds. pilot-push can pass it only once office-alerts has released.', hintAct: 'Start after office-alerts' });
    return c;
  };
  split('row-moved', 'A row, moved', 'The row is in its new contract under its own id, marked with where it came from. Both contracts gain a version, by you, that no steelman pass read. When the move makes one contract depend on the other, the row says what it now needs and offers the start-after that follows from it: a split runs along what depends on what.', () => ({
    convo: D.contractConvo('pilot-push', { items: D.talk('closure').concat([{ k: 'event', at: '15:09', from: 'from the design', text: ['You moved R6 from office-alerts to pilot-push.'] }]) }), tone: 'attention', label: 'contract',
    record: () => O.contractPage(pilots3(), { design: D.band({ ...D.SETTLING, office: { ...D.SETTLING.office, version: 3 }, pilots: { state: 'proposed', version: 3 } }, '4 contracts · the steelman is finished', '3 need you'), versions: true,
      readFirst: [{ icon: 'arrow', text: '1 row moved here in v3', ids: ['R6'] }, { icon: 'warn', text: '1 assumption rests on something research did not find', ids: ['P3'] }, { icon: 'warn', text: 'Step 2 cannot be undone: the first real push to the pilots', ids: [], tone: 'bad' }],
      bar: { state: 'closed', left: ['read “can’t be undone”'] }, unread: true }),
  }));

  const SPLIT = { from: 'office-alerts', name: 'office-retries', lines: [25, 8], care: ['severe', 'serious'],
    order: '**office-retries** would start after **office-alerts**: `R7` retries the send that `R4` makes.',
    groups: [
      { name: 'What will be true when done', rows: [{ id: 'R4', text: 'A changed table alerts the office within a minute.' }, { id: 'R5', text: 'One table makes one alert.' }, { id: 'R6', text: 'The alert names the table’s own port.' }, { id: 'R7', text: 'A failed send is retried three times.', on: true }] },
      { name: 'Things you did not ask for', rows: [{ id: 'A1', text: 'Retry a failed send three times.', on: true, note: 'R7 goes with it' }] },
      { name: 'What could go wrong', rows: [{ id: 'F2', text: 'The office received the same alert many times.', on: true, note: 'held by both: a retry can repeat an alert' }, { id: 'F3', text: 'An alert named the wrong port, and a pilot was sent to it.' }, { id: 'F6', text: 'An alert went out for a table the office had already withdrawn.' }] },
      { name: 'What I’m assuming', rows: [{ id: 'P2', text: 'The office’s endpoint answers within five seconds.', note: 'R4 rests on it too: it stays, and is held by both' }] },
    ] };
  split('split-by-hand', 'Splitting a contract yourself', 'A contract’s More opens the split: tick the rows that go to a new contract. A row that goes with another says so; a failure both need is held by both. The form says what follows before you commit: the order between the two, and each one’s length and level of care.', () => ({
    convo: D.contractConvo('office-alerts'), tone: 'attention', label: 'contract',
    record: () => O.contractPage(office(), { design: band(), bar: CLOSED, unread: true }),
    deskOver: () => O.panel('Split office-alerts', O.splitForm(SPLIT), { hint: 'the ticked rows go to a new contract' }),
    phone: () => O.recordPage({ label: 'split a contract', here: 'Split office-alerts', crumbs: [{ t: 'tidepool' }, { t: 'tide-alerts' }], back: 'contract-proposed', body: O.splitForm(SPLIT) }),
  }), { differs: ['On touch the split is a page of its own, reached from the contract’s More.'] });

  const ONE = () => D.design({ slug: 'port-names', idea: 'Port names are spelled three ways across the app. I want one spelling everywhere, the harbour office’s.', conversation: 'tidepool · One spelling for every port name', stage: 'Accept', tone: 'attention', pills: [['ready to accept', 'attention']],
    stageWords: { Explore: '1 report · 1 question answered', Approach: 'one table of names', Draft: '1 contract', Steelman: 'ready · no findings', Accept: '0 of 1 accepted' },
    now: 'One contract, and nothing left to settle.', needs: [{ icon: 'doc', text: '**port-names** is ready to accept', act: 'Read', go: 'contract-ready' }],
    contracts: [{ name: 'port-names', title: 'Every screen and every export spells a port’s name the way the harbour office does.', care: 'limited', lines: 14, after: [], state: 'ready', version: 1, go: 'contract-ready' }], contractsNote: '1 · ready to accept',
    steelman: { budget: { discovery: { state: 'used', at: '11:40', verdict: 'READY' }, closure: { state: 'unused', why: 'not needed: nothing to check' } }, discovery: { state: 'used', verdict: 'READY', at: '11:40', read: 'port-names v1', coverage: 'Read `ports/names.go` and the three exports at 4f1c2aa.' }, ledger: { findings: [] }, end: 'The steelman is finished for this design.', endKind: 'ok' },
    questions: [{ id: 'Q1', q: 'Whose spelling wins?', answer: 'The harbour office’s', by: 'you', at: '11:22' }],
    research: [{ name: 'spellings', q: 'Where are port names written?', state: 'returned', age: '11:18', answer: 'Three places: `ports/names.go`, the CSV export and the roster page.' }], researchNote: '1 returned',
    log: [{ at: '11:40', text: 'The steelman’s discovery returned: ready.' }, { at: '11:31', text: 'The conversation proposed port-names v1.' }, { at: '11:22', by: 'you', text: 'Answered **Q1**: the harbour office’s.' }] });
  split('design-of-one', 'A design with one contract', 'Most work is one contract. The design is the same page and stays light: no map, one row, a steelman that found nothing. Nothing about a design asks for more contracts than the work has.', () => ({
    convo: { title: 'One spelling for every port name', items: [{ k: 'you', at: '11:10', text: ['Port names are spelled three ways across the app. I want one spelling everywhere, the harbour office’s.'] }, { k: 'design', v: 'started', text: 'Started a design from what you asked for.', slug: 'port-names', go: 'design-of-one' }, { k: 'design', v: 'proposed', text: 'Proposed one contract, v1.', slug: 'port-names', go: 'design-of-one' }, { k: 'design', v: 'steelman', label: 'Steelman', text: 'Discovery returned: ready.', more: 'no findings', slug: 'port-names', go: 'design-of-one' }, { k: 'reply', at: '11:40', md: ['The steelman found nothing to change. The contract is ready for you.'] }],
      work: { designs: [{ slug: 'port-names', cap: 'port', grid: ['attention'], asks: [{ name: 'port-names', icon: 'doc', asks: 'ready to accept', act: 'Read', go: 'contract-ready' }], state: 'ready to accept', go: 'design-of-one' }] }, here: 'port-names-design', dock: D.DOCK.done('11:40') },
    on: 'port-names', tone: 'attention', record: () => O.designPage(ONE(), { close: 'rail-design' }),
  }));
})();
