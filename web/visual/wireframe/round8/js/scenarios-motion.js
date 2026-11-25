// Round 8 wireframe: motion. Where things move when something is opened from the inbox's tree, when another thing
// takes its place, and when it is folded back (D16). A scenario here is a move between two states: its drawing is the
// state before, and Play, in the wireframe's bar, runs the move to the state after. The rules that move the parts are
// in css/design.css, section 14; flows.md 10a says each move in words, for the clients.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const BASIS = 'owner’s review of a07ccdde6 [C L3217 f1e79e48] · D16, D20';
  const TREE = { row: D.EROW };
  // The strength every move here is drawn at: bolder, which he chose (D20). D16's own is kept in the compare group.
  const D20 = 'bolder';

  // The states the moves run between. The conversation is the one whose design's epics are running.
  const convo = () => D.runConvo();
  const design = (close) => O.designPage(D.built(), { close });
  const epic = (close) => O.epicPage(D.epicOffice({ up: D.SLUG }), { record: true, close });
  // desk: the conversation alone, with the inbox docked and its block in the tree; the design opened; its epic opened.
  const alone = (o = {}) => D.alone(convo(), { tree: true, ...TREE, ...o });
  const withDesign = (close, o = {}) => D.explore(convo(), design(close), { ...TREE, ...o });
  const withEpic = (close) => D.explore(convo(), epic(close), { ...TREE, on: 'office-alerts' });
  // An epic of a conversation in another project, with the same tree around it.
  const withRota = () => O.desk({
    open: 'convo-epic', cur: 'epic-question', side: 'explore', inbox: { lit: 'convo-epic', dirs: D.tree(convo(), TREE).dirs },
    pages: [O.held({ record: O.epicPage(W.epic.question, { record: true, close: 'convo-epic', face: O.gauge(W.epics.rota.gauge) }), conversation: O.convoPage({ ...D.rota(), title: { ...D.rota().title, strip: { ...D.rota().title.strip, compact: true } }, noWork: true }) })],
  });
  // phone: the conversation, and the conversation with the design as its sheet.
  const phoneAlone = () => O.screen(D.convo(convo()));
  const phoneDesign = (close) => O.screen(D.convo({ ...convo(), on: D.SLUG, over: design(close) }));

  const NARROW = 'Under 1250 the same move, from the rail: the card rises out of the mark of what was opened, and that mark’s lozenge is the neck. A docked inbox gives way to its rail as the card opens and comes back when the card is folded.';
  const reg = (id, title, note, s) => O.scenario({ id, group: O.MOTION, title, basis: BASIS, note, narrow: NARROW, ...s });
  const NARROW_OTHER = 'Under 1250 the same move, from the rail. An epic steered without a design has no mark on the rail until it is open, so he reaches it from its project’s tile; its conversation’s pill then appears as the tab, and the marks under it stand lower.';

  reg('motion-open', 'Opening something from the tree',
    'Press Play. He presses the design’s row while its conversation is open alone. The conversation stays and moves over: its head does not move, and its chat goes from the middle to the right. The design rises out of its row: the card grows from the point on its left edge at the row’s height, and the row’s neck grows across the conversation’s strip into the card’s spine. The conversation’s block becomes the tab.', {
      desk: () => alone(), phone: phoneAlone,
      motion: { desk: { move: 'open', to: () => withDesign('motion-close'), strength: D20 }, phone: { move: 'open', to: () => phoneDesign('motion-close'), strength: D20 } },
      differs: ['On touch the conversation does not move. The band comes in under the head, with the design’s name lit in the title, and the sheet unfolds down from the band.'],
    });
  reg('motion-switch', 'Switching to another thing of the same conversation',
    'Press Play. With the design open he presses its epic’s row. The inbox, the tab, the conversation’s head and its chat all stay where they are. The design’s card folds back into the design’s row while the epic’s card rises out of the epic’s row, a little lower on the same edge; the neck leaves the one row and grows from the other.', {
      desk: () => withDesign('motion-close'),
      motion: { desk: { move: 'switch', to: () => withEpic('motion-close'), strength: D20 } },
    });
  reg('motion-other', 'Switching to a thing of another conversation',
    'Press Play. With tidepool’s design open he presses the rota export’s epic, which another conversation steers, in another project. The frame stays: a head across the top, a card on the left, a chat on the right, all in the same places. Everything in it is replaced. The old card folds back into its row and the new one rises out of its own; the old tab and its necks fade and the new conversation’s block becomes the tab, with both its necks growing; the head’s title and the chat are replaced where they stand, fading in, and do not move.', {
      desk: () => withDesign('motion-close', { at: 'convo-epic' }),
      motion: { desk: { move: 'other', to: withRota, strength: D20 } }, narrow: NARROW_OTHER,
    });
  reg('motion-close', 'Folding back',
    'Press Play. He presses Fold back, at the card’s left edge, or the ] key. The reverse of opening: the card folds along its neck into its row, the necks draw back, the tab becomes an ordinary block again, and the chat moves back to the middle. The head does not move.', {
      desk: () => withDesign('motion-close'), phone: () => phoneDesign('motion-close'),
      motion: { desk: { move: 'close', to: () => alone(), strength: D20 }, phone: { move: 'close', to: phoneAlone, strength: D20 } },
      differs: ['On touch the sheet folds up into the band under the head, the band goes, and the name in the title is no longer lit.'],
    });

  // Compare: how strongly a card rises. The same three moves he makes most, opening from the tree, switching to
  // another thing of the same conversation, and folding back, at D16's strength (the default, and today's app) and at
  // the two candidates css/move.css draws. He found the app's open "a bit weak" (2026-11-24).
  const RISE = 'owner, 2026-11-24: “When I click on an epic, the animation expand it is a bit weak” · D16, QUESTIONS.md';
  const STRENGTHS = [
    ['d16', '', 'D16, as the app draws it today', 'The card starts at most of its size (0.86 of its width, half its height), 16 from its place, and rises over 320ms on a curve that has done half the move at 64ms, fading in as it goes; the neck, the chat and the card all start together.'],
    ['bolder', 'bolder', 'Bolder', 'The neck starts to grow first; 120ms later the card rises out of it from half its width and a fifth of its height, 48 toward its row, over 450ms on a curve that has done half the move at about 130ms. It is solid a third of the way in, so he sees it grow, not fade. The chat moves over with the card. Folding back takes 280ms, and the neck draws back once the card has begun to go into it.'],
    ['boldest', 'boldest', 'Boldest', 'As bolder, but further: the card rises from a quarter of its width and a twelfth of its height, 72 toward its row, over 560ms, and overshoots its place by about two hundredths before it settles. Solid a quarter of the way in.'],
  ];
  const creg = (id, title, note, s) => O.scenario({ id, group: O.COMPARE_MOTION, title, basis: RISE, note, narrow: NARROW, ...s });
  for (const [key, strength, name, how] of STRENGTHS) {
    const at = (move, to) => ({ move, to, ...(strength ? { strength } : {}) });
    creg(`compare-rise-${key}-open`, `${name}: opening from the tree`, `Press Play, or slow to see each part. ${how}`, {
      desk: () => alone(), phone: phoneAlone,
      motion: { desk: at('open', () => withDesign('motion-close')), phone: at('open', () => phoneDesign('motion-close')) },
      differs: ['On touch the sheet unfolds down from the band under the head, at the same strength.'],
    });
    creg(`compare-rise-${key}-switch`, `${name}: switching to its epic`, `Press Play. With the design open he presses its epic’s row: the design’s card folds back into its row and the epic’s rises out of its own. ${how}`, {
      desk: () => withDesign('motion-close'),
      motion: { desk: at('switch', () => withEpic('motion-close')) },
    });
    creg(`compare-rise-${key}-close`, `${name}: folding back`, `Press Play. He presses Fold back: the card folds into its row and the chat moves back to the middle. ${how}`, {
      desk: () => withDesign('motion-close'), phone: () => phoneDesign('motion-close'),
      motion: { desk: at('close', () => alone()), phone: at('close', phoneAlone) },
      differs: ['On touch the sheet folds up into the band under the head, at the same strength.'],
    });
  }
})();
