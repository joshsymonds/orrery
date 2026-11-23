// Round 8 wireframe: a design appears. Nothing starts one but words: a conversation that is already about a problem
// begins working a design, its Director records that with a tool, and the design is then named in the title of the
// conversation's head. There is no start screen, no form and no kind of session.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const appear = D.reg('A design appears');

  const said = { items: D.talk('start'), work: D.work({ live: true, state: 'started just now' }), dock: D.DOCK.working('design_research', 'How is a table published, and what identifies one?', '0:03') };
  appear('design-said', 'He says to design it, and the design appears', 'PROCESS.md 1 · correction 1 [C L2230 63c9ab18]',
    'The conversation was already about the stale table. He says “Agreed, let’s brainstorm this.” and the Director starts a design with a tool call; one line in the transcript records it, and from then on the conversation’s title names the design: “tidepool › the stale table · tide-alerts”. He restated nothing: the Director wrote what was asked for from the conversation. There is no other way to start a design.', () => ({
      convo: said, phone: () => D.convo(said),
    }), { differs: ['On touch the design’s name follows the project, over the title.'], narrow: 'Under 1250 nothing differs: the design is named in the title, and no pane is open.' });

  const first = () => D.design({ stage: 'Research', tone: 'live', pills: [['started 13:02', 'live']], stageWords: { Research: 'starting' },
    now: 'The Director started this design from what you said. Its research and its first questions come next, by themselves.', log: D.log('start') });
  appear('design-first-moment', 'The design, a moment old', 'PROCESS.md 1 · agreed [C L1925], [C L1976]',
    'Opened from the inbox’s tree or from its name in the title, the design opens in the middle at the desk, with its conversation on the right (D10); on the phone it is a sheet held in the bracket that begins at the name. It holds what was asked for, in the Director’s words with where they came from; six stages, none yet done; and its log, which already says who started it and from which of his messages. Nothing on it asks him to do anything.', () => ({
      convo: { ...said, here: D.SLUG }, record: () => O.designPage(first()),
    }));
})();
