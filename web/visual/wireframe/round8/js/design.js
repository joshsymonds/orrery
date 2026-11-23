// Round 8 wireframe: the design. A design is what a conversation is working on when it turns an idea into contracts:
// what was asked for, the research, the questions and what he answered, the approach, the steelman's passes and
// ledger, and the contracts with the order they start in. It is a record, read far more than it is operated: the
// conversation is where he reads and decides (PROCESS.md). This file draws the design's page and its parts;
// contract.js draws a contract. Every function returns HTML, so the desk, the phone and the catalogue draw one
// component from one definition.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon, md } = O;

  // ---------- who decided ----------

  // The three makers a record names: you, the Director (the conversation that works the design), and orreryd.
  const MAKER = { you: ['person', 'you'], director: ['agent', 'the Director'], orrery: ['gear', 'orreryd'] };
  // by draws a ByMark: who made a decision. Yours is quiet; the Director's is in the engine's colour, since a decision
  // made for you is the thing to look for. o: { verb, at, reason (its reason, or your words) }
  O.by = (who, o = {}) => {
    const [ic, name] = MAKER[who] || MAKER.you;
    return `<span class="${cls('by', who === 'director' ? 'convo' : who === 'orrery' ? 'orrery' : 'you')}">${icon(ic)}<span>${o.verb ? `${esc(o.verb)} by ` : ''}${name}${when(o.at, () => ` · ${esc(o.at)}`)}</span></span>`
      + when(o.reason, () => `<span class="why">${who === 'you' ? `“${md(o.reason)}”` : md(o.reason)}</span>`);
  };

  // who draws a WhoTag: one of the three makers as a tag of one shape, so a column of them lines up. The Director's
  // is in the engine's colour; yours and orreryd's differ by icon and ink only.
  O.who = (who) => { const [ic, name] = MAKER[who] || MAKER.orrery; return `<span class="${cls('whotag', MAKER[who] ? who : 'orrery')}">${icon(ic)}<span>${name}</span></span>`; };

  // flags draws what a row may carry beside its words: that the Director is writing it now, and the version that
  // changed it. Nothing else is marked on a line: where a row came from is said in words, in its own cell.
  O.flags = (row) => [
    row.pending && O.chip({ changing: 'being revised', adding: 'being written', removing: 'being removed' }[row.pending], 'live'),
    row.changed && O.chip(`changed in v${row.changed}`, 'new'),
  ].filter(Boolean).join(' ');

  // The length signal's levels: a warning from 41 lines, a stronger one from 61. Never a refusal.
  O.LENGTH = { warn: 41, crit: 61 };
  O.lengthLevel = (n) => (n >= O.LENGTH.crit ? 'crit' : n >= O.LENGTH.warn ? 'warn' : 'ok');
  // lengthMeter draws a LengthMeter: a contract's length above its checks, as a Meter.
  O.lengthMeter = (n, o = {}) => {
    const level = O.lengthLevel(n);
    return O.meter({ name: 'length', value: `${n} lines${level === 'warn' ? ' · long' : level === 'crit' ? ' · very long' : ''}`, pct: o.bare ? undefined : Math.min(100, Math.round((100 * n) / 80)), level, series: 5, title: `${n} lines of rows and prose above the checks. Long from ${O.LENGTH.warn}, very long from ${O.LENGTH.crit}; never refused.` });
  };

  // careChip draws a level of care, or a failure's rating: limited plain, serious yellow, severe red.
  const RATE = { limited: '', serious: 'live', severe: 'bad' };
  O.careChip = (rating) => O.chip(rating, RATE[rating] || '');

  // designFace draws a design's face, as the subject has it: one dot per contract, or its icon before it has any.
  O.designFace = (grid) => (grid && grid.length ? `<span class="${cls('dotgrid', grid.length === 1 ? 'c1' : grid.length <= 4 ? 'c2' : '')}">${each(grid.slice(0, 9), (d) => `<i class="${esc(d || 'quiet')}"></i>`)}</span>` : icon('design'));

  // ---------- the stage strip ----------

  O.DESIGN_STAGES = ['Research', 'Questions', 'Design', 'Steelman', 'Closure', 'Proposed'];
  // dtrack draws a design's stage strip: six stages. at: a stage's name, or 'done'. words: what to say under a stage.
  O.dtrack = (at, tone, words = {}) => {
    const i = at === 'done' ? O.DESIGN_STAGES.length : O.DESIGN_STAGES.indexOf(at);
    return `<nav class="track six" aria-label="where this design is">${each(O.DESIGN_STAGES, (name, k) => {
      const state = k < i ? 'done' : k === i ? 'now' : 'ahead';
      return `<a class="${cls('stage', state, state === 'now' && tone)}" href="#"${attrs({ 'aria-current': state === 'now' ? 'step' : undefined })}><span class="nm">${when(state === 'done', () => icon('check'))}${esc(name)}</span><span class="ds">${esc(words[name] || (state === 'ahead' ? 'not reached' : ''))}</span></a>`;
    })}</nav>${when(O.touch() && words[at], () => `<p class="inote"><span><b class="ink-2">${esc(at)}</b> · ${esc(words[at])}</span></p>`)}`;
  };

  // needs draws a NeedsList: what in this design waits on you, one line each, with where to settle it. Most lead to
  // the conversation, since that is where he answers. list: [{ icon, text, ids, act, go }]
  O.needs = (list) => when(list && list.length, () => `<div class="needs" aria-label="what waits on you here">${each(list, (n) => `<${n.go ? 'a' : 'div'} class="need"${attrs({ href: n.go ? O.go(n.go) : undefined })}>${icon(n.icon || 'question')}<span class="t">${each(n.ids, (id) => `${O.idc(id)} `)}${md(n.text)}</span><span class="end">${esc(n.act || 'Open')}${icon('chevronRight')}</span></${n.go ? 'a' : 'div'}>`)}</div>`);

  // tbl draws a Table whose rows can carry a class and a detail under them. It writes round 6's table markup.
  // rows: [{ cells: [html], class, go, detail, anchor }]
  O.tbl = (cols, head, rows, touch) => `<div class="tbl r8" style="--cols:${cols}${touch ? `;--cols-touch:${touch}` : ''}">`
    + `${when(head, () => `<div class="tr head">${each(head, (h) => `<span>${esc(h)}</span>`)}</div>`)}`
    + each(rows, (r) => `<${r.go ? 'a' : 'div'} class="${cls('tr', r.class)}"${attrs({ href: r.go ? O.go(r.go) : undefined, id: r.anchor })}>${r.cells.join('')}</${r.go ? 'a' : 'div'}>${when(r.detail, () => `<div class="${cls('tr-detail', r.under && 'under')}">${r.detail}</div>`)}`)
    + `</div>`;

  // ---------- research ----------

  const RESEARCH = { running: ['working', 'running'], returned: ['done', 'returned'], blocked: ['held', 'blocked'], failed: ['failed', 'failed'], stopped: ['stopped', 'stopped'] };
  // report draws a ResearchReport: the answer, each claim with its file and line or its NOT FOUND and what was checked,
  // what was not inspected, and the rows of the design that came from it.
  O.report = (r) => `<div class="checks-list report">`
    + `<span class="k">Answer</span><span class="${cls(r.answer === 'NOT FOUND' && 'is-attention')}">${r.answer === 'NOT FOUND' ? `<b>NOT FOUND.</b> ${md(r.answerMore || '')}` : md(r.answer)}</span>`
    + `${when(r.evidence && r.evidence.length, () => `<span class="k">Evidence</span><span class="evs">${each(r.evidence, (e) => `<span class="ev">${e.notFound ? `${O.chip('NOT FOUND', 'attention')} <span>${esc(e.what)}</span><span class="ck">checked: <code>${esc(e.checked)}</code></span>` : `<code>${esc(e.at)}</code><code class="src">${esc(e.text)}</code>`}</span>`)}</span>`)}`
    + `${when(r.notInspected, () => `<span class="k">Not inspected</span><span>${md(r.notInspected)}</span>`)}`
    + `${when(r.repro, () => `<span class="k">Reproduction</span><span><code>${esc(r.repro)}</code>${when(r.reproNote, () => ` <span class="ink-3">${esc(r.reproNote)}</span>`)}</span>`)}`
    + `${when(r.blocked, () => `<span class="k">Blocked</span><span class="is-attention">${md(r.blocked)}</span>`)}`
    + `${when(r.error, () => `<span class="k">Failed</span><span class="is-bad">${md(r.error)}</span>`)}`
    + `${when(r.became && r.became.length, () => `<span class="k">Became</span><span>${each(r.became, (b) => `<span class="ink-3">${esc(b.c)}</span> ${O.idc(b.id)} ${esc(b.text)}<br>`)}</span>`)}`
    + `</div>`;

  // researchList draws the design's research: one row per step the Director started. r: { name, q, state, answer,
  //   answerMore, clock, age, doing, evidence, notInspected, blocked, error, became, open, again }
  O.researchList = (list) => O.tbl('auto minmax(0, 1fr) auto', null, (list || []).map((r) => {
    const [glyph, word] = RESEARCH[r.state] || RESEARCH.returned;
    const nf = r.answer === 'NOT FOUND' || (r.evidence || []).some((e) => e.notFound);
    const line2 = r.state === 'running' ? `<span class="is-live mach">${esc(r.doing || 'reading')}</span>`
      : r.state === 'blocked' ? `<span class="is-attention">Blocked: ${esc(r.blockedShort || 'a required action was not performed')}</span>`
        : r.state === 'failed' ? `<span class="is-bad">The step failed: ${esc(r.errorShort || 'no report')}</span>`
          : r.answer === 'NOT FOUND' ? `<span class="is-attention">NOT FOUND.</span> ${esc(r.answerMore || '')}` : md(r.answer || '');
    return {
      class: r.open ? 'cur' : '',
      cells: [O.stateGlyph(glyph), `<span class="rq"><span class="strong">${esc(r.q)}</span><span class="ans">${line2}</span></span>`,
        `<span class="end">${when(nf && r.state === 'returned', () => O.chip(r.answer === 'NOT FOUND' ? 'not found' : '1 not found', 'attention'))}${when(r.again, () => O.chip('started again', 'live'))}<span class="id">${esc(r.state === 'running' ? r.clock : r.age || word)}</span>${icon(r.open ? 'chevronDown' : 'chevronRight')}</span>`],
      detail: r.open ? O.report(r) : '',
    };
  }), 'auto minmax(0, 1fr) auto');

  // ---------- questions ----------

  // qthread draws a QuestionThread: one question with its own small conversation. It is drawn in two places from the
  // same data, where the Director asked it in the conversation and in the design (or the contract that carries it),
  // and an answer given in either shows in both. It builds on round 6's Ask: the same rail and ground, the options
  // listed with the recommended one marked. Under them is the thread: what he typed about this question and what the
  // Director said back; then an answer box of its own, and Accept, which takes the recommendation and is the same as
  // typing it. He never has to answer several questions in one message.
  // q: { id, n, asked, q, more, short, contract, concerns, opts: [{ name, desc, rec, why }],
  //   thread: [{ by: 'you' | 'director', at, where: 'the conversation' | 'the design', text }],
  //   draft (what is typed in its box), focused, sending, error, waiting (the Director is reading what he typed),
  //   answer, by: 'you' | 'director', at, how: 'accepted' | 'answer' | 'reply', where, words, reason, openThread }
  // o: { where: 'convo' | 'design', convoGo, designGo (the scenario that draws the other place) }
  O.qthread = (q, o = {}) => {
    const here = o.where === 'convo' ? 'convo' : 'design';
    const thread = q.thread || [];
    const rec = (q.opts || []).find((x) => x.rec);
    const msgs = () => `<div class="qt-thread" aria-label="about ${esc(q.id)}">${each(thread, (m) => `<div class="${cls('qt-msg', m.by === 'director' ? 'director' : 'you')}">${O.who(m.by)}<span class="at">${esc(m.at)}${when(m.where, () => ` · in ${esc(m.where)}`)}</span><span class="tx">${md(m.text)}</span></div>`)}</div>`;
    const other = `<a class="link qt-other" href="${O.go(here === 'convo' ? (o.designGo || 'design-questions-answered') : (o.convoGo || 'design-questions'))}">${here === 'convo' ? 'also in the design' : 'also in the conversation'}</a>`;
    if (q.answer) {
      const how = q.by === 'director' ? md(q.reason || '')
        : q.how === 'accepted' ? `you accepted the recommendation, in ${esc(q.where || 'the conversation')}`
          : q.how === 'reply' ? `from your reply in the conversation: “${md(q.words || '')}”`
            : `from your answer in ${esc(q.where || 'the conversation')}: “${md(q.words || '')}”`;
      return `<div class="${cls('ask', 'folded', 'qline', 'qthread', q.by === 'director' && 'convo')}"${attrs({ id: here === 'design' ? q.id : undefined })}><span class="lbl">${q.by === 'director' ? 'The Director settled' : 'You settled'}</span>${O.idc(q.id)}<span class="qq">${md(q.short || q.q)}</span><b class="qa">${md(q.answer)}</b>`
        + `${when(q.at, () => `<span class="ink-3">· ${esc(q.at)}</span>`)}<span class="why">${how}</span>`
        + `${when(thread.length, () => `<button class="fold-line">${icon(q.openThread ? 'chevronDown' : 'chevronRight')}<span>${thread.length} ${thread.length === 1 ? 'message' : 'messages'} about it</span></button>${when(q.openThread, msgs)}`)}</div>`;
    }
    const state = q.waiting ? O.chip('the Director is reading your answer', 'live')
      : thread.length && thread[thread.length - 1].by === 'director' ? O.chip('the Director answered you', 'attention') : '';
    const box = `<div class="qt-foot"><div class="${cls('field', 'qt-box', q.focused && 'focused')}">${q.draft ? `${esc(q.draft)}${when(q.focused, '<span class="caret"></span>')}` : `${when(q.focused, '<span class="caret"></span>')}<span class="ink-4">Answer ${esc(q.id)}, or ask about it</span>`}</div>`
      + `${O.btn('Send', { variant: q.draft ? 'primary' : '', icon: 'send', iconOnly: true, state: q.draft && !q.sending ? '' : 'disabled', tip: `Send as your answer to ${q.id}` })}`
      + `${when(rec, () => O.btn(`Accept: ${rec.name}`, { variant: q.draft ? '' : 'primary', icon: 'check', state: q.sending ? 'disabled' : '', tip: 'Takes the recommendation. The same as typing it.' }))}${when(q.sending, '<span class="inote">sending…</span>')}</div>`;
    return `<section class="ask qthread"${attrs({ id: here === 'design' ? q.id : undefined, 'aria-label': `question ${q.id}` })}>`
      + `<div class="head"><span class="lbl">Asks you</span>${O.idc(q.id)}<span class="cut">the Director · ${esc(q.asked || '')}${when(q.contract, () => ` · ${esc(q.contract)}`)}</span><span class="end">${state}${other}</span></div>`
      + `<div class="q prose"><p>${md(q.q)}</p>${when(q.more, () => `<p class="qmore">${md(q.more)}</p>`)}</div>`
      + `${when(q.concerns && q.concerns.length, () => `<div class="ctx-chips">${each(q.concerns, (id) => `<span class="chip">concerns ${O.idc(id)}</span>`)}</div>`)}`
      + `${when(q.opts && q.opts.length, () => `<div class="opts qopts">${each(q.opts, (x, i) => `<button class="opt" title="Answers ${esc(q.id)} with this"><span class="kbd attn">${'abcdef'[i]}</span><span class="nm">${md(x.name)}</span>${when(x.rec, () => O.chip('recommended'))}${when(x.desc, () => `<span class="ds">${md(x.desc)}</span>`)}${when(x.rec && x.why, () => `<span class="ds">Why: ${md(x.why)}</span>`)}</button>`)}</div>`)}`
      + `${when(thread.length, msgs)}${box}${when(q.error, () => O.inote(q.error, 'error'))}</section>`;
  };

  // questionList draws questions as threads: the open ones first, then the settled ones.
  O.questionList = (list, o = {}) => each((list || []).filter((q) => !q.answer), (q) => O.qthread(q, o)) + each((list || []).filter((q) => q.answer), (q) => O.qthread(q, o));

  // ---------- approaches ----------

  // approaches draws the approaches the Director compared: two or three, the same facts for each, the recommended one
  // marked, and the one chosen with who chose it. It is a record; the choice is made in the conversation.
  // a: { list: [{ name, rec, shape, cost, wins, loses, reconsider, evidence }], chosen (index), by, words, at }
  O.approaches = (a) => {
    const chosen = a.chosen !== undefined;
    const card = (x, i) => `<div class="${cls('appr-card', x.rec && 'rec', chosen && a.chosen === i && 'chosen', chosen && a.chosen !== i && 'lost')}">`
      + `<span class="ah"><span class="nm">${esc(x.name)}</span>${when(x.rec, () => O.chip('recommended'))}${when(chosen && a.chosen === i, () => O.chip('chosen', 'ok', 'check'))}</span>`
      + `<span class="ak">Shape</span><span class="av">${md(x.shape)}</span>`
      + `<span class="ak">Costs</span><span class="av">${md(x.cost)}</span>`
      + `${when(x.wins, () => `<span class="ak">Why this one</span><span class="av">${md(x.wins)}</span>`)}`
      + `${when(x.loses, () => `<span class="ak">Where it loses</span><span class="av">${md(x.loses)}</span>`)}`
      + `${when(x.reconsider, () => `<span class="ak">Reconsider when</span><span class="av">${md(x.reconsider)}</span>`)}`
      + `${when(x.evidence && x.evidence.length, () => `<span class="ak">From research</span><span class="av">${each(x.evidence, (e) => `<span class="chip">${icon('search')}${esc(e)}</span> `)}</span>`)}`
      + `</div>`;
    return `<div class="appr">${each(a.list, card)}</div>`
      + (chosen ? `<p class="inote"><span>${O.by(a.by || 'you', { verb: 'Chosen', at: a.at, reason: a.words || a.reason })}</span></p>`
        : `<p class="inote"><span>Put to you in the conversation ${esc(a.asked || '')}. The Director goes on with the recommended one unless you say otherwise.</span></p>`);
  };

  // ---------- the steelman ----------

  // The six verdicts in plain words, each with its chip's tone and icon. The machine's word is the chip's title.
  O.VERDICTS = {
    READY: ['ready', 'ok', 'check'], REVISE: ['revise', '', 'edit'], NEEDS_DECISION: ['needs your decision', 'attention', 'question'], BLOCKED: ['blocked', 'bad', 'cross'],
    STILL_OPEN: ['still open', '', 'question'], CHANGE_INDUCED_CONCERN: ['a change raised a concern', '', 'warn'],
  };
  O.verdict = (v) => { const [word, tone, ic] = O.VERDICTS[v]; return `<span class="${cls('chip', tone)}" title="the steelman returned ${esc(v)}">${icon(ic)}${esc(word)}</span>`; };

  // budget draws the SteelmanBudget: one discovery, at most one closure, each a cell that says whether it is left,
  // running, used and how it came back, or will not be used. It has no control: the Director runs both.
  // pass: { state: 'left' | 'running' | 'used' | 'failed' | 'blocked' | 'unused', verdict, at, clock, why }
  O.budget = (b) => {
    const cell = (name, p = {}, leftWords) => {
      const st = p.state || 'left';
      const look = st === 'running' ? 'now live' : st === 'failed' || st === 'blocked' ? 'now bad' : st === 'used' ? (p.verdict === 'READY' ? 'done' : 'done spent') : st === 'unused' ? 'done spent' : 'ahead';
      const words = st === 'running' ? `running · ${p.clock || ''}` : st === 'failed' ? `the step failed ${p.at || ''} · still 1 left` : st === 'blocked' ? `came back blocked ${p.at || ''} · still 1 left`
        : st === 'used' ? `used ${p.at || ''} · ${(O.VERDICTS[p.verdict] || [''])[0]}` : st === 'unused' ? (p.why || 'not used') : leftWords;
      return `<div class="${cls('stage', look)}"><span class="nm">${when(st === 'used', () => icon('check'))}${when(st === 'unused', () => icon('lock'))}${esc(name)}</span><span class="ds">${esc(words)}</span></div>`;
    };
    return `<div class="track two budget" role="group" aria-label="the steelman's budget: one discovery, at most one closure">${cell('Discovery · 1', b.discovery, '1 left · the Director runs it when the drafts are whole')}${cell('Closure · at most 1', b.closure, b.discovery && b.discovery.state === 'used' ? '1 left · the Director runs it after revising' : '1 left · after discovery')}</div>`;
  };

  const DISP = { open: ['open', 'attention', 'question'], adopted: ['adopted', '', 'check'], rejected: ['rejected', '', 'cross'], deferred: ['deferred', '', 'clock'] };
  // finding draws a Finding: one of the steelman's numbered findings and its one disposition, with who gave it. The
  // Director adopts what only needs the text changed; a finding that is a choice waits on its question, which is asked
  // in the conversation. f: { id, impact, evidence, change, affects: [{ c, rows }], disp, by, reason, at, revised,
  //   question, closure: { state: 'satisfied' | 'open' | 'concern', text }, after: { state: 'revised' | 'risk', by,
  //   words }, form: 'reject' | 'defer', draft }. o: { frozen, fold }
  O.finding = (f, o = {}) => {
    const disp = f.disp || 'open';
    const [word, tone, ic] = DISP[disp];
    const settled = disp !== 'open';
    const form = f.form === 'reject' || f.form === 'defer';
    const folded = o.fold !== undefined ? o.fold : settled && !form && !f.closure && !f.open;
    const reasonLabel = disp === 'rejected' && f.by !== 'you' ? 'Rejected because: ' : disp === 'deferred' ? 'Deferred until ' : '';
    const head = `<div class="fh">${O.idc(f.id)}<span class="imp">${md(f.impact)}</span><span class="end">${when(o.frozen, () => icon('lock', 'frozen'))}<span class="${cls('chip', tone)}">${icon(ic)}${esc(word)}</span></span></div>`;
    const who = when(settled, () => `<div class="fwho">${O.by(f.by || 'director', { verb: word[0].toUpperCase() + word.slice(1), at: f.at })}${when(f.reason, () => `<span class="why">${f.by === 'you' ? md(f.reason) : `${reasonLabel}${md(f.reason)}`}</span>`)}${when(f.revised, () => `<span class="why">${icon('edit')}${md(f.revised)}</span>`)}</div>`);
    const waits = when(!settled && f.question && !form, () => `<div class="fwho"><span class="why">${icon('question')}Waits on ${O.idc(f.question)}, which has its own box under Questions and in the conversation. The Director recommends an answer.</span></div>`);
    const body = when(!folded, () => `<div class="checks-list fb">`
      + `<span class="k">Affects</span><span>${each(f.affects, (a) => `<span class="chip">${icon('doc')}${esc(a.c)}</span> ${each(a.rows, (id) => `${O.idc(id)} `)}`)}</span>`
      + `<span class="k">Evidence</span><span class="mono">${esc(f.evidence)}</span>`
      + `<span class="k">Smallest change</span><span>${md(f.change)}</span>`
      + `${when(f.closure, () => `<span class="k">Closure</span><span>${f.closure.state === 'satisfied' ? O.chip('satisfied', 'ok', 'check') : f.closure.state === 'concern' ? O.chip('a change raised a concern', '', 'warn') : O.chip('still open', '', 'question')} ${md(f.closure.text || '')}</span>`)}`
      + `${when(f.after, () => `<span class="k">After closure</span><span>${f.after.state === 'risk' ? O.chip('accepted as a risk', '', 'warn') : O.chip('revised; no pass read it', '', 'steel')} ${O.by(f.after.by || 'director')} <span class="why">${md(f.after.words || '')}</span></span>`)}`
      + `</div>`);
    const controls = when(!o.frozen, () => (form
      ? `<div class="ff"><div class="form-row grow"><span class="t-label">${f.form === 'reject' ? 'Why it is rejected' : 'Deferred until: the boundary that reopens it'}</span><div class="field area focused">${esc(f.draft || '')}<span class="caret"></span></div></div>`
        + `${O.btn(f.form === 'reject' ? `Reject ${f.id}` : `Defer ${f.id}`, { variant: 'primary', state: f.draft ? '' : 'disabled' })}${O.btn('Cancel', { variant: 'quiet' })}</div>`
      : when(!folded, () => `<div class="ff quiet">${O.ctl('Talk about this finding', 'chat')}${O.ctl(settled ? 'Decide it differently' : 'Decide it here', 'edit', { tip: 'Adopt, reject with a reason, or defer with a boundary. The Director is told.' })}${when(f.menu, () => O.menu([{ label: 'Adopt', icon: 'check' }, { label: 'Reject, with a reason…', icon: 'cross', hover: true }, { label: 'Defer, with a boundary…', icon: 'clock' }]))}</div>`)));
    return `<div class="${cls('finding', disp, f.by === 'director' && 'convo', folded && 'folded')}" id="${esc(f.id)}">${head}${who}${waits}${body}${controls}</div>`;
  };

  // ledger draws the Ledger: every finding with its one disposition and who gave it, the count of each, and whether
  // it is frozen. l: { findings, frozen (when and why), fold }
  O.ledger = (l) => {
    const n = (d) => l.findings.filter((f) => (f.disp || 'open') === d).length;
    const mine = l.findings.filter((f) => f.by === 'you').length;
    const counts = [['adopted', n('adopted')], ['rejected', n('rejected')], ['deferred', n('deferred')]].filter(([, c]) => c).map(([w, c]) => `${c} ${w}`).join(' · ');
    return `<div class="ledger"><div class="sec sub${n('open') ? ' attention' : ''}">${icon(l.frozen ? 'lock' : 'doc')}<span class="name">${l.frozen ? 'Ledger, frozen' : 'Ledger'}</span><span class="n">${l.findings.length} findings${counts ? ` · ${counts}` : ''}${n('open') ? ` · <b class="is-attention">${n('open')} wait on you</b>` : ''}${mine ? ` · ${mine} decided by you` : ''}</span>`
      + `${when(l.frozen, () => `<span class="rest">${esc(l.frozen)}</span>`)}</div>${each(l.findings, (f) => O.finding(f, { frozen: !!l.frozen, fold: l.fold }))}</div>`;
  };

  // passLine says one pass's result: which pass, its verdict, when, and exactly what it read.
  const passLine = (name, p) => `<p class="passline"><b>${esc(name)}</b> ${p.state === 'running' ? `${O.stateGlyph('working')}<span class="is-live">is reading ${esc(p.read)} · ${esc(p.clock)}</span>` : `returned ${O.verdict(p.verdict)} <span class="ink-3">${esc(p.at)} · ${p.verdict === 'BLOCKED' ? 'was given' : 'read'} ${esc(p.read)}</span>`}</p>`;
  const quoteBlock = (label, text) => `<div class="brief plainb"><span class="lbl">${esc(label)}</span>${O.prose(text)}</div>`;

  // steelman draws the design's Steelman section. It has no control that starts a pass: the Director runs discovery
  // and closure. s: { budget, wait (why nothing runs yet), discovery: { state, verdict, at, clock, read, case,
  //   alternative, coverage, notInspected, blockedOn, error, again }, ledger, closure: { state, verdict, at, clock,
  //   read, delta, concerns, action, coverage, blockedOn, error }, end, endKind }
  O.steelman = (s) => {
    const d = s.discovery || {};
    const c = s.closure || {};
    const notRun = when(!d.state, () => `<p class="inote"><span>${esc(s.wait || 'The Director runs discovery when the drafts are whole.')}</span></p>`);
    const dFailed = when(d.state === 'failed', () => `${O.inote(`The discovery step failed ${d.at}: ${d.error} Nothing was read, so the pass is still left.`, 'error')}<p class="inote"><span>${esc(d.again || 'The Director has started it again.')}</span></p>`);
    const dBody = when(d.state === 'running', () => passLine('Discovery', d))
      + when(d.state === 'used', () => passLine('Discovery', d)
        + when(d.verdict === 'BLOCKED', () => `${O.inote(`Blocked on: ${d.blockedOn}`, 'error')}<p class="inote"><span>Nothing was examined, so the pass is still left. ${esc(d.again || 'The Director is writing the missing part and runs discovery again.')}</span></p>`)
        + when(d.case, () => quoteBlock('Strongest case for this design', d.case))
        + when(d.alternative, () => quoteBlock('Strongest alternative, and when it wins', d.alternative))
        + when(d.verdict === 'READY' && !(s.ledger && s.ledger.findings.length), () => O.inote('No findings. Nothing to change, and closure has nothing to check.', 'ok')));
    const ledger = when(s.ledger && s.ledger.findings.length, () => O.ledger(s.ledger));
    const coverage = (p) => when(p.coverage, () => `<div class="checks-list"><span class="k">Evidence and coverage</span><span>${md(p.coverage)}</span>${when(p.notInspected, () => `<span class="k">Not inspected</span><span>${md(p.notInspected)}</span>`)}</div>`);
    const cBody = when(c.state === 'running', () => `<div class="sec sub">${icon('steel')}<span class="name">Closure</span></div>${passLine('Closure', c)}`)
      + when(c.state === 'failed', () => `<div class="sec sub">${icon('steel')}<span class="name">Closure</span></div>${O.inote(`The closure step failed ${c.at}: ${c.error} Nothing was read, so the pass is still left.`, 'error')}<p class="inote"><span>The Director has started it again.</span></p>`)
      + when(c.state === 'used', () => `<div class="sec sub">${icon('steel')}<span class="name">Closure</span></div>${passLine('Closure', c)}`
        + when(c.delta, () => `<div class="checks-list"><span class="k">What it was told changed</span><span>${md(c.delta)}</span></div>`)
        + when(c.verdict === 'BLOCKED', () => O.inote(`Blocked on: ${c.blockedOn}`, 'error') + `<p class="inote"><span>Nothing was checked, so the pass is still left. The Director runs it again.</span></p>`)
        + when(c.concerns && c.concerns.length, () => `<div class="sec sub">${icon('warn')}<span class="name">Concerns the changes raised</span><span class="n">${c.concerns.length}</span></div>${each(c.concerns, (x) => O.finding({ id: x.id, impact: x.consequence, evidence: x.evidence || '', change: x.change, affects: x.affects, disp: x.disp || 'adopted', by: x.by || 'director', reason: x.reason, after: x.after, open: true }, { frozen: true, fold: false }))}`)
        + when(c.action, () => `<div class="checks-list"><span class="k">What it asks for</span><span>${md(c.action)}</span></div>`)
        + when(c.verdict === 'READY', () => O.inote('Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.', 'ok'))
        + coverage(c));
    const end = when(s.end, () => `<p class="inote ${s.endKind || ''}">${when(s.endKind === 'ok', () => icon('check'))}<span>${md(s.end)}</span></p>`);
    return `${O.budget(s.budget)}${notRun}${dFailed}${dBody}${ledger}${when(d.state === 'used', () => coverage(d))}${cBody}${end}`;
  };

  // ---------- the contracts of a design ----------

  // What a contract's state is called, and its tone, before and after acceptance.
  O.CSTATE = {
    drafting: ['being drafted', 'live'], proposed: ['proposed', 'attention'], ready: ['proposed · nothing left', 'attention'], revising: ['being revised', 'live'],
    refused: ['refused by the checks', 'bad'], accepted: ['accepted', 'ok'], aside: ['set aside', ''],
    waiting: ['waits its turn', ''], blocked: ['cannot start', 'attention'], building: ['building', 'live'], releasing: ['releasing', 'engine'], released: ['released', 'ok'], gaps: ['ended with gaps', 'attention'], stopped: ['stopped', ''],
  };
  const NODE_TONE = { drafting: 'draft', proposed: 'attention', ready: 'attention', revising: 'live', refused: 'bad', accepted: 'ok', aside: 'aside', waiting: 'quiet', blocked: 'attention', building: 'live', releasing: 'engine', released: 'ok', gaps: 'attention', stopped: 'aside' };
  O.dotOf = (c) => ({ draft: 'draft', aside: 'draft', quiet: 'quiet', attention: 'attention', live: 'live', engine: 'engine', ok: 'ok', bad: 'attention' }[NODE_TONE[c.state]] || 'quiet');

  // orderMap draws the StartOrder: every contract as a node, left to right in the order they can start, with a line
  // from each contract to the ones that start after it. It is read, not edited: the Director sets the order. Desk
  // only: on the phone the order is the list under it. list: [{ name, state, after: [{ name }], short }]. o: { cur }
  O.orderMap = (list, o = {}) => {
    if (O.touch() || !list || list.length < 2) return '';
    const W = 164; const H = 44; const GX = 56; const GY = 12; const PAD = 8;
    const wave = {};
    const waveOf = (c, seen = []) => {
      if (wave[c.name] !== undefined) return wave[c.name];
      if (seen.includes(c.name)) return 0;
      const before = (c.after || []).map((a) => list.find((x) => x.name === a.name)).filter(Boolean);
      wave[c.name] = before.length ? 1 + Math.max(...before.map((b) => waveOf(b, [...seen, c.name]))) : 0;
      return wave[c.name];
    };
    list.forEach((c) => waveOf(c));
    const cols = [];
    list.forEach((c) => { (cols[wave[c.name]] = cols[wave[c.name]] || []).push(c); });
    const rows = Math.max(...cols.map((col) => col.length));
    const height = rows * H + (rows - 1) * GY + PAD * 2;
    const width = cols.length * W + (cols.length - 1) * GX + PAD * 2;
    const at = {};
    cols.forEach((col, x) => {
      const top = PAD + ((rows - col.length) * (H + GY)) / 2;
      col.forEach((c, y) => { at[c.name] = { x: PAD + x * (W + GX), y: top + y * (H + GY) }; });
    });
    const edges = list.flatMap((c) => (c.after || []).filter((a) => at[a.name]).map((a) => {
      const from = at[a.name]; const to = at[c.name];
      const x1 = from.x + W; const y1 = from.y + H / 2; const x2 = to.x - 6; const y2 = to.y + H / 2; const mx = (x1 + x2) / 2;
      const pred = list.find((x) => x.name === a.name);
      const kind = pred.state === 'released' ? 'met' : pred.state === 'aside' || pred.state === 'gaps' || pred.state === 'stopped' ? 'broken' : '';
      return `<path class="${cls('edge', kind)}" d="M${x1} ${y1}C${mx} ${y1} ${mx} ${y2} ${x2} ${y2}"/><path class="${cls('edge-tip', kind)}" d="M${x2 - 5} ${y2 - 4}L${x2 + 1} ${y2}L${x2 - 5} ${y2 + 4}"/>`;
    })).join('');
    const nodes = list.map((c) => {
      const p = at[c.name];
      const [word] = O.CSTATE[c.state] || [c.state];
      return `<a href="${O.go(c.go || 'contract-proposed')}"><g class="${cls('node', NODE_TONE[c.state], o.cur === c.name && 'cur')}"><rect x="${p.x}" y="${p.y}" width="${W}" height="${H}" rx="8"/><text class="nn" x="${p.x + 10}" y="${p.y + 18}">${esc(c.name)}</text><text class="ns" x="${p.x + 10}" y="${p.y + 34}">${esc(c.short || word)}</text></g></a>`;
    }).join('');
    return `<div class="omap-wrap"><svg class="omap" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}" role="img" aria-label="the order the contracts start in">${edges}${nodes}</svg></div>`;
  };

  // afterChips draws what a contract starts after: a chip per predecessor, each with its reason as its title.
  O.afterChips = (c) => `<span class="afters">${!(c.after && c.after.length) ? '<span class="ink-3">starts first</span>' : '<span class="ink-3">after</span>'}`
    + each(c.after, (a) => `<span class="${cls('chip', 'after', a.broken && 'attention', a.met && 'ok')}" title="${esc(a.why || '')}">${icon(a.met ? 'check' : 'after')}${esc(a.name)}</span>`) + `</span>`;

  // contractMark draws what leads a contract's row: its document mark before acceptance, its epic's requirement rim
  // after.
  O.contractMark = (c) => (c.rim ? O.rim(c.rim) : `<span class="${cls('cmark2', NODE_TONE[c.state])}">${icon('doc')}</span>`);

  // digest draws a contract in the words the Director uses for it in the conversation: one line per requirement, the
  // steps that cannot be undone, and what is left for him. It is drawn only where a scenario asks for it (proposal P2).
  O.digest = (c) => `<div class="checks-list digest"><span class="k">Requirements</span><span>${each(c.reqs, (r) => `${O.idc(r.id)} ${md(r.text)}<br>`)}</span>`
    + `${when((c.steps || []).some((x) => x.undo === 'none'), () => `<span class="k">Cannot be undone</span><span class="is-bad">${each(c.steps.filter((x) => x.undo === 'none'), (x) => `${md(x.step)}<br>`)}</span>`)}`
    + `${when(c.left && c.left.length, () => `<span class="k">Left for you</span><span class="is-attention">${esc(c.left.join(' · '))}</span>`)}</div>`;

  // contractRows draws the design's contracts as rows, in start order: the mark, the name and what is approved, the
  // level of care, what it starts after, its state and what it needs from you. After acceptance the row is its epic:
  // the rim, and how many requirements are proven. o: { cur }
  O.contractRows = (list, o = {}) => O.tbl('auto minmax(0, 1.5fr) auto minmax(0, 1fr) auto', O.touch() ? null : ['', 'contract', 'care', 'starts', ''], (list || []).map((c) => {
    const [word, tone] = O.CSTATE[c.state] || [c.state, ''];
    return {
      // An accepted contract heads its epic the way a design heads its contracts in the inbox (D17): the row is the
      // block's head, and the epic is in the well inside the block.
      go: c.go || 'contract-proposed', class: cls(o.cur === c.name && 'cur', c.state === 'aside' && 'asided', !c.digest && c.epicRow && 'heads'), under: !c.digest && !!c.epicRow,
      cells: [O.contractMark(c),
        `<span class="rq"><span class="strong">${esc(c.name)}${when(c.version, () => ` <span class="id">v${c.version}</span>`)}</span><span class="ans">${esc(c.title)}</span>${when(c.blocker, () => `<span class="l3 is-attention">${icon('question')}${esc(c.blocker)}</span>`)}${when(c.told, () => `<span class="l3 ink-3">${icon('chat')}${esc(c.told)}</span>`)}</span>`,
        `<span class="cares">${c.care ? O.careChip(c.care) : '<span class="ink-4">not yet rated</span>'}${when(c.lines && O.lengthLevel(c.lines) !== 'ok', () => ` ${O.lengthMeter(c.lines, { bare: true })}`)}</span>`,
        `<span class="wide">${O.afterChips(c)}</span>`,
        `<span class="end full">${O.pill(c.words || word, tone)}${icon('chevronRight')}</span>`],
      detail: c.digest ? O.digest(c.digest) : c.epicRow ? `<div class="owned kidwell" aria-label="the epic of ${esc(c.name)}">${O.epicRow(c.epicRow)}</div>` : '',
    };
  }), 'auto minmax(0, 1fr) auto');

  // ---------- the log ----------

  // dlog draws the design's log, newest first. Every line has the same four parts in the same places: when, who (a
  // WhoTag, so the names line up), what was done, and under it why: his words on his rail, or the Director's reason.
  // On touch the when and the who share the first line and the rest follows under them. list: [{ at, by, text, reason }]
  O.dlog = (list, more) => `<div class="dlog" role="list">${each(list, (h) => `<div class="lg" role="listitem"><span class="at">${esc(h.at)}</span>${O.who(h.by || 'orrery')}<span class="what">${md(h.text)}</span>`
    + `${when(h.reason, () => `<span class="${cls('lwhy', h.by === 'you' && 'said')}">${h.by === 'you' ? `“${md(h.reason)}”` : md(h.reason)}</span>`)}</div>`)}</div>`
    + when(more, () => `<button class="fold-line">${icon('chevronRight')}<span>${esc(more)} earlier</span></button>`);

  // ---------- delegated work ----------

  // delegated says, at the top of a design or a contract, that he handed the decisions to the Director, in the words
  // he used, and what the Director did with them. g: { words, at, n, did, go }
  O.delegated = (g) => `<div class="brief goalb"><span class="lbl">${icon('agent')}Decided for you by the Director</span><span>${O.by('you', { verb: 'Delegated', at: g.at })} <span class="why">“${md(g.words)}”</span></span>`
    + `<span>${md(g.did)}</span>${when(g.go, () => `<a class="link" href="${O.go(g.go)}">What it decided, with its reasons ›</a>`)}</div>`;

  // decided draws what the Director decided for him, by kind, each with its choice and its reason, and the way to the
  // row it touched. list: [{ kind, id, what, choice, reason, c, go }]
  O.DECIDED_KINDS = ['Questions it settled', 'Findings it decided', 'Added rows it kept or struck', 'Contracts it accepted or set aside'];
  O.decided = (list) => each(O.DECIDED_KINDS, (k) => {
    const rows = list.filter((x) => x.kind === k);
    return when(rows.length, () => `<div class="sec sub">${icon('agent')}<span class="name">${esc(k)}</span><span class="n">${rows.length}</span></div>`
      + O.tbl('auto minmax(0, 1fr) minmax(0, 1.3fr) auto', O.touch() ? null : ['', 'what', 'what it chose, and why', ''], rows.map((x) => ({
        go: x.go || 'delegated-contract', class: 'decidedrow',
        cells: [`<span>${x.id ? O.idc(x.id) : ''}</span>`, `<span class="wide"><span class="strong">${md(x.what)}</span>${when(x.c, () => ` <span class="ink-3">· ${esc(x.c)}</span>`)}</span>`,
          `<span class="wide"><b class="is-engine">${md(x.choice)}</b> <span class="why">${md(x.reason)}</span></span>`, `<span class="end">${icon('chevronRight')}</span>`],
      })), 'auto minmax(0, 1fr) auto'));
  });

  // ---------- the design's page ----------

  const LOOK = { Now: ['clock', 'live'], Contracts: ['doc', '4'], 'Contracts and their epics': ['doc', '4'], Steelman: ['steel', '2'], Approach: ['gear', '5'], Questions: ['question', '3'], Research: ['search', '1'], Log: ['retry', '1'], 'Decided for you': ['agent', 'engine'] };
  const sec = (name, o, body) => `<section aria-label="${esc(name)}" id="${esc(o.id || name.toLowerCase().replace(/[^a-z]+/g, '-'))}">${O.sec(name, { icon: (LOOK[name] || [])[0], hue: (LOOK[name] || [])[1], ...o })}${body}</section>`;

  // designBody draws a design's page, newest stage first: what was asked for, the stage strip, now and what waits on
  // you, the contracts, the steelman, the approach, the questions, the research, the log. A part that does not exist
  // yet is not drawn. d: { slug, idea, ideaFrom, conversation, delegated, stage, tone, stageWords, now, needs,
  //   contracts, contractsName, contractsNote, contractsAfter, steelman, approaches, questions, qChat, research, log, logMore, decided, problem }
  O.designBody = (d) => {
    const lede = `<section class="lede" aria-label="what you asked for">${when(d.problem, () => O.inote(d.problem, 'error'))}${when(d.delegated, () => O.delegated(d.delegated))}`
      + `<div class="idea"><span class="lbl">What you asked for</span><p class="summary">${md(d.idea)}</p>${when(d.ideaFrom, () => `<span class="why">${esc(d.ideaFrom)}</span>`)}</div><div class="doors">`
      + `${when(d.conversation, () => `<a class="door" href="${O.go(d.conversationGo || 'subject-design')}">${icon('chat')}<b>Worked in</b><span>${esc(d.conversation)}</span>${icon('chevronRight')}</a>`)}</div></section>`;
    const now = when(d.now || (d.needs && d.needs.length), () => sec('Now', { rest: d.asOf }, `${when(d.now, () => `<p class="now-sentence">${md(d.now)}</p>`)}${O.needs(d.needs)}${d.nowExtra || ''}`));
    const decided = when(d.decided, () => sec('Decided for you', { n: d.decided.length }, O.decided(d.decided)));
    const contracts = when(d.contracts && d.contracts.length, () => sec(d.contractsName || 'Contracts', { id: 'contracts', n: d.contractsNote || d.contracts.length }, `${O.orderMap(d.contracts, { cur: d.cur })}${O.contractRows(d.contracts, { cur: d.cur })}${d.contractsAfter || ''}`));
    const steel = when(d.steelman, () => sec('Steelman', { variant: d.steelmanAttention ? 'attention' : '', n: d.steelmanNote }, O.steelman(d.steelman)));
    const appr = when(d.approaches, () => sec('Approach', { n: d.approaches.chosen === undefined ? `${d.approaches.list.length} compared` : undefined }, O.approaches(d.approaches)));
    const open = (d.questions || []).filter((q) => !q.answer).length;
    const qs = when(d.questions && d.questions.length, () => sec('Questions', { variant: open ? 'attention' : '', n: `${d.questions.length - open} of ${d.questions.length} settled` }, O.questionList(d.questions, { where: 'design', convoGo: d.qChat })));
    const research = when(d.research && d.research.length, () => sec('Research', { n: d.researchNote }, O.researchList(d.research)));
    const log = when(d.log && d.log.length, () => sec('Log', {}, O.dlog(d.log, d.logMore)));
    return `${lede}${O.dtrack(d.stage, d.tone, d.stageWords)}${now}${decided}${contracts}${steel}${appr}${qs}${research}${log}${d.after || ''}`;
  };

  // designPills draws a design's state as pills: what it is doing, and what it needs.
  O.designPills = (d) => each(d.pills, ([text, tone]) => O.pill(text, tone));

  // recordPage draws a thing that was opened: a design, a contract, an epic, or the detail of something running. At
  // the desk it is the card in the middle of the frame, on the side's ground, and its head begins with the mark its row
  // has in the inbox's tree and the word for its kind (p.rowKind, p.rowFace). On touch it is a sheet over the chat, on
  // the same ground, joined to the conversation's head by the bracket that begins at its name in the title (p.kind,
  // p.face). p: { label, kind, face, rowKind, rowFace, here, up, upGo, close, state, cmds, menu, note, band, body, foot,
  //   over, scrollTo, raw }
  O.recordPage = (p) => {
    const body = p.raw ? p.body : `<div class="spage"${attrs({ 'data-scroll-to': p.scrollTo })}><div class="inner">${p.body}</div></div>`;
    if (!O.touch()) {
      const title = O.recordTitle({ kind: p.rowKind || p.kind, face: p.rowFace || p.face, close: p.close, crumbs: p.up ? [{ t: p.up, go: p.upGo }] : [], here: p.here, one: true, state: p.state, cmds: p.cmds, menu: p.menu, note: p.note });
      return O.page({ label: p.label, class: 'rpage', title, pinned: p.band || '', body, foot: p.foot || '', over: p.over });
    }
    const head = `<div class="rechead"><div class="rh1"><span class="pane-kind">${p.face || ''}<span class="rlabel">${esc(p.kind)}</span></span>${when(p.up, () => `<a class="up" href="${O.go(p.upGo)}">${esc(p.up)}</a><span class="sep">/</span>`)}<b class="nm">${esc(p.here)}</b>`
      + `<span class="end">${O.iconBtn('close', 'Close', { go: p.close })}</span></div>${when(p.state, () => `<div class="rh2">${p.state}</div>`)}</div>`;
    return `<div class="${cls('sheet-scrim', 'rec', p.kind === 'running' && 'act')}"><section class="sheet tall" role="dialog" aria-label="${esc(p.label)}">${head}${when(p.note, () => `<div class="page-note">${O.inote(p.note, 'error')}</div>`)}${p.band || ''}${body}${p.foot || ''}</section></div>${p.over || ''}`;
  };

  // designPage draws a design's page. o: { close, over, foot, grid (the dots of its face) }
  O.designPage = (d, o = {}) => {
    const body = d.unavailable
      ? `<div class="blank">${O.inote(d.unavailable, d.loading ? '' : 'error')}${when(!d.loading, () => O.btn('Try again', { icon: 'retry' }))}</div>`
      : O.designBody(d);
    return O.recordPage({
      label: 'design', kind: o.kind || 'working on', face: O.designFace(o.grid || d.grid || (d.contracts || []).map(O.dotOf)), rowKind: 'design', rowFace: icon('design'), here: d.slug, close: o.close || 'subject-design',
      state: O.designPills(d), note: d.cmdError, body, over: o.over, scrollTo: d.scrollTo, foot: o.foot,
    });
  };

  // ---------- a design elsewhere: the inbox, a project's page ----------

  // designRow draws a design in the inbox, inside the block of the conversation that works it, as a block of its own
  // (D13). The design is the block's head (D17) and what it owns is its contents (D18): the design's mark and name are
  // a tab on the well's own ground, the well is the page under the tab with no edge between them, the design's state is
  // the page's first line, and what it owns follows with each leading edge under the design's name: the steps of the
  // design that are running, then each contract until it is accepted and its epic after, with the epic's own steps
  // under the epic. No line.
  // e: { id, slug, count, words, blocker, steps: [runRow data], kids: [epicRow data], fold, go }
  O.designRow = (e, o = {}) => {
    const owns = `${each(e.steps, (k) => O.runRow(k, o.cur === k.id))}${each(e.kids, (k) => O.epicRow(k, { cur: o.cur === k.id, open: o.open === k.id }))}${when(e.fold, () => `<div class="fold-line">${esc(e.fold)}</div>`)}`;
    return `<div class="dgroup" aria-label="${esc(e.slug)}, and its contracts and epics"><a class="${cls('row', 'epic', 'design', o.cur === e.id && 'cur', o.open === e.id && 'open')}" href="${O.go(e.go || e.id)}">`
      + `<span class="dtab"><span class="cmark">${icon('design')}</span><span class="title">${esc(e.slug)}</span></span><span class="age">${esc(e.count || '')}</span><span class="l2">${esc(e.words)}</span>${when(e.blocker, () => `<span class="l3">${icon('question')}${esc(e.blocker)}</span>`)}</a>`
      + `${when(owns, () => `<div class="kidwell" aria-label="what ${esc(e.slug)} owns">${owns}</div>`)}</div>`;
  };

  // designCard draws a design on a project's page, under its conversation: its state, what it is doing, each contract
  // or epic as a line in the well inside the card (D17), and what it needs from you. The design's mark and name are a
  // tab on the well's ground and the well is its page (D18): what the design is doing is the page's first line. d: { slug, tone, state, now, kids: [{ name, state, words, after,
  //   rim, go }], asks: [{ text, act, go }], count, go }
  O.designCard = (d) => `<div class="${cls('wcard', 'dcard', d.tone)}"><div class="dfile"><div class="top"><span class="dtab">${icon('design')}<span class="slug">${esc(d.slug)}</span></span><span class="end">${O.pill(d.state, d.pill === undefined ? d.tone : d.pill)}</span></div>`
    + `${when(d.now || (d.kids && d.kids.length), () => `<div class="dkids kidwell" aria-label="what ${esc(d.slug)} owns">${when(d.now, () => `<p class="now">${esc(d.now)}</p>`)}${each(d.kids, (k) => { const [word, tone] = O.CSTATE[k.state] || [k.state, '']; return `<a class="dkid" href="${O.go(k.go || 'contract-proposed')}">${O.contractMark(k)}<span class="nm">${esc(k.name)}</span><span class="${cls('st', tone && `is-${tone}`)}">${esc(k.words || word)}</span>${when(k.after, () => `<span class="af">${esc(k.after)}</span>`)}${icon('chevronRight')}</a>`; })}</div>`)}</div>`
    + `${each(d.asks, (a) => `<div class="asks">${icon('question')}<span>${esc(a.text)}</span>${O.btn(a.act || 'Open', { go: a.go })}</div>`)}`
    + `<div class="foot"><span>${esc(d.count || '')}</span><a class="link end" href="${O.go(d.go)}">Open the design</a></div></div>`;
})();
