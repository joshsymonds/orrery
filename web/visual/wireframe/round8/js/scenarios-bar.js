// Round 8 wireframe: the action bar and its pane. The owner could not tell that a pane on the right belonged to the
// action bar. Here the lit tile is a tab and the pane is its page: they share one ground and one unbroken outline, the
// line that separates the bar from everything else stops at the lit tile, and the pane's head opens with the tile's
// own face and group name. The same holds for every element of the bar, at the desk, under 1250 and on touch.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const bar = D.reg('The action bar and its pane');
  const E = D.EPICS;
  const A = D.AFTER;
  const BASIS = 'correction 3 [C L2230 63c9ab18] · PROCESS.md 11 [D1 L1321] · round7/head-and-rail.html';
  const DIFF = ['On touch the action bar is a row of tabs under the title: the conversation first, then each thing it holds. The lit tab is joined to the page under it, and the page’s head repeats the tab’s face and name.'];
  const NARROW = 'Under 1250 the pane lies over the conversation from the right edge, and stays joined to its lit tile on the action bar: the bar is never covered.';

  const full = (over = {}) => D.work({ grid: D.grid(A.running), state: '1 released · 2 building', epics: D.epicsOf(A.running), agents: D.AGENTS, background: D.SHELLS, ...over });
  const items = () => D.talk('released', 3);
  const convo = (over = {}) => ({ items: items(), work: full(), dock: D.DOCK.working('Agent', 'Read how the harbour app registers a device', '0:31'), ...over });
  const built = () => D.design({ stage: 'done', tone: 'live', pills: [['1 of 4 released', 'ok'], ['2 building', 'live']], stageWords: D.words('done', '', { Proposed: '4 of 4 accepted' }), now: 'change-feed released v0.47.0. office-alerts and pilot-push are building; alert-history starts when both have released.',
    contractsName: 'Contracts and their epics', contracts: D.list(A.running), contractsNote: '4 accepted · 1 released · 2 building · 1 waits', ...D.FULL(), questions: D.QS.all(), log: D.log('acceptFeed') });

  bar('bar-all', 'The action bar at rest, with every kind of thing on it', BASIS,
    'Nothing is open. The bar names its groups once each: the design; its epics, hanging from the design’s tile; the sub-agents this turn waits on; what was left running. Every tile is the same size and sits in the same column, so any of them can become the tab of a pane.', () => ({
      convo: convo(), phone: () => D.convo(convo()),
    }), { differs: DIFF, narrow: 'Under 1250 the action bar is unchanged.' });
  bar('bar-design', 'A design’s pane, joined to its tile', BASIS,
    'The lit tile is drawn as a tab: it takes the pane’s ground, the bar’s own edge stops at it, and one outline runs around the tile and the pane together, so they are one shape. The pane’s head begins with the same face the tile has, the dots of its contracts, and the group’s name, “design”. Close puts the pane back on its tile.', () => ({
      convo: convo({ here: D.SLUG }), record: () => O.designPage(built(), { close: 'bar-all' }),
    }), { differs: DIFF, narrow: NARROW });
  bar('bar-contract', 'A contract, inside its design’s pane', BASIS,
    'A contract has no tile of its own, so its pane is still the design’s: the same tile is lit, the head still begins with the design’s face and “design”, and then says the design’s name and this contract’s. Going up a level is the design’s name in the head.', () => ({
      convo: convo({ here: 'office-alerts' }),
      record: () => O.contractPage(D.office2({ state: 'accepted', pillWords: 'accepted · v2 · its epic is building', record: 'v2 · accepted 15:12', acceptedBy: 'you', acceptedAt: '15:12 · in the conversation', acceptedWords: 'Accept office-alerts and pilot-push.', epic: 'building · 1 of 4 proven' }, { A1: D.KEPT }), { design: D.band(A.running, '1 released · 2 building · 1 waits', ''), work: D.workOffice(), close: 'bar-all', bar: { state: 'accepted', version: 2, by: 'you', at: '15:12', via: 'the conversation', words: 'Accept office-alerts and pilot-push.' } }),
    }), { differs: DIFF, narrow: NARROW });
  bar('bar-epic', 'An epic’s pane, joined to its group’s tile', BASIS,
    'With more than three epics the group is one tile of dots; it is the tab while any epic of the group is open. The pane’s head begins with the open epic’s own mark and “epic”, then the design it came from and its name.', () => ({
      convo: convo({ here: 'office-alerts' }), on: 'office-alerts', label: 'epic',
      record: () => O.epicPage(D.epicOffice({ up: D.SLUG }), { record: true, close: 'bar-all' }),
    }), { differs: DIFF, narrow: NARROW });
  const oneWork = () => D.work({ grid: ['live'], state: 'office-alerts is building', epics: [E.officeBuilding] });
  bar('bar-epic-one', 'One epic: its own tile is the tab', BASIS,
    'A design of one contract has one epic, and the epic has its own tile, hanging from the design’s. Lit, that tile is the tab, with the epic’s mark as its face.', () => ({
      convo: { items: items().slice(-1), work: oneWork(), here: 'office-alerts', dock: D.DOCK.done('15:58') }, on: 'office-alerts', label: 'epic',
      record: () => O.epicPage(D.epicOffice({ up: D.SLUG, design: 'tide-alerts · its one contract' }), { record: true, close: 'bar-all' }),
    }), { differs: DIFF, narrow: NARROW });
  const listPhone = (kind, name, ic, work) => () => O.recordPage({ label: name, kind, face: O.icon(ic), on: kind, here: name, body: O.listBody(kind, work) });
  bar('bar-agents', 'The sub-agents’ pane, joined to its tile', BASIS,
    'The same shape for a list: the agents tile is the tab, and the pane’s head begins with the agent icon and “agents”.', () => ({
      convo: convo(), on: 'agents',
      desk: () => D.pair(convo(), { html: O.listPanel('agents', full(), 'bar-all') }, { on: 'agents' }), phone: listPhone('agents', 'Sub-agents', 'agent', full()),
    }), { differs: DIFF, narrow: NARROW });
  bar('bar-running', 'What was left running, joined to its tile', BASIS,
    'And for what was left running. Round 6 opened these two lists as sheets on touch; they are tab pages now, so every element of the bar opens the same way.', () => ({
      convo: convo(), on: 'running',
      desk: () => D.pair(convo(), { html: O.listPanel('running', full(), 'bar-all') }, { on: 'running' }), phone: listPhone('running', 'Left running', 'shell', full()),
    }), { differs: DIFF, narrow: NARROW });
  bar('bar-many', 'Choosing among a group’s things', BASIS,
    'A tile of dots opens a picker beside the bar: each epic with its mark and state. Choosing one opens its pane, and the group’s tile becomes the tab.', () => ({
      desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, pages: [D.convo({ ...convo(), pick: 'epic' })] }),
    }), { phone: null, narrow: 'Under 1250 the picker is the same.' });
})();
