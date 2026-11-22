// Round 8 wireframe: the board. Every scenario, by group, with its id and a link to each frame that draws it: the
// desk, the desk under 1250, and the phone; and where the web under 760 differs from the phone's drawing.
(() => {
  'use strict';
  const { esc, each } = O;
  const groups = O.GROUPS.map((g) => [g, O.scenarios.filter((s) => s.group === g)]).filter(([, list]) => list.length);
  const stray = O.scenarios.filter((s) => !O.GROUPS.includes(s.group));
  if (stray.length) throw new Error(`scenarios in no known group: ${stray.map((s) => s.id).join(', ')}`);
  const desk = O.scenarios.filter((s) => s.desk).length;
  const phone = O.scenarios.filter((s) => s.phone).length;
  const link = (s, frame, kind, word) => (s[kind] ? `<a href="${frame}.html#${esc(s.id)}">${word}</a>` : `<span>no ${word}</span>`);
  const narrowWeb = (s) => (!s.phone ? '' : s.differs && s.differs.length ? each(s.differs, (d) => `${O.md(d)} `) : '<span class="ink-4">as the phone</span>');
  document.querySelector('[data-board]').innerHTML = `<h1>orrery, round 8: the contract stage</h1>`
    + `<p class="wf-lede">How a piece of work goes from an idea in a conversation to accepted contracts that run as epics, drawn for the web at the desk, the web under 1250 and under 760, and the Android app: ${O.scenarios.length} scenarios, ${desk} drawn for the desk and ${phone} for the phone, from round 6’s components and tokens with round 7’s head and rail. `
    + `Open <a href="desk.html">the desk</a>, <a href="narrow.html">the desk under 1250</a> or <a href="phone.html">the phone</a> and page with the arrow keys; <a href="catalog.html">the catalogue</a> shows every component round 8 adds or changes, in each state. `
    + `What was decided and why is in <a href="DECISIONS.md">DECISIONS.md</a>; the flows are in <a href="flows.md">flows.md</a>; what the server does not have yet is in <a href="BACKLOG.md">BACKLOG.md</a>; what only the owner can decide is in <a href="QUESTIONS.md">QUESTIONS.md</a>.</p>`
    + `<div class="cards">${each([
      ['A design is above the epic', 'One idea, worked in an ordinary conversation, becomes a design: its research, its questions, one steelman ledger, and one or more contracts with a start order between them.'],
      ['The record is the document', 'A contract’s page is drawn from its rows. A row keeps one id for life, across the whole design, so a move, a finding and a “from” mark always point at the same thing.'],
      ['Read these first', 'Every row that deserves a second look is marked where it is and counted at the top: not asked for, cannot be undone, rests on a NOT FOUND, changed since a version, decided by the conversation.'],
      ['One discovery, at most one closure', 'The budget is two cells that say in words whether each pass is left, running, used, or will not be used. A pass that failed or came back blocked read nothing and is still left.'],
      ['Yours is yours; the conversation’s is marked', 'Every decision says who made it. In a goal-file run each one the conversation made for you carries its reason and a dot until you have looked.'],
      ['Decided on the page', 'A decision is option controls with the recommended one marked; an added row is Keep or Strike on its row; a finding is Adopt, Reject with a reason, or Defer with a boundary. Each can also be said in words.'],
      ['Accepted one at a time', 'Each contract is accepted on its own and becomes an epic at once. Orrery holds the epic until what it starts after has released; when that cannot happen, it asks you and never guesses.'],
    ], ([t, d]) => `<div class="card"><b>${esc(t)}</b><span>${esc(d)}</span></div>`)}</div>`
    + each(groups, ([g, list]) => `<section><h2>${esc(g)}</h2><table><thead><tr><th>scenario</th><th>what it shows</th><th>open</th><th>the web under 760</th></tr></thead><tbody>`
      + each(list, (s) => `<tr><td class="id">${esc(s.title)}<code>${esc(s.id)}</code></td><td>${esc(s.note || '')}</td><td class="links">${link(s, 'desk', 'desk', 'desk')} · ${link(s, 'narrow', 'desk', 'narrow')} · ${link(s, 'phone', 'phone', 'phone')}</td><td class="narrow">${narrowWeb(s)}</td></tr>`)
      + `</tbody></table></section>`);
})();
