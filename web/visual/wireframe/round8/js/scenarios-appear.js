// Round 8 wireframe: a design appears. Nothing starts one but words: a conversation that is already about a problem
// begins working a design, its Director records that with a tool, and the design is then a tile on the conversation's
// action bar. There is no start screen, no form and no kind of session.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const appear = D.reg('A design appears');

  const said = { items: D.talk('start'), work: D.work({ live: true, state: 'started just now' }), dock: D.DOCK.working('design_research', 'How is a table published, and what identifies one?', '0:03') };
  appear('design-said', 'He says to design it, and the design appears', 'PROCESS.md 1 · correction 1 [C L2230 63c9ab18]',
    'The conversation was already about the stale table. He says “Agreed, let’s brainstorm this.” and the Director starts a design with a tool call; one line in the transcript records it, and the design is from then on a tile on this conversation’s action bar, first of its groups. He restated nothing: the Director wrote what was asked for from the conversation. There is no other way to start a design.', () => ({
      convo: said, phone: () => D.convo(said),
    }), { differs: ['On touch the action bar is the row of tabs under the title: the conversation first, then the design.'], narrow: 'Under 1250 nothing differs: the tile is on the action bar, and no pane is open.' });

  const first = () => D.design({ stage: 'Research', tone: 'live', pills: [['started 13:02', 'live']], stageWords: { Research: 'starting' },
    now: 'The Director started this design from what you said. Its research and its first questions come next, by themselves.', log: D.log('start') });
  appear('design-first-moment', 'The design, a moment old', 'PROCESS.md 1 · agreed [C L1925], [C L1976]',
    'Opened from its tile, the design is a pane joined to that tile. It holds what was asked for, in the Director’s words with where they came from; six stages, none yet done; and its log, which already says who started it and from which of his messages. Nothing on it asks him to do anything.', () => ({
      convo: { ...said, here: D.SLUG }, record: () => O.designPage(first()),
    }));
})();
