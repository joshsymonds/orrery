// Round 8 wireframe: the board. Every scenario, by group, with its id, where its drawing comes from, and a link to
// each frame that draws it: the desk, the desk under 1250, and the phone; and where the web under 760 differs from the
// phone's drawing. The last group is proposals: things the owner has not agreed to, drawn apart and marked.
(() => {
  'use strict';
  const { esc, each } = O;
  const groups = O.GROUPS.map((g) => [g, O.scenarios.filter((s) => s.group === g)]).filter(([, list]) => list.length);
  const stray = O.scenarios.filter((s) => !O.GROUPS.includes(s.group));
  if (stray.length) throw new Error(`scenarios in no known group: ${stray.map((s) => s.id).join(', ')}`);
  const desk = O.scenarios.filter((s) => s.desk).length;
  const phone = O.scenarios.filter((s) => s.phone).length;
  const proposals = O.scenarios.filter((s) => s.group === O.PROPOSALS).length;
  const link = (s, frame, kind, word) => (s[kind] ? `<a href="${frame}.html#${esc(s.id)}">${word}</a>` : `<span>no ${word}</span>`);
  const narrowWeb = (s) => (!s.phone ? '' : s.differs && s.differs.length ? each(s.differs, (d) => `${O.md(d)} `) : '<span class="ink-4">as the phone</span>');
  document.querySelector('[data-board]').innerHTML = `<h1>orrery, round 8: the contract stage</h1>`
    + `<p class="wf-lede">How a piece of work goes from an idea in a conversation to accepted contracts that run as epics, drawn for the web at the desk, the web under 1250 and under 760, and the Android app: ${O.scenarios.length} scenarios, ${desk} drawn for the desk and ${phone} for the phone. `
    + `This is the round as revised after each of the owner’s reviews. <a href="PROCESS.md">PROCESS.md</a> is how he works a design today, from his own transcripts and records, every claim cited; the drawings follow it. <a href="PROPOSALS.md">PROPOSALS.md</a> is what I would change in that process; none of it is drawn as a default, and the ${proposals} proposals that are drawn are in the last group, marked. Each scenario says where its drawing comes from.</p>`
    + `<p class="wf-lede">Open <a href="desk.html">the desk</a>, <a href="narrow.html">the desk under 1250</a> or <a href="phone.html">the phone</a> and page with the arrow keys; <a href="catalog.html">the catalogue</a> shows every component round 8 adds or changes, in each state. `
    + `What was decided and why, and each of the owner’s corrections with its source, is in <a href="DECISIONS.md">DECISIONS.md</a>; the flows are in <a href="flows.md">flows.md</a>; what the server does not have yet is in <a href="BACKLOG.md">BACKLOG.md</a>; what only the owner can decide is in <a href="QUESTIONS.md">QUESTIONS.md</a>.</p>`
    + `<div class="cards">${each([
      ['A design is not a kind of session', 'A conversation that is already about a problem starts working a design when he says so. The design is then the subject in that conversation’s head. Nothing else starts one.'],
      ['The conversation is where he reads and decides', 'The Director asks with a recommendation. Each question is a thread of its own, with its own answer box and Accept, in the conversation and in the design; an answer in either shows in both, and the record quotes his words.'],
      ['The Director runs the passes', 'Research, the steelman’s discovery and its closure start by themselves and are visible while they run. No page has a control that starts one.'],
      ['The Director divides the work', 'How many contracts, which row goes where, and what starts after what are the Director’s, said in the conversation. The design shows the contracts and their order and edits neither.'],
      ['The chat is the page', 'The action bar is gone, at the desk and on the phone. A conversation’s page is its title, the chat and the composer. What it works on is a plain link in its title: a face and a name.'],
      ['The conversation holds what it opened', 'At the desk the conversation is the ground everything is on: its head across the top, its chat down the right, and what he opened a rounded card set into it. In the inbox the conversation’s row runs into the conversation’s ground, and the open thing’s row, in a colour of its own, into the spine of its card. Fold back, on that spine, sends the card back into its row.'],
      ['Things move from where they were', 'What stays and changes place moves there. What is opened rises out of its row’s neck and folds back into it. What is replaced where it stands fades and does not move. The MOTION group has a Play control for each move.'],
      ['The inbox’s tree nests', 'No line joins a child to its parent. A project is a card; a conversation with anything of its own is a block in it; a design is a block in that and the block’s head, a band across its top; its contracts, epics and running steps are in a well inside the block, which the design’s ground runs round. The collapsed rail keeps the same nesting as pills of marks.'],
      ['What runs is a line above the composer', 'A scout, a steelman pass, a sub-agent or a shell is one line that says what it is doing and for how long. Nothing running, no line. When it ends it is a line in the conversation.'],
      ['Epics are a design’s children', 'Under their contract in the design, under the design in the inbox and on the project’s page. An accepted contract opens on the work, requirement by requirement.'],
      ['Who decided is always said', 'You, the Director, or orreryd. Work he delegated shows his own words of delegation, and each decision made under them carries the Director’s name and reason.'],
    ], ([t, d]) => `<div class="card"><b>${esc(t)}</b><span>${esc(d)}</span></div>`)}</div>`
    + each(groups, ([g, list]) => `<section><h2>${esc(g)}${g === O.PROPOSALS ? ' <span class="wf-prop">NOT DEFAULTS</span>' : g === O.BASELINE ? ' <span class="wf-prop alt">BASELINE</span>' : O.COMPARES.includes(g) ? ' <span class="wf-prop alt">COMPARE</span>' : g === O.MOTION ? ' <span class="wf-prop alt">MOTION · PLAY ON THE PAGE</span>' : ''}</h2><table><thead><tr><th>scenario</th><th>what it shows</th><th>from</th><th>open</th><th>the web under 760</th></tr></thead><tbody>`
      + each(list, (s) => `<tr${g === O.PROPOSALS ? ' class="prop"' : g === O.BASELINE || O.COMPARES.includes(g) ? ' class="alt"' : ''}><td class="id">${esc(s.title)}<code>${esc(s.id)}</code></td><td>${esc(s.note || '')}</td><td class="basis">${esc(s.basis)}</td><td class="links">${link(s, 'desk', 'desk', 'desk')} · ${link(s, 'narrow', 'desk', 'narrow')} · ${link(s, 'phone', 'phone', 'phone')}</td><td class="narrow">${narrowWeb(s)}</td></tr>`)
      + `</tbody></table></section>`);
})();
