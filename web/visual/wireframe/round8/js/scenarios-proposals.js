// Round 8 wireframe: proposals. Each scenario here draws something PROPOSALS.md proposes and the owner has not agreed
// to. None of it is drawn anywhere else, and none is a default.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const prop = D.reg(O.PROPOSALS);

  const feed = () => D.contract('feed', { state: 'ready', version: 1, age: '6m', open: 0, record: 'v1 · proposed 15:03, after the steelman’s closure', versions: D.VERS1(), questions: [D.SETTLED.Q5()] });
  const ASK = { state: 'asking', ask: true, name: 'change-feed', version: 1, next: 'Its epic starts at once: nothing waits ahead of it. office-alerts and pilot-push start when it releases.', undo: '', record: 'accepted change-feed v1 · by you · in the app' };
  prop('proposal-accept-confirm', 'Proposal P1: Accept asks first', 'proposal P1 (PROPOSALS.md)',
    'Not his process: today Accept is one press. Here the press opens a confirm that says what acceptance starts, any step that cannot be undone, and the line that will be recorded. On touch it is a sheet.', () => ({
      convo: D.propConvo({ here: 'change-feed' }),
      record: () => O.contractPage(feed(), { design: D.band(D.PROPOSED, 'proposed · 0 of 4 accepted', 'each contract has something for you'), bar: ASK }), phoneOver: () => O.acceptSheet(ASK),
    }), { differs: ['On touch the confirm is a sheet over the contract.'] });

  const digest = (key, left) => { const c = D.BASE[key]; return { reqs: c.reqs, steps: c.steps, left }; };
  const rows = () => { const list = D.list(D.PROPOSED); const left = { feed: [], office: ['1 decision (Q3)', '1 added row (A1)'], pilots: [], history: ['1 added row (A1): the whole contract'] }; D.KEYS.forEach((k, i) => { list[i].digest = digest(k, left[k]); }); return list; };
  prop('proposal-digest', 'Proposal P2: the digest, drawn from the record', 'proposal P2 (PROPOSALS.md)',
    'Not his process: today the digest is prose the Director writes in the conversation. Here each contract’s row in the design opens to the same digest, built from the contract’s own rows: its requirements in a line each, its steps that cannot be undone, and what is left for him.', () => ({
      convo: D.propConvo(), record: () => O.designPage(D.overview({ contracts: rows(), scrollTo: '#contracts' })),
    }));
})();
