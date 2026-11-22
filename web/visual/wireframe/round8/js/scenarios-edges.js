// Round 8 wireframe: errors and edge cases. A step that failed, a conversation that ended or was archived with its
// design open, two conversations and one design, accepting from the phone, a contract set aside while another waits
// on it, and a design that cannot be read.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const edge = D.reg('Errors and edge cases');

  // ---------- steps that failed ----------

  const failed = () => D.design({ stage: 'Explore', tone: 'live', pills: [['exploring · 9m', 'live'], ['1 research step failed', 'bad']], stageWords: { Explore: '3 reports back · 1 failed · 1 blocked' },
    now: 'Three reports are back. One research step failed before it reported; the conversation can run it again, and so can you.',
    research: [{ ...D.research.failed, open: true }, ...D.researchAll()], researchNote: '4 returned · 1 failed · 1 blocked', log: D.log('start'), scrollTo: '#research' });
  edge('research-failed', 'A research step that failed', 'A failed step is not a report: it says the step ended with nothing, and why, in red, and offers to run it again from its row. It is not a NOT FOUND, and nothing in the design may rest on it.', () => ({
    convo: { items: D.talk('research').concat([{ k: 'stepend', at: '13:11', agent: 'research · office volume', end: 'failed', summary: 'How many tables change on a normal day?', reason: 'The step ended with no report: the API refused the request.', stats: { time: '0m 40s' } }]), work: D.work({ live: true, state: 'exploring' }), here: D.SLUG, dock: D.DOCK.working('Read', 'push/send.go', '0:42') }, tone: 'live',
    record: () => O.designPage(failed()),
  }));

  const BASE = { approaches: D.CHOSEN, questions: D.QS5, research: D.researchAll(), researchNote: '4 returned · 1 blocked' };
  edge('steelman-failed', 'The steelman’s step failed', 'A pass that failed is different from a pass that returned: nothing was read, so nothing was used. The budget’s cell is red and says the pass is still left; Run discovery again is open at once.', () => ({
    convo: { items: D.talk('proposed').concat(D.TALK.steelman.slice(0, 2), [{ k: 'stepend', at: '14:09', agent: 'steelman · discovery', end: 'failed', summary: 'Discovery on tide-alerts.', reason: 'The step ended with no return: the API refused the request.', stats: { time: '4m 02s' } }]), work: D.work({ grid: D.GRID.proposed, state: 'the steelman’s step failed', asks: [{ name: 'tide-alerts', icon: 'steel', asks: 'the steelman’s step failed; the pass is still left', act: 'Run it again', go: 'steelman-failed' }] }), here: D.SLUG, dock: D.DOCK.done('14:09') }, tone: 'attention',
    record: () => O.designPage(D.design({ stage: 'Steelman', tone: 'bad', pills: [['steelman: the step failed', 'bad']], stageWords: D.words('Steelman', 'the step failed · 1 discovery left'), now: 'The steelman’s step failed before it returned. Nothing was read, and the pass is still left.',
      needs: [{ icon: 'steel', text: 'Run discovery again', act: 'Run', go: 'steelman-run-confirm' }], contracts: D.list(D.PROPOSED1), contractsNote: '4 proposed',
      steelman: { budget: { discovery: { state: 'failed', at: '14:09' }, closure: { state: 'left' } }, reads: `the four contracts as they stand: ${D.READ1}`, discovery: { state: 'failed', at: '14:09', error: 'it ended with no return (the API refused the request).' } },
      ...BASE, log: D.log('start', 'q12', 'approach', 'split', 'proposed'), scrollTo: '#steelman' })),
  }));

  // ---------- the conversation ended, or was archived ----------

  const endedActs = () => O.btn('Continue in a new conversation', { variant: 'primary', icon: 'plus', go: 'design-taken-over' }) + O.btn('Work it from another…', { variant: 'quiet', go: 'design-handover' });
  const endedDesign = (over = {}) => D.overview({ conversation: `${D.CONVO} · ended 2d ago`, pills: [['3 contracts need you', 'attention'], ['its conversation ended', '']], now: 'The steelman is finished and three contracts need you. Its conversation ended two days ago.',
    nowExtra: `<div class="hintrow">${O.inote('You can still accept a contract or set it aside. Nothing can be answered into a row, revised or split until a conversation works the design.')}${endedActs()}</div>`,
    contracts: D.list({ ...D.SETTLING, pilots: { state: 'proposed', version: 2 } }), contractsRest: '', ...over });
  const ENDED = () => ({ when: '· 2d ago', text: 'This conversation has ended, and tide-alerts is still open: change-feed is ready to accept, and office-alerts has a decision for you. Continue it in a new conversation, which starts with the design and its log, or have a running one take it.', acts: endedActs() });
  edge('design-convo-ended', 'The conversation ended with its design open', 'A design is never without a way on. Where the dock was, the conversation says the design is still open and offers the two ways to give it a conversation again. Until then the design can be read, and a contract with nothing left can be accepted or set aside, since those are yours; nothing that needs the conversation can happen, and the page says which things those are.', () => ({
    convo: { items: D.talk('closure'), work: D.work({ grid: ['attention', 'attention', 'attention', 'attention'], state: '3 contracts need you', asks: [{ name: 'change-feed', icon: 'doc', slug: 'change-feed', asks: 'ready to accept', act: 'Read', go: 'contract-ready' }] }), here: D.SLUG, ended: ENDED() }, tone: 'attention',
    record: () => O.designPage(endedDesign(), { foot: O.touch() ? `<div class="cmdbar">${O.btn('Continue in a new conversation', { icon: 'plus', class: 'grow' })}${O.iconBtn('more', 'Work it from another conversation, set it aside')}</div>` : undefined }),
  }), { differs: ['On touch the two ways on are the bar at the design’s foot.'] });

  const ARCHIVE = () => `<p class="summary">tide-alerts is still open: change-feed is ready to accept, and office-alerts has a decision for you.</p>`
    + `<div class="needs"><button class="need">${O.icon('archive')}<span class="t"><b>Archive the conversation; keep the design open</b><br><span class="ink-3">It stays in the inbox under tidepool with what waits on you, and can be continued in a new conversation.</span></span></button>`
    + `<button class="need">${O.icon('cross')}<span class="t"><b>Set the design aside, then archive</b><br><span class="ink-3">Nothing is built from it. It keeps everything and can be reopened.</span></span></button></div>`
    + `<div class="foot"><span class="end">${O.btn('Keep the conversation', { variant: 'quiet' })}</span></div>`;
  edge('design-convo-archive', 'Archiving a conversation whose design is open', 'Archive asks first when the conversation holds an open design, because the design would otherwise drop out of sight with things waiting on you. Both answers are safe, and each says what happens to the design.', () => ({
    desk: () => O.desk({ open: D.ROW_ID, pages: [D.convo({ items: D.talk('closure'), work: D.work({ grid: D.GRID.settling, state: '3 contracts need you' }), dock: D.DOCK.done('15:02') })], over: O.panel('Archive this conversation?', ARCHIVE()) }),
    phone: () => O.inbox(W.inbox({})) + O.sheet(`<div class="sheet-body">${ARCHIVE()}</div>`, { title: 'Archive this conversation?' }),
  }));

  // ---------- two conversations, one design ----------

  const OTHER = 'Quiet hours for the office';
  const otherItems = (more = []) => [
    { k: 'you', at: '15:20', text: ['Add a quiet-hours row to office-alerts: nothing between 22:00 and 05:00.'] },
    { k: 'tools', list: [{ name: 'contract_get', arg: 'tide-alerts · office-alerts v3' }, { name: 'contract_row', arg: 'office-alerts · R12 No alert between 22:00 and 05:00', status: 'failed', open: true, result: 'refused: tide-alerts is worked from “Tide alerts for the office and the pilots”. Read it and talk about it from here; take it over to change it.' }] },
    { k: 'design', v: 'refused', text: 'This conversation cannot change tide-alerts: another conversation works it.', slug: D.SLUG, go: 'design-overview' },
    { k: 'reply', at: '15:20', md: ['I can read tide-alerts but not change it: it is worked from “Tide alerts for the office and the pilots”. Say the row there, or tell me to take the design over and I will add it here.'] }, ...more];
  edge('design-two-convos', 'A second conversation touches a design', 'A design is worked from exactly one conversation, as an epic is steered from one. Any other conversation can read it and talk about it; a change it tries is refused, and the refusal says who works the design and how to take it over. Opening the design from here opens it with the conversation that owns it.', () => ({
    desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, pages: [D.convo({ title: OTHER, items: otherItems(), work: {}, dock: D.DOCK.done('15:20') })] }),
    phone: () => D.convo({ title: OTHER, items: otherItems(), work: {}, dock: D.DOCK.done('15:20') }),
  }));
  const HAND = [{ head: 'Work tide-alerts from' }, { label: D.TITLE, icon: 'chat', sub: 'works it now · done 15:02' }, { label: OTHER, icon: 'chat', sub: 'tidepool · done 15:20', hover: true }, { label: 'Why the roster page is slow past forty shifts', icon: 'chat', sub: 'tidepool · waiting on you' }, 'sep', { label: 'A new conversation in tidepool', icon: 'plus', sub: 'starts with the design and its log' }];
  edge('design-handover', 'Giving a design to another conversation', 'The design’s title row has the control that moves it: to another conversation in the same project, or to a new one that starts with the design and its log. Moves stay inside a project. Its epics move with it, since each is steered from the conversation that works its design.', () => ({
    convo: { items: D.talk('closure'), work: D.work({ grid: D.GRID.settling, state: '3 contracts need you' }), here: D.SLUG, dock: D.DOCK.done('15:02') }, tone: 'attention',
    record: () => O.designPage(D.overview(), { menu: O.touch() ? undefined : O.menu(HAND, { class: 'two' }) }),
    phoneOver: () => O.sheet(O.menu(HAND.slice(1), { class: 'two' }), { title: 'Work tide-alerts from', sub: 'One conversation works a design. Moving it leaves a line in each.' }),
  }), { differs: ['On touch the list of conversations is a sheet.'] });
  const TOOK = [{ k: 'you', at: '15:22', text: ['Take it over.'] }, { k: 'tools', list: [{ name: 'design_take', arg: 'tide-alerts' }] }, { k: 'design', v: 'moved', text: 'Took over tide-alerts from “Tide alerts for the office and the pilots”.', more: 'with its log', slug: D.SLUG, go: 'design-taken-over' }, { k: 'tools', list: [{ name: 'contract_row', arg: 'office-alerts · R12 No alert between 22:00 and 05:00' }] }];
  edge('design-taken-over', 'A design after it moved', 'The move is one line in each conversation and one on the design’s log, and from then on the design, its questions and its epics belong to the conversation that took it. Its rail gains the design’s tile; the other’s loses it.', () => ({
    convo: { title: OTHER, items: otherItems(TOOK), work: D.work({ live: true, grid: ['attention', 'live', 'attention', 'attention'], state: 'revising office-alerts' }), here: D.SLUG, dock: D.DOCK.working('contract_row', 'office-alerts · R12', '0:02') }, tone: 'live',
    record: () => O.designPage(D.overview({ conversation: `tidepool · ${OTHER}`, pills: [['3 contracts need you', 'attention'], ['revising office-alerts', 'live']], now: 'The steelman is finished. Three contracts need you; office-alerts is being revised.', contracts: D.list({ ...D.SETTLING, office: { state: 'revising', version: 3, go: 'contract-revising' }, pilots: { state: 'proposed', version: 2 } }),
      log: [{ at: '15:22', text: '“Quiet hours for the office” took the design over from “Tide alerts for the office and the pilots”.' }, ...D.log('start', 'q12', 'approach', 'split', 'proposed', 'discovery', 'd13', 'd5', 'd6', 'q4', 'v2', 'closure')], scrollTo: '#log' })),
  }));

  // ---------- accepting from the phone ----------

  const office3 = () => D.office2({ pill: 'ready', version: 3, age: '5m', open: 0, record: 'v3 proposed 15:07 · first proposed 14:02', questions: [D.answered(D.Q.Q3, 0, 'you', { at: '15:06' })] }, { A1: { state: 'kept', by: 'you' }, R4: { changed: 3, from: ['Q3'] } });
  const band = (office) => D.band({ ...D.SETTLING, office }, '4 contracts · the steelman is finished', '');
  const ASK = { name: 'office-alerts', version: 3, next: 'It becomes an epic, steered from its conversation. Orrery holds it until **change-feed** has released.', undo: 'Step 2 cannot be undone: alerts are turned on for the harbour office.', record: 'office-alerts v3 accepted by you, from your phone' };
  edge('phone-accept', 'Accepting from the phone', 'The phone accepts as the desk does: the contract’s whole page, the bar at its foot, and the confirm as a sheet with the step that cannot be undone and the line that will be recorded, which says it was the phone. A notification never accepts; it opens this page.', () => ({
    phone: () => O.contractPage(office3(), { design: band({ state: 'ready', version: 3 }), unread: false, bar: { state: 'sending', ...ASK } }),
    phoneOver: () => O.acceptSheet({ state: 'sending', ...ASK }),
  }), { desk: null, differs: ['The web under 760 is the same page and the same sheet.'] });
  edge('phone-accepted', 'Accepted, on the phone', 'Nothing shows as accepted until the server says so. Then the page is the accepted contract, and a toast says what happens next.', () => ({
    phone: () => O.contractPage({ ...office3(), state: 'accepted', pill: 'accepted', pillWords: 'accepted · frozen at v3', record: 'v3 accepted 15:12 from your phone · first proposed 14:02', acceptedBy: 'you', epic: 'waits for change-feed to release' }, { design: band({ state: 'waiting', version: 3, short: 'waits for change-feed', gauge: { done: 0, started: 0, total: 0, tone: '' } }), bar: { state: 'accepted', version: 3, by: 'you', at: '15:12', epicWords: 'Its epic' } }),
    phoneOver: () => O.toast('Accepted office-alerts v3. Its epic waits for change-feed.', 'Open'),
  }), { desk: null });

  // ---------- set aside while another waits on it ----------

  const WARN = { name: 'office-alerts', draft: 'The office wants to see the pilots’ alerts work first.', undo: 'alert-history starts after this one. Its epic will not start until this is reopened, or until that start-after is taken off.' };
  edge('successor-warned', 'Setting aside a contract another one starts after', 'Before a contract is set aside the form says what starts after it, and that it will not start. It is a warning, not a refusal.', () => ({
    convo: D.contractConvo('office-alerts'), tone: 'attention', label: 'contract',
    record: () => O.contractPage(D.office2({ version: 3, open: 0, questions: [D.answered(D.Q.Q3, 0, 'you', { at: '15:06' })] }, { A1: { state: 'kept', by: 'you' } }), { design: band({ state: 'ready', version: 3 }), unread: false, bar: { state: 'asideForm', ...WARN } }),
    phoneOver: () => O.asideSheet(WARN),
  }));
  const A = D.AFTER;
  const stuck = () => { const list = D.list({ feed: A.running.feed, office: { state: 'aside', version: 3, words: 'set aside', go: 'contract-set-aside' }, pilots: A.running.pilots, history: { state: 'blocked', version: 1, words: 'cannot start', blocker: 'starts after office-alerts, which is set aside', gauge: { done: 0, started: 0, total: 0, tone: '' }, go: 'contract-accepted' } });
    list[3].detail = `<div class="hintrow">${O.inote('office-alerts was set aside by you on Thursday: “The office wants to see the pilots’ alerts work first.”')}${O.btn('Reopen office-alerts', { icon: 'retry' })}${O.btn('Start it without office-alerts…', { icon: 'play', tip: 'Takes that start-after off. Asks first.' })}${O.btn('Set alert-history aside…', { variant: 'quiet' })}</div>`; return list; };
  edge('successor-set-aside', 'A contract set aside while another waits on it', 'alert-history was accepted, and its epic starts after office-alerts, which is now set aside. Orrery holds the epic and never starts it by itself. The row is in attention, the map’s line to it is broken, and the row holds every way on: reopen what it waits for, start it without that, or set it aside too.', () => ({
    convo: { items: D.talk('accepted', 4).concat([{ k: 'design', v: 'aside', text: 'You set office-alerts aside.', more: '“The office wants to see the pilots’ alerts work first.”', slug: 'office-alerts', go: 'contract-set-aside' }, { k: 'reply', at: '15:40', md: ['alert-history starts after office-alerts, so its epic will not start. It needs your choice; I have not changed anything.'] }]),
      work: D.work({ grid: ['ok', 'draft', 'live', 'attention'], state: 'alert-history cannot start', asks: [{ name: 'alert-history', icon: 'warn', slug: 'alert-history', asks: 'cannot start: office-alerts is set aside', act: 'Choose', go: 'successor-set-aside' }], epics: [D.EPICS.feedReleased, D.EPICS.pilotsBuilding, { slug: 'alert-history', state: 'cannot start', gauge: { done: 0, started: 0, total: 0, tone: '' }, go: 'successor-set-aside' }] }), here: D.SLUG, dock: D.DOCK.done('15:40') }, tone: 'attention',
    record: () => O.designPage(D.design({ stage: 'Build', tone: 'attention', pills: [['1 released · 1 building', 'live'], ['alert-history cannot start', 'attention']], stageWords: D.words('Build', '1 released · 1 building · 1 set aside · 1 cannot start'),
      now: 'office-alerts is set aside, and alert-history starts after it: its epic cannot start.', needs: [{ icon: 'warn', text: '**alert-history** cannot start: reopen office-alerts, start it without, or set it aside', act: 'Choose', go: 'successor-set-aside' }],
      contracts: stuck(), contractsNote: '3 accepted · 1 set aside', steelman: D.steelDone(), ...BASE, log: [{ at: 'Thu 15:38', by: 'you', text: 'Set office-alerts aside.', reason: 'The office wants to see the pilots’ alerts work first.' }, D.LOG.acceptFeed], logMore: '16', scrollTo: '#contracts' })),
  }));

  // ---------- the whole design set aside; a design that cannot be read ----------

  edge('design-set-aside', 'A design set aside', 'A design can be set aside whole at any stage, with words, before it has a contract or after. It keeps everything: what you asked for, the research, the answers, the ledger. Reopen gives it back to a conversation.', () => ({
    convo: { items: D.talk('answered').concat([{ k: 'design', v: 'aside', text: 'You set the design aside.', more: '“Not this quarter.”', slug: D.SLUG, go: 'design-set-aside' }]), work: D.work({ state: 'set aside' }), here: D.SLUG, dock: D.DOCK.done('13:24') }, tone: '',
    record: () => O.designPage(D.design({ stage: 'Approach', tone: 'quiet', pills: [['set aside · 2d', '']], stageWords: D.words('Approach', 'set aside before an approach was chosen'), now: 'Set aside two days ago. Nothing was built.',
      nowExtra: `<div class="hintrow">${O.by('you', { verb: 'Set aside', at: 'Thu 13:24', reason: 'Not this quarter.' })}${O.btn('Reopen', { icon: 'retry' })}</div>`, questions: D.QS12, research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: [{ at: 'Thu 13:24', by: 'you', text: 'Set the design aside.', reason: 'Not this quarter.' }, ...D.log('start', 'q12')] }),
    { foot: O.touch() ? `<div class="cmdbar">${O.inote('Set aside 2 days ago.')}<span class="end">${O.btn('Reopen', { icon: 'retry' })}</span></div>` : undefined }),
  }));
  const idle = { items: D.talk('closure'), work: D.work({ grid: D.GRID.settling, state: '3 contracts need you' }), here: D.SLUG, dock: D.DOCK.done('15:02') };
  edge('design-loading', 'A design, loading', 'The panel opens at once with the design’s name and says it is loading. The conversation beside it is already there.', () => ({
    convo: idle, record: () => O.designPage(D.design({ pills: [], unavailable: 'loading the design…', loading: true })),
  }));
  edge('design-unavailable', 'A design that cannot be read', 'When the server does not answer, the panel says so in red and offers to try again. Nothing is drawn from a stale copy, since a contract must never be accepted from one.', () => ({
    convo: idle, record: () => O.designPage(D.design({ pills: [], unavailable: 'The server did not answer for tide-alerts. Nothing here is shown from an old copy.' })),
  }));
})();
