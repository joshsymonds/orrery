// Round 8 wireframe: what every scenario stands on. The desk frame, the conversation that works the design, the
// design's page at each moment of its life, and the helper that registers a scenario for the desk and the phone.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;

  O.desk = (o) => O.app({ inboxState: o.inboxState || 'docked', inbox: o.inbox === null ? null : W.inbox({ open: o.open, cur: o.cur, ...(o.inbox || {}) }), pages: o.pages, over: o.over, narrow: o.narrow, side: o.side });
  O.home = (o = {}) => O.screen(O.inbox(W.inbox(o)), { over: o.over });
  // lampPage is an ordinary working session in another project: what stands under New, and under a notice.
  O.lampPage = (o = {}) => O.convoPage({ title: { ...W.lampTitle, cmds: O.convoCmds(), ...(o.title || {}) }, items: W.lamp, dock: { ...W.lampDock, ...(o.dock || {}) }, ...o.page });

  // convo draws the conversation that works the design: the middle of every desk scenario.
  D.convo = (c = {}) => O.convoPage({
    title: { dir: 'tidepool', here: c.title || D.TITLE, strip: W.strip(c.ctx || W.ctx.low), cmds: O.convoCmds(), menu: c.titleMenu },
    work: c.work === undefined ? D.work() : c.work, on: c.on, here: c.here, panel: c.panel, items: c.items || D.talk('research'), dock: c.dock === undefined ? D.DOCK.done() : c.dock,
    ended: c.ended, notices: c.notices, over: c.over, head: c.head, reader: c.reader, band: c.band,
  });

  // pair draws the desk: the conversation in the middle, and a record open beside it when there is one.
  D.pair = (convo, panel, o = {}) => O.desk({
    inboxState: o.inbox || 'rail', open: D.ROW_ID, side: panel ? 'panel' : 'rail', over: o.over,
    pages: [D.convo({ ...convo, on: panel ? o.on || D.SLUG : undefined, panel: panel ? O.sidePanel(panel) : '' })],
  });

  // reg gives a group's register. make() returns what the scenario draws, and is called in the frame that draws it:
  //   { convo (the conversation's data), record (a function drawing the record's page), label, tone, deskOver,
  //     phone (a function drawing the phone's page, when it is not the record), phoneOver }
  // extra: { differs, narrow, desk: null, phone: null }
  D.reg = (group) => (id, title, note, make, extra = {}) => O.scenario({
    id, group, title, note, differs: extra.differs, narrow: extra.narrow,
    desk: extra.desk === null ? undefined : () => {
      const m = make();
      if (m.desk) return m.desk();
      return D.pair(m.convo || {}, m.record ? { label: m.label || 'design', tone: m.tone, page: m.record() } : null, { over: m.deskOver ? m.deskOver() : undefined, on: m.on });
    },
    phone: extra.phone === null ? undefined : () => {
      const m = make();
      return O.screen(m.phone ? m.phone() : m.record(), { over: m.phoneOver ? m.phoneOver() : undefined });
    },
  });

  // design gives a design's page data, with what every moment shares.
  D.design = (over = {}) => ({ slug: D.SLUG, dir: 'tidepool', idea: D.IDEA, conversation: D.CONVO, pills: [], ...over });

  // What has been settled by each moment, to build the next from.
  D.QS12 = [D.answered(D.Q.Q1, 1, 'you', { at: '13:21' }), D.answered(D.Q.Q2, 2, 'you', { at: '13:21', reason: 'A pilot could be sent to the wrong berth.' })];
  D.QS5 = [D.answered(D.Q.Q5, 0, 'you', { at: '13:57', answer: 'Four contracts' }), ...D.QS12];
  D.CHOSEN = { ...D.approaches, chosen: 0, by: 'you', at: '13:31' };
  D.WORDS = { Explore: '5 reports · 2 questions answered', Approach: 'a sender on the change record', Draft: '4 contracts', Steelman: 'discovery and closure used', Accept: '4 of 4 accepted', Build: '' };
  // words gives the track's words up to a stage, with the stage's own words given.
  D.words = (stage, now) => { const w = {}; const at = O.DESIGN_STAGES.indexOf(stage); O.DESIGN_STAGES.forEach((s, i) => { if (i < at) w[s] = D.WORDS[s]; }); w[stage] = now; return w; };

  // The four contracts before any is accepted, as the overview lists them.
  D.PROPOSED1 = { feed: { state: 'proposed', version: 1 }, office: { state: 'proposed', version: 1 }, pilots: { state: 'proposed', version: 1 }, history: { state: 'proposed', version: 1 } };
  D.PROPOSED2 = { feed: { state: 'proposed', version: 2 }, office: { state: 'proposed', version: 2 }, pilots: { state: 'proposed', version: 2 }, history: { state: 'proposed', version: 1 } };
  D.SETTLING = {
    feed: { state: 'ready', version: 2, go: 'contract-ready' },
    office: { state: 'proposed', version: 2, blocker: '1 decision · 1 added row · read “can’t be undone”', go: 'contract-proposed' },
    pilots: { state: 'revising', version: 2, go: 'contract-revising' },
    history: { state: 'proposed', version: 1, blocker: '1 added row: keep or strike A2', go: 'contract-addition-whole' },
  };
  D.GRID = { proposed: ['attention', 'attention', 'attention', 'attention'], settling: ['attention', 'attention', 'live', 'attention'] };
})();
