// Round 11, the alchemical field on a phone. What the phone's drawing adds to the shared world. world.js, talk.js,
// real.js and sigils.js are the desk's, copied unchanged from ../alchemy/, so the phone and the desk show the same project at
// the same moment. Everything here is invented unless it says otherwise, and is marked with a dagger where drawn.
(() => {
  const K = (window.K = {});

  // ---- the desk's Ask (world.js) says what each choice starts. The phone adds whether it can be undone: what needs
  // him is an act that may not be. final: there is no Undo to offer.
  K.COSTS = { 'fleet-skew-engine': [{ undo: 'This can’t be undone.', final: true }, { undo: 'Undo until vermissian goes idle.' }] };
  // ---- Android's own surfaces: the time on the system bar, and how the system names the app and the project.
  K.NOTICE = { time: '10:42', app: 'Orrery · orrery' };
})();
