// Round 8 wireframe: the scenario registry and the frame that shows one, after round 6's. A scenario is one screen in
// one state. It has a drawing for the desk, for the phone, or for both; the board lists every one.
//
// Three frames: desk (the web at 1250 and wider), narrow (the same desk drawing in a 1000 px window, where a panel lies
// over its conversation), and phone (Android, and the web under 760, with the differences listed beside the device).
(() => {
  'use strict';
  const { esc, each, when } = O;

  O.scenarios = [];
  // The last group holds what PROPOSALS.md proposes and the owner has not agreed to. Nothing in it is a default.
  O.PROPOSALS = 'Proposals, not his process';
  // scenario registers one: { id, group, title, note, basis, desk, phone, differs, narrow, motion }.
  //   basis: where the drawing comes from: a section of PROCESS.md, a message that agreed to it, one of the owner's
  //   corrections, or a proposal's number. Every scenario has one.
  //   desk, phone: functions that return the screen's HTML. Leave one out when that client has no such screen.
  //   differs: where the web under 760 differs from the Android app on this screen, as a list of sentences.
  //   narrow: what the desk under 1250 does differently here, in a sentence, when it is more than the panel lying over
  //   the conversation.
  //   motion: a move between two states. The scenario's drawing is the state before; motion.desk and motion.phone are
  //   each { to: a function that returns the state after, move: the name the sheet's rules know the move by,
  //   strength: optionally, the name of a candidate strength the sheet's rules draw the move at (css/move.css) }.
  O.scenario = (s) => {
    if (O.scenarios.some((have) => have.id === s.id)) throw new Error(`scenario ${s.id} is registered twice`);
    if (!s.basis) throw new Error(`scenario ${s.id} names no basis`);
    if ((s.group === O.PROPOSALS) !== /^proposal P\d/.test(s.basis)) throw new Error(`scenario ${s.id}: only a proposal sits in the proposals group`);
    O.scenarios.push(s);
  };
  // What a conversation works on is the subject in its head, and what runs under it is a line above its composer.
  // The action bar that this replaced is kept in one small group, to compare with.
  O.HEAD = 'A conversation’s subject and its activity';
  O.BASELINE = 'Baseline: the action bar this replaced';
  // A choice only the owner's eye can make is drawn as a few scenarios side by side: the default first, then the
  // other candidates.
  O.COMPARE = 'Compare: the colour of the bracket';
  O.COMPARE_JOIN = 'Compare: how what was opened joins the inbox and its conversation';
  O.COMPARES = [O.COMPARE_JOIN, O.COMPARE];
  // A move is drawn as a scenario with a Play control in the wireframe's bar: its drawing is the state before, and
  // Play runs it to the state after.
  O.MOTION = 'Motion: where things move';
  // The same moves at the candidate strengths of a card's rise, beside D16's, which is the default (css/move.css).
  O.COMPARE_MOTION = 'Compare: how strongly a card rises';
  O.COMPARES.unshift(O.COMPARE_MOTION);
  O.MOVING = [O.MOTION, O.COMPARE_MOTION];
  O.GROUPS = ['A design appears', 'The design growing', 'The steelman', 'Contracts of a design', 'A contract', 'After acceptance', 'Delegated work', O.HEAD, O.MOTION, O.COMPARE_MOTION, O.COMPARE_JOIN, O.COMPARE, 'Notices and attention', 'Errors and edge cases', O.BASELINE, O.PROPOSALS];

  const params = () => {
    const [id, ...rest] = location.hash.replace(/^#/, '').split('&');
    return { id: decodeURIComponent(id || ''), flags: new Set(rest) };
  };

  // The drawing a frame shows: the narrow frame shows the desk's.
  const drawingOf = (frame) => (frame === 'phone' ? 'phone' : 'desk');
  // The move a scenario draws in this frame, when it draws one.
  const motionOf = (s, frame) => (s && s.motion && s.motion[drawingOf(frame)]) || null;

  // bar draws the wireframe bar: where you are, the scenario picker, and the other pages.
  const bar = (frame, current, end) => {
    const kind = drawingOf(frame);
    const withDrawing = O.scenarios.filter((s) => s[kind]);
    const at = withDrawing.indexOf(current);
    const prev = withDrawing[(at - 1 + withDrawing.length) % withDrawing.length];
    const next = withDrawing[(at + 1) % withDrawing.length];
    const groups = O.GROUPS.map((g) => [g, withDrawing.filter((s) => s.group === g)]).filter(([, list]) => list.length);
    const mono = document.documentElement.dataset.face === 'mono';
    const slow = document.documentElement.dataset.slow === 'on';
    const link = (to, label) => `<a class="${frame === to ? 'on' : ''}" href="${to}.html#${esc(current && current[drawingOf(to)] ? current.id : '')}">${label}</a>`;
    return `<span class="wf-l">WIREFRAME · ROUND 8</span>`
      + `<a href="index.html">board</a>${link('desk', 'desk')}${link('narrow', 'narrow')}${link('phone', 'phone')}`
      + `<a href="catalog.html">catalogue</a>`
      + `<span class="wf-step"><a href="#${esc(prev ? prev.id : '')}" aria-label="previous scenario">‹</a><a href="#${esc(next ? next.id : '')}" aria-label="next scenario">›</a></span>`
      + `<select data-wf-pick aria-label="scenario">${each(groups, ([g, list]) => `<optgroup label="${esc(g)}">${each(list, (s) => `<option value="${esc(s.id)}"${s === current ? ' selected' : ''}>${esc(s.title)}</option>`)}</optgroup>`)}</select>`
      + `${when(current && current.group === O.PROPOSALS, () => '<span class="wf-prop" title="A proposal: not his process, and not a default">PROPOSAL</span>')}`
      + `${when(current && current.group === O.BASELINE, () => '<span class="wf-prop alt" title="The old action bar, kept to compare with what replaced it">BASELINE</span>')}`
      + `${when(current && O.COMPARES.includes(current.group), () => '<span class="wf-prop alt" title="One of several candidates drawn to compare; the first of its group is the default">COMPARE</span>')}`
      + `${when(motionOf(current, frame), () => `<span class="wf-prop alt" title="A move between two states. The page shows the state before; Play runs it to the state after. Play and these two links are the wireframe’s, not the design’s.">MOTION</span>`
        + `<button class="wf-play" type="button" data-wf-play title="Run the move from the state before to the state after  p">▶ Play</button>`
        + `<a class="${slow ? 'on' : ''}" href="#" data-wf-slow title="Play at a quarter of the speed, to see each part  s">slow</a>`
        + `<a class="${end ? '' : 'on'}" href="#${esc(current.id)}" data-wf-state>before</a><a class="${end ? 'on' : ''}" href="#${esc(current.id)}&end" data-wf-state>after</a>`)}`
      + `<span class="wf-note">${esc(current ? `${at + 1} of ${withDrawing.length} · ${current.id} · from ${current.basis} · ${current.note || ''}` : '')}</span>`
      + `<span class="wf-right">${when(current && !current.phone, () => '<span>no phone drawing</span>')}${when(current && !current.desk, () => '<span>no desk drawing</span>')}<a href="#" data-wf-face>${mono ? 'type: all mono, as round 6' : 'type: Inter and mono'}</a></span>`;
  };

  // settle scrolls what a drawing asks to have scrolled. A scenario that names an element to scroll to the end shows
  // its newest content, as a live reader does; the inbox is scrolled to the project that holds what is opened.
  const settle = (root) => {
    root.querySelectorAll('[data-scroll="end"]').forEach((el) => { el.scrollTop = el.scrollHeight; });
    root.querySelectorAll('[data-scroll-to]').forEach((el) => { const to = el.querySelector(el.dataset.scrollTo); if (to) el.scrollTop = to.offsetTop - 24; });
  };

  const none = (frame, id) => `<div class="wf-none"><p>${id ? `No ${drawingOf(frame)} drawing is registered for “${esc(id)}”.` : 'Pick a scenario.'}</p><p><a href="index.html">The board lists every one.</a></p></div>`;

  // sideNotes draws what stands beside the phone: the scenario, and where the narrow web differs.
  const sideNotes = (s) => `<h1>${esc(s.title)}</h1>${when(s.group === O.PROPOSALS, () => '<p class="wf-prop">PROPOSAL · not his process</p>')}${when(s.group === O.BASELINE, () => '<p class="wf-prop alt">BASELINE · the old action bar, to compare</p>')}${when(O.COMPARES.includes(s.group), () => '<p class="wf-prop alt">COMPARE · candidates; the first of the group is the default</p>')}${when(s.motion, () => '<p class="wf-prop alt">MOTION · the state before; Play in the bar runs the move</p>')}<p>${esc(s.note || '')}</p><p>From: ${esc(s.basis)}</p>`
    + `<h2>Android and the web under 760</h2>`
    + (s.differs && s.differs.length
      ? `<ul>${each(s.differs, (d) => `<li>${O.md(d)}</li>`)}</ul>`
      : `<p>The same screen on both. Android adds the system's back gesture; the web has a Back button in the title row.</p>`)
    + when(s.desk, () => `<p><a class="link" href="desk.html#${esc(s.id)}">The same scenario at the desk ›</a></p>`);

  // show draws the scenario the hash names into the frame's stage.
  O.show = () => {
    const frame = O.frame;
    const kind = drawingOf(frame);
    const { id, flags } = params();
    document.body.classList.toggle('bare', flags.has('bare'));
    if (flags.has('mono')) document.documentElement.dataset.face = 'mono';
    const withDrawing = O.scenarios.filter((s) => s[kind]);
    const current = O.scenarios.find((s) => s.id === id) || (id ? null : withDrawing[0]);
    const stage = document.querySelector('[data-stage]');
    // A move's address may end in &end: then the page shows the state after, standing still.
    const move = motionOf(current, frame);
    const end = !!move && flags.has('end');
    document.querySelector('[data-wf-bar]').innerHTML = bar(frame, current, end);
    if (frame === 'narrow') {
      // The desk's drawing in a window 1000 wide, so the rules for under 1250 apply to it as they would in the client.
      const face = document.documentElement.dataset.face === 'mono' ? '&mono' : '';
      stage.innerHTML = current && current.desk
        ? `<iframe title="${esc(current.title)} at 1000 px" src="desk.html#${encodeURIComponent(current.id)}&bare${face}${end ? '&end' : ''}"></iframe>`
          + `<p class="wf-under">${esc(current.narrow || 'Under 1250 the inbox is its rail, which keeps the tree’s nesting as pills of marks. When something is opened it is still a card set into its conversation, and the conversation’s mark and the open thing’s mark on the rail are the necks.')}</p>`
        : none(frame, id);
    } else {
      stage.innerHTML = current && current[kind] ? (end ? move.to() : current[kind]()) : none(frame, id);
    }
    const side = document.querySelector('[data-wf-notes]');
    if (side) side.innerHTML = current ? sideNotes(current) : '';
    document.title = `${current ? current.title : 'orrery'} · round 8 ${frame}`;
    settle(stage);
  };

  // ---------- motion ----------

  // play runs the move the scenario draws, from the state before to the state after. It is the wireframe's own: the
  // clients build the move from flows.md 10a, and the rules that move the parts are in css/design.css, section 14.
  // It draws the state before, lays it over the state after (.mo-was), names the move on both (data-mo-was, data-mo),
  // and tells the sheet where things are: --mo-y on each card, the height of its row in the tree, so a card rises out
  // of its neck and folds back into it; --mo-dx, how far the chat was from where it now is, so the conversation moves
  // over from its old place. It waits for the moves' own ends, never for a clock. With reduced motion the sheet has
  // no moves, nothing is waited for, and Play is a plain swap.
  let plays = 0;
  O.play = async () => {
    const frame = O.frame;
    const stage = document.querySelector('[data-stage]');
    if (frame === 'narrow') {
      // The narrow frame's drawing is a page of its own: tell it to play.
      const inner = stage.querySelector('iframe');
      if (inner) inner.contentWindow.postMessage(document.documentElement.dataset.slow === 'on' ? 'wf-play-slow' : 'wf-play', '*');
      return;
    }
    const { id } = params();
    const current = O.scenarios.find((s) => s.id === id);
    const move = motionOf(current, frame);
    if (!move) return;
    plays += 1;
    const mine = plays;
    const shown = (root, sel) => [...root.querySelectorAll(sel)].find((el) => el.getClientRects().length);
    const midX = (el) => { const r = el.getBoundingClientRect(); return r.left + r.width / 2; };
    // aim tells a card the height at which its row's neck comes in.
    const aim = (app) => {
      const card = shown(app, '.xmid');
      const row = shown(app, '.xtab .row.cur, .vtab .vmark.cur');
      if (!card || !row) return;
      const c = card.getBoundingClientRect();
      const r = row.getBoundingClientRect();
      card.style.setProperty('--mo-y', `${Math.max(0, Math.min(c.height, r.top + r.height / 2 - c.top))}px`);
    };
    stage.innerHTML = current[drawingOf(frame)]();
    settle(stage);
    const was = stage.querySelector('.app');
    const chatWas = shown(was, '.cwrap > .page');
    const xWas = chatWas ? midX(chatWas) : null;
    aim(was);
    was.classList.add('mo-was');
    was.dataset.moWas = move.move;
    if (move.strength) was.dataset.moStrength = move.strength;
    was.insertAdjacentHTML('beforebegin', move.to());
    const now = stage.querySelector('.app');
    settle(now);
    aim(now);
    const chat = shown(now, '.cwrap > .page');
    if (chat && xWas !== null) now.style.setProperty('--mo-dx', `${xWas - midX(chat)}px`);
    if (move.strength) now.dataset.moStrength = move.strength;
    now.dataset.mo = move.move;
    const moves = document.getAnimations().filter((a) => /^mo-/.test(a.animationName || ''));
    // Slow plays every part at a quarter of its speed: the wireframe's own control, to see each part, not the design's.
    if (document.documentElement.dataset.slow === 'on') moves.forEach((a) => { a.playbackRate = 0.25; });
    await Promise.all(moves.map((a) => a.finished.catch(() => {})));
    if (mine !== plays) return;
    // What is left is the state after and nothing else: exactly what the address ending in &end draws.
    was.remove();
    delete now.dataset.mo;
    delete now.dataset.moStrength;
    // (A browser writes the style attribute out only when it is read, so it is read before it is removed.)
    [now, ...now.querySelectorAll('.xmid')].forEach((el) => { if (el.getAttribute('style') !== null) el.removeAttribute('style'); });
  };

  O.start = () => {
    window.addEventListener('hashchange', O.show);
    document.addEventListener('change', (e) => { if (e.target.matches('[data-wf-pick]')) location.hash = e.target.value; });
    // The narrow frame plays its drawing by telling the page inside it to.
    window.addEventListener('message', (e) => {
      if (e.data !== 'wf-play' && e.data !== 'wf-play-slow') return;
      if (e.data === 'wf-play-slow') document.documentElement.dataset.slow = 'on'; else delete document.documentElement.dataset.slow;
      O.play();
    });
    document.addEventListener('click', (e) => {
      if (e.target.closest('[data-wf-play]')) { O.play(); return; }
      // Before and after draw their state even when the address already names it: Play leaves the state after on a
      // page whose address is the state before.
      const state = e.target.closest('[data-wf-state]');
      if (state) { e.preventDefault(); plays += 1; location.hash = state.getAttribute('href').slice(1); O.show(); return; }
      if (e.target.closest('[data-wf-slow]')) {
        e.preventDefault();
        const root = document.documentElement;
        if (root.dataset.slow === 'on') delete root.dataset.slow; else root.dataset.slow = 'on';
        O.show();
        return;
      }
      const face = e.target.closest('[data-wf-face]');
      if (face) {
        e.preventDefault();
        const root = document.documentElement;
        if (root.dataset.face === 'mono') delete root.dataset.face; else root.dataset.face = 'mono';
        O.show();
        return;
      }
      // A control with nothing to open does nothing; the wireframe is a drawing, not the app.
      const dead = e.target.closest('a[href="#"], button');
      if (dead && dead.tagName === 'A') e.preventDefault();
    });
    // Left and right step through the scenarios, so the whole set can be paged like slides; p plays a move.
    document.addEventListener('keydown', (e) => {
      if (e.target.matches('input, textarea, select') || e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === 'p') { O.play(); return; }
      if (e.key === 's') { document.querySelector('[data-wf-slow]')?.click(); return; }
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      const step = document.querySelectorAll('.wf-step a')[e.key === 'ArrowLeft' ? 0 : 1];
      if (step) location.hash = step.getAttribute('href').slice(1);
    });
    O.show();
  };
})();
