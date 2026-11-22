// Round 8 wireframe: errors and edge cases. A step that failed, a conversation that ended or was archived with its
// design open, a second conversation that touches the design, a contract set aside while another starts after it, and
// a design that cannot be read.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const edge = D.reg('Errors and edge cases');

  // ---------- steps that failed ----------

  edge('research-failed', 'A research step that failed', 'PROCESS.md 2 · correction 4 [C L2230 63c9ab18]',
    'A failed step is not a report: it says the step ended with nothing, and why, in red. It is not a NOT FOUND, and nothing in the design may rest on it. The Director starts it again by itself and the row says so; there is nothing for him to press.', () => ({
      convo: { items: D.talk('research', 3).concat([{ k: 'stepend', at: '13:11', agent: 'research · office volume', end: 'failed', summary: 'How many tables change on a normal day?', reason: 'The step ended with no report: the API refused the request.', stats: { time: '0m 40s' } }, { k: 'tools', list: [{ name: 'design_research', arg: 'How many tables change on a normal day?', status: 'running', clock: '0:05' }] }]), work: D.work({ live: true, state: 'researching' }), here: D.SLUG, dock: D.DOCK.working('design_research', 'How many tables change on a normal day?', '0:05') },
      record: () => O.designPage(D.design({ stage: 'Research', tone: 'live', pills: [['research · 9m', 'live'], ['1 step failed · started again', 'bad']], stageWords: { Research: '4 back · 1 failed, started again', Questions: '4 asked in the conversation' },
        now: 'Four scouts are back. One failed before it reported, and the Director has started it again.', questions: D.QS.asked(),
        research: [{ ...D.research.failed, open: true }, { name: 'office volume', q: 'How many tables change on a normal day?', state: 'running', clock: '0:05', doing: 'starting', again: true }, ...D.researchAll()], researchNote: '4 returned · 1 failed · 1 running again · 1 blocked', log: D.log('start'), scrollTo: '#research' })),
    }));
  const DRAFTED = { feed: { state: 'drafting', words: 'drafted' }, office: { state: 'drafting', words: 'drafted' }, pilots: { state: 'drafting', words: 'drafted' }, history: { state: 'drafting', words: 'drafted' } };
  edge('steelman-failed', 'The steelman’s step failed', 'PROCESS.md 6 · correction 4 [C L2230 63c9ab18]',
    'A pass that failed is different from a pass that returned: nothing was read, so nothing was used. The budget’s cell is red and says the pass is still left, and the Director has started it again.', () => ({
      convo: { items: D.talk('split', 2).concat([{ k: 'stepend', at: '14:09', agent: 'steelman · discovery', end: 'failed', summary: 'Discovery on tide-alerts.', reason: 'The step ended with no return: the API refused the request.', stats: { time: '4m 02s' } }, { k: 'tools', list: [{ name: 'design_steelman', arg: 'discovery · the four drafts', status: 'running', clock: '0:08' }] }]), work: D.work({ grid: ['draft', 'draft', 'draft', 'draft'], live: true, state: 'steelman: discovery running again' }), here: D.SLUG, dock: D.DOCK.working('design_steelman', 'discovery · the four drafts', '0:08') },
      record: () => O.designPage(D.design({ stage: 'Steelman', tone: 'live', pills: [['steelman: the step failed', 'bad'], ['running again', 'live']], stageWords: D.words('Steelman', 'the step failed · running again'), now: 'The steelman’s step failed before it returned. Nothing was read, the pass is still left, and the Director has started it again.',
        contracts: D.list(DRAFTED), contractsNote: '4 drafted', steelman: { budget: { discovery: { state: 'failed', at: '14:09' }, closure: { state: 'left' } }, discovery: { state: 'failed', at: '14:09', error: 'it ended with no return (the API refused the request).' } },
        approaches: D.CHOSEN, questions: D.QS.answered(), research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q124', 'approach', 'split'), scrollTo: '#steelman' })),
    }));

  // ---------- the conversation ended, or was archived ----------

  const endedActs = () => O.btn('Continue in a new conversation', { variant: 'primary', icon: 'plus' });
  const ENDED = () => ({ when: '· 2d ago', text: 'This conversation has ended, and tide-alerts is still open: four contracts are proposed. Continue it in a new conversation, which starts with the design and its log.', acts: endedActs() });
  edge('design-convo-ended', 'The conversation ended with its design open', 'round 6 flows.md 6 (an epic whose conversation ended)',
    'A design is never without a way on. Where the dock was, the conversation says the design is still open and offers to continue it in a new conversation, which starts with the design and its log, as round 6 does for an epic. Until then the design can be read, and a contract with nothing left can be accepted or set aside in the app, since those are his; nothing can be answered into a row, because there is no Director to answer to, and the page says so.', () => ({
      convo: { items: D.talk('proposed', 3), work: D.work({ grid: D.grid(D.PROPOSED), state: '4 contracts proposed', asks: D.PROP_ASK }), here: D.SLUG, ended: ENDED() },
      record: () => O.designPage(D.overview({ conversation: `${D.CONVO} · ended 2d ago`, pills: [['4 contracts proposed', 'attention'], ['its conversation ended', '']], now: 'Four contracts are proposed. The conversation that worked this design ended two days ago.',
        nowExtra: `<div class="hintrow">${O.inote('You can still accept a contract or set it aside. Nothing can be answered or revised until a conversation works the design again.')}${endedActs()}</div>` }), { foot: O.touch() ? `<div class="cmdbar">${O.btn('Continue in a new conversation', { icon: 'plus', class: 'grow' })}</div>` : undefined }),
    }), { differs: ['On touch the way on is the bar at the design’s foot.'] });
  const archDirs = () => [{ name: 'tidepool', path: '~/code', count: 1, rows: [D.row({ state: 'waiting', age: '2d', l2: 'Four contracts are proposed. Accept each in Orrery, or tell me to accept them here.' })] }];
  edge('design-convo-archived', 'An archived conversation whose design still waits', 'round 6 DECISIONS.md:450',
    'Round 6’s rule holds: an archived session that waits stays waiting, and returns to the inbox at its next state change. Its design goes with it, hanging under it in Archived with its contracts, and the count of what waits on him still counts them.', () => ({
      desk: () => O.desk({ open: D.ROW_ID, inbox: { view: 'archived', count: 1, dirs: archDirs() }, pages: [D.convo(D.propConvo({ here: undefined }))] }),
      phone: () => O.inbox(W.inbox({ view: 'archived', count: 1, dirs: archDirs() })),
    }));

  // ---------- another conversation ----------

  const OTHER = 'Quiet hours for the office';
  const otherItems = () => [
    { k: 'you', at: '15:20', text: ['Add a quiet-hours row to office-alerts: nothing between 22:00 and 05:00.'] },
    { k: 'tools', list: [{ name: 'contract_get', arg: 'tide-alerts · office-alerts v2' }, { name: 'contract_row', arg: 'office-alerts · R5 No alert between 22:00 and 05:00', status: 'failed', open: true, result: 'refused: tide-alerts is worked from “Why a pilot saw yesterday’s tide table”. Read it from here; change it there.' }] },
    { k: 'design', v: 'refused', text: 'This conversation cannot change tide-alerts: another conversation works it.', slug: D.SLUG, go: 'design-overview' },
    { k: 'reply', at: '15:20', md: ['I can read tide-alerts but not change it: it is worked from “Why a pilot saw yesterday’s tide table”. Say the row there and its Director will add it.'] }];
  edge('design-two-convos', 'A second conversation touches a design', 'round 6 flows.md 6 (an epic has one steerer)',
    'A design is worked from one conversation, as an epic is steered from one. Any other conversation can read it; a change it tries is refused, and the refusal names the conversation that works the design. The design is not on this conversation’s action bar, because it is not this conversation’s.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, pages: [D.convo({ title: OTHER, items: otherItems(), work: {}, dock: D.DOCK.done('15:20') })] }),
      phone: () => D.convo({ title: OTHER, items: otherItems(), work: {}, dock: D.DOCK.done('15:20') }),
    }));

  // ---------- a contract set aside while another starts after it ----------

  const ASIDE = { ...D.PROPOSED, feed: D.AFTER.waiting.feed, office: D.AFTER.waiting.office, pilots: { state: 'aside', version: 1, go: 'contract-set-aside' }, history: { state: 'proposed', version: 1, blocker: 'starts after pilot-push, which is set aside', go: 'contract-addition-whole' } };
  edge('successor-set-aside', 'A contract set aside while another starts after it', 'PROCESS.md 5 · round 6 flows.md 7',
    'He said “leave the pilots out for now.” pilot-push is set aside, and alert-history was to start after it. The design shows the broken line and says so on alert-history’s row; the Director says in the conversation what it will do about it. The order is the Director’s to change, so nothing on the page changes it.', () => ({
      convo: { items: [{ k: 'you', at: '15:16', text: ['Leave the pilots out for now.'] }, { k: 'tools', list: [{ name: 'contract_set_aside', arg: 'pilot-push v1 · for you · “Leave the pilots out for now.”' }] }, { k: 'design', v: 'aside', text: 'Set pilot-push aside, from your reply.', slug: 'pilot-push', go: 'contract-set-aside' },
        { k: 'reply', at: '15:16', md: ['pilot-push is set aside. alert-history was to start after it; I am revising alert-history to list the office’s alerts only and to start after office-alerts alone. You will see it as v2.'] }],
        work: D.work({ grid: D.grid(ASIDE), live: true, state: 'revising alert-history', epics: [D.EPICS.feedWaitingFirst, D.EPICS.officeWaiting] }), here: D.SLUG, dock: D.DOCK.working('contract_revise', 'alert-history v2', '0:04') },
      record: () => O.designPage(D.overview({ tone: 'live', pills: [['2 of 4 accepted', 'ok'], ['pilot-push set aside', ''], ['revising alert-history', 'live']], stageWords: D.words('Proposed', '2 accepted · 1 set aside · 1 being revised'), now: 'pilot-push is set aside. alert-history started after it, so the Director is revising alert-history to start after office-alerts alone.',
        needs: [], contractsName: 'Contracts and their epics', contracts: D.list(ASIDE), contractsNote: '2 accepted · 1 set aside · 1 proposed', questions: D.QS.all(), scrollTo: '#contracts' })),
    }));

  // ---------- a design that cannot be read ----------

  edge('design-loading', 'A design while it loads', 'round 6 flows.md 4 (epic-loading)',
    'The pane opens joined to its tile at once and says it is loading. The conversation beside it is not held up.', () => ({
      convo: D.propConvo(), record: () => O.designPage(D.design({ pills: [], unavailable: 'Loading tide-alerts…', loading: true }), { grid: D.grid(D.PROPOSED) }),
    }));
  edge('design-unavailable', 'A design that cannot be read', 'round 6 flows.md 4 (epic-unavailable)',
    'If the record cannot be read the pane says so in a sentence and offers to try again. The tile and the band keep what they last knew.', () => ({
      convo: D.propConvo(), record: () => O.designPage(D.design({ pills: [], unavailable: 'The server could not read this design’s record. Nothing was lost; it is the reading that failed.' }), { grid: D.grid(D.PROPOSED) }),
    }));
})();
