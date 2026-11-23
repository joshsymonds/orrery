// Round 8 wireframe: the contracts of a design. The Director decides how the work divides and in what order the
// contracts can start, and says so in the conversation. The design shows the result: its contracts and their order.
// Nothing here splits a contract, moves a row, or changes the order.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const list = D.reg('Contracts of a design');

  const ORDER_NOTE = '<p class="inote"><span>The Director set this division and this order. To change either, say so in the conversation.</span></p>';
  D.ORDER_NOTE = ORDER_NOTE;
  list('design-split', 'The Director says the split; the design shows it', 'PROCESS.md 5 · correction 5 [C L2230 63c9ab18]',
    'His whole input was “4. However many.” The Director divides the draft when it runs long and tells him in the conversation, as a table: each contract, what it holds, and when it starts. The design then lists the four with a map of their order: a line runs from a contract to each one that starts after it. The map is read, never edited.', () => ({
      convo: { items: D.talk('split', 3), work: D.work({ grid: ['draft', 'draft', 'draft', 'draft'], live: true, state: 'drafting 4 contracts' }), here: D.SLUG, dock: D.DOCK.working('contract_row', 'pilot-push · R1', '0:06') },
      record: () => O.designPage(D.design({ stage: 'Design', tone: 'live', pills: [['drafting 4 contracts', 'live'], ['Q3 is open', 'attention']], stageWords: D.words('Design', 'split into 4 contracts'),
        now: 'The Director split the draft into four contracts and is finishing them. The steelman reads all four as one design next.', contracts: D.list(D.DRAFTS), contractsNote: '4 being drafted', contractsAfter: ORDER_NOTE,
        approaches: D.CHOSEN, questions: D.QS.answered(), research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q124', 'approach', 'split'), scrollTo: '#contracts' })),
    }));
  list('design-overview', 'The design, with four contracts proposed', 'PROCESS.md 7 · PROCESS.md 8 · agreed [C L1925], [C L1976]',
    'What he reads first is the Director’s digest in the conversation: each contract in a few lines, what cannot be undone, and what is still his. The design beside it is the same four as records: their order, their level of care, and for each what is left for him, with the way to it. Each contract is accepted on its own.', () => ({
      convo: D.propConvo(), record: () => O.designPage(D.overview({ contractsAfter: ORDER_NOTE })),
    }));
  const one = () => [{ name: 'office-alerts', title: D.BASE.office.title, care: 'severe', lines: 31, after: [], state: 'proposed', version: 1, blocker: '1 decision · 1 added row · read “can’t be undone”', go: 'contract-proposed' }];
  list('design-of-one', 'A design with one contract', 'PROCESS.md 5 (“4. However many.”)',
    'Most work is one contract. The design is the same page with one row and no map. It still holds what a contract cannot: the questions and his answers, the research, and the steelman’s ledger.', () => ({
      convo: D.propConvo({ work: D.work({ grid: ['attention'], state: '1 contract proposed', asks: [{ name: D.SLUG, asks: 'office-alerts is proposed: 1 decision, 1 added row', act: 'Open', go: 'design-of-one' }] }) }),
      record: () => O.designPage(D.overview({ pills: [['1 contract proposed', 'attention']], stageWords: D.words('Proposed', '0 of 1 accepted', { Design: 'a sender on the change record · 1 contract' }), now: 'Closure came back ready and office-alerts is proposed.', needs: [{ icon: 'question', ids: ['Q3'], text: '**office-alerts**: every change, or only the next two days? Also one added row, and a step that cannot be undone', act: 'Read and decide', go: 'contract-proposed' }], contracts: one(), contractsNote: '1 proposed' }), { grid: ['attention'] }),
    }));
})();
