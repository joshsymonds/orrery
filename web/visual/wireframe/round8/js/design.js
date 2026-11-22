// Round 8 wireframe: the design. A design is the structure above the epic: one idea worked in a conversation into
// research, questions, an approach, a steelman ledger and one or more contracts with a start order between them. This
// file draws the design's own page and its parts; contract.js draws a contract. Every function returns HTML, so the
// desk page, the phone page and the catalogue draw one component from one definition.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon, md } = O;

  // ---------- small marks ----------

  // by draws a ByMark: who made a decision. Yours is quiet; the conversation's is marked in the engine's colour, since
  // a decision made for you is the thing to look for. o: { verb, at, reason }
  O.by = (who, o = {}) => {
    const convo = who === 'convo';
    const orrery = who === 'orrery';
    return `<span class="${cls('by', convo ? 'convo' : orrery ? 'orrery' : 'you')}">${icon(convo ? 'agent' : orrery ? 'gear' : 'person')}<span>${o.verb ? `${esc(o.verb)} by ` : ''}${convo ? 'the conversation' : orrery ? 'orrery' : 'you'}${when(o.at, () => ` · ${esc(o.at)}`)}</span></span>`
      + when(o.reason, () => `<span class="why">${convo ? 'Its reason' : 'Your words'}: ${md(o.reason)}</span>`);
  };

  // flags draws a row's RowFlags: the marks that say why a row deserves a second look. Each is a Chip. row: {
  //   changed (a version number), from (ids of the question or finding that shaped it), notFound (the research it rests
  //   on), convo (the conversation decided it), inferred, moved (words), risk, also (other contracts that hold it),
  //   unread (no steelman pass read it), pending ('changing' | 'adding' | 'removing') }
  O.flags = (row) => [
    row.pending && O.chip({ changing: 'being revised', adding: 'being added', removing: 'being removed' }[row.pending], 'live'),
    row.changed && O.chip(`changed in v${row.changed}`, 'new'),
    row.moved && O.chip(row.moved, 'new', 'arrow'),
    ...(row.from || []).map((id) => `<span class="chip">from ${O.idc(id)}</span>`),
    row.notFound && `<span class="chip" title="research: ${esc(row.notFound)}">${icon('warn')}rests on a NOT FOUND</span>`,
    row.inferred && O.chip('inferred, not heard', '', 'warn'),
    row.risk && O.chip('accepted risk', '', 'warn'),
    row.convo && O.chip('decided by the conversation', 'engine', 'agent'),
    row.unread && O.chip('no steelman pass read this', '', 'steel'),
    row.also && row.also.length && `<span class="chip">also in ${esc(row.also.join(', '))}</span>`,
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

  // ---------- the track ----------

  O.DESIGN_STAGES = ['Explore', 'Approach', 'Draft', 'Steelman', 'Accept', 'Build'];
  // dtrack draws a design's Track: six stages. at: a stage's name, or 'done'. words: what to say under a stage.
  O.dtrack = (at, tone, words = {}) => {
    const i = at === 'done' ? O.DESIGN_STAGES.length : O.DESIGN_STAGES.indexOf(at);
    return `<nav class="track six" aria-label="where this design is">${each(O.DESIGN_STAGES, (name, k) => {
      const state = k < i ? 'done' : k === i ? 'now' : 'ahead';
      return `<a class="${cls('stage', state, state === 'now' && tone)}" href="#"${attrs({ 'aria-current': state === 'now' ? 'step' : undefined })}><span class="nm">${when(state === 'done', () => icon('check'))}${esc(name)}</span><span class="ds">${esc(words[name] || (state === 'ahead' ? 'not reached' : ''))}</span></a>`;
    })}</nav>${when(O.touch() && words[at], () => `<p class="inote"><span><b class="ink-2">${esc(at)}</b> · ${esc(words[at])}</span></p>`)}`;
  };

  // needs draws a NeedsList: what in this design waits on you, one line each, with the way to it.
  // list: [{ icon, text, ids, act, go, here }]
  O.needs = (list) => when(list && list.length, () => `<div class="needs" aria-label="what waits on you here">${each(list, (n) => `<${n.go ? 'a' : 'div'} class="need"${attrs({ href: n.go ? O.go(n.go) : undefined })}>${icon(n.icon || 'question')}<span class="t">${each(n.ids, (id) => `${O.idc(id)} `)}${md(n.text)}</span><span class="end">${esc(n.act || 'Open')}${icon('chevronRight')}</span></${n.go ? 'a' : 'div'}>`)}</div>`);

  // tbl draws a Table whose rows can carry a class (struck, pending, attention) and a detail under them. It writes
  // round 6's table markup. rows: [{ cells: [html], class, go, detail }]
  O.tbl = (cols, head, rows, touch) => `<div class="tbl r8" style="--cols:${cols}${touch ? `;--cols-touch:${touch}` : ''}">`
    + `${when(head, () => `<div class="tr head">${each(head, (h) => `<span>${esc(h)}</span>`)}</div>`)}`
    + each(rows, (r) => `<${r.go ? 'a' : 'div'} class="${cls('tr', r.class)}"${attrs({ href: r.go ? O.go(r.go) : undefined, id: r.anchor })}>${r.cells.join('')}</${r.go ? 'a' : 'div'}>${when(r.detail, () => `<div class="tr-detail">${r.detail}</div>`)}`)
    + `</div>`;

  // ---------- research ----------

  // A research step's state, as a session's glyph and a word.
  const RESEARCH = { running: ['working', 'running'], returned: ['done', 'returned'], blocked: ['held', 'blocked'], failed: ['failed', 'failed'], stopped: ['stopped', 'stopped'] };
  // report draws a ResearchReport: the answer, each claim with its file and line or its NOT FOUND and what was checked,
  // what was not inspected, and what the report became in the design. r: see researchList.
  O.report = (r) => `<div class="checks-list report">`
    + `<span class="k">Answer</span><span class="${cls(r.answer === 'NOT FOUND' && 'is-attention')}">${r.answer === 'NOT FOUND' ? `<b>NOT FOUND.</b> ${md(r.answerMore || '')}` : md(r.answer)}</span>`
    + `${when(r.evidence && r.evidence.length, () => `<span class="k">Evidence</span><span class="evs">${each(r.evidence, (e) => `<span class="ev">${e.notFound ? `${O.chip('NOT FOUND', 'attention')} <span>${esc(e.what)}</span><span class="ck">checked: <code>${esc(e.checked)}</code></span>` : `<code>${esc(e.at)}</code><span>${esc(e.text)}</span>`}</span>`)}</span>`)}`
    + `${when(r.notInspected, () => `<span class="k">Not inspected</span><span>${md(r.notInspected)}</span>`)}`
    + `${when(r.repro, () => `<span class="k">Reproduction</span><span><code>${esc(r.repro)}</code>${when(r.reproNote, () => ` <span class="ink-3">${esc(r.reproNote)}</span>`)}</span>`)}`
    + `${when(r.blocked, () => `<span class="k">Blocked</span><span class="is-attention">${md(r.blocked)}</span>`)}`
    + `${when(r.error, () => `<span class="k">Failed</span><span class="is-bad">${md(r.error)}</span>`)}`
    + `${when(r.became && r.became.length, () => `<span class="k">Became</span><span>${each(r.became, (b) => `${O.idc(b.id)} ${esc(b.text)} <span class="ink-3">in ${esc(b.c)}</span><br>`)}</span>`)}`
    + `</div>`;

  // researchList draws the design's research: one row per report. r: { name, q, state, answer, answerMore, clock, age,
  //   doing, facts, evidence: [{ at, text } | { notFound, what, checked }], notInspected, blocked, error, became, open }
  O.researchList = (list) => O.tbl('auto minmax(0, 1fr) auto', null, (list || []).map((r) => {
    const [glyph, word] = RESEARCH[r.state] || RESEARCH.returned;
    const nf = r.answer === 'NOT FOUND' || (r.evidence || []).some((e) => e.notFound);
    const line2 = r.state === 'running' ? `<span class="is-live">${esc(r.doing || 'reading')}</span>`
      : r.state === 'blocked' ? `<span class="is-attention">Blocked: ${esc(r.blockedShort || 'a required action was not performed')}</span>`
        : r.state === 'failed' ? `<span class="is-bad">The step failed: ${esc(r.errorShort || 'no report')}</span>`
          : r.answer === 'NOT FOUND' ? `<span class="is-attention">NOT FOUND.</span> ${esc(r.answerMore || '')}` : md(r.answer || '');
    return {
      class: r.open ? 'cur' : '',
      cells: [O.stateGlyph(glyph), `<span class="rq"><span class="strong">${esc(r.q)}</span><span class="ans">${line2}</span></span>`,
        `<span class="end">${when(nf && r.state === 'returned', () => O.chip(r.answer === 'NOT FOUND' ? 'not found' : '1 not found', 'attention'))}${when(r.state === 'failed', () => O.ctl('Run it again', 'retry'))}<span class="id">${esc(r.state === 'running' ? r.clock : r.age || word)}</span>${icon(r.open ? 'chevronDown' : 'chevronRight')}</span>`],
      detail: r.open ? O.report(r) : '',
    };
  }), 'auto minmax(0, 1fr) auto');

  // ---------- questions ----------

  // qline draws a settled question as one line: who answered, the question, the answer, and the reason when the
  // conversation answered for you. q: { id, q, answer, by, reason, at }
  O.qline = (q) => `<div class="${cls('ask', 'folded', 'qline', q.by === 'convo' && 'convo')}">${q.by === 'convo' && q.unseen ? '<span class="udot" title="you have not looked at this"></span>' : ''}<span class="lbl">${q.by === 'convo' ? 'The conversation answered' : 'You answered'}</span>${O.idc(q.id)}<span class="qq">${md(q.short || q.q)}</span><b class="qa">${md(q.answer)}</b>`
    + `${when(q.at, () => `<span class="ink-3">· ${esc(q.at)}</span>`)}${when(q.reason, () => `<span class="why">${q.by === 'convo' ? 'Its reason' : 'Your words'}: ${md(q.reason)}</span>`)}</div>`;

  // question draws an open question as the Ask: pick, then confirm, with the line that will be recorded.
  // q: { id, q, more, opts, concerns: [ids], contract }. o: { picked, other, n, of, state, error }
  O.question = (q, o = {}) => O.ask({
    variant: 'epic', who: `${q.design || 'tide-alerts'} · ${q.id}${q.contract ? ` · ${q.contract}` : ''}${o.of ? ` · ${o.n} of ${o.of}` : ''}`, age: q.age,
    q: [q.q, ...(q.more ? [q.more] : [])], chips: (q.concerns || []).length ? q.concerns.map((id) => `concerns ${id}`) : undefined,
    opts: q.opts, picked: o.picked, other: o.other, state: o.state, error: o.error, otherHint: 'Say it in your own words. The conversation reads them; nothing is chosen for you.',
    record: o.picked !== undefined ? `${q.id} you: ${q.opts[o.picked].name}` : typeof o.other === 'string' ? `${q.id} you: ${o.other}` : undefined,
  });

  // questionList draws the design's questions: the open ones as lines that lead to their Ask, then the settled ones.
  O.questionList = (list) => each((list || []).filter((q) => !q.answer), (q) => `<a class="need" href="${O.go(q.go || 'design-questions')}">${icon('question')}<span class="t">${O.idc(q.id)} ${md(q.q)}${when(q.contract, () => ` <span class="ink-3">· ${esc(q.contract)}</span>`)}</span><span class="end">Answer${icon('chevronRight')}</span></a>`)
    + each((list || []).filter((q) => q.answer), O.qline);

  // ---------- approaches ----------

  // approaches draws an ApproachCompare: two or three ways to do it, side by side, the recommended one marked. Pick,
  // then confirm. a: { list: [{ name, rec, shape, cost, wins, loses, reconsider, evidence: [research names] }],
  //   picked, chosen (index), by, reason }
  O.approaches = (a) => {
    const chosen = a.chosen !== undefined;
    const card = (x, i) => {
      const picked = a.picked === i;
      const lost = chosen && a.chosen !== i;
      return `<${chosen ? 'div' : 'button'} class="${cls('appr-card', x.rec && 'rec', picked && 'picked', chosen && a.chosen === i && 'chosen', lost && 'lost')}"${attrs({ 'aria-pressed': chosen ? undefined : String(picked) })}>`
        + `<span class="ah">${when(!chosen && !O.touch(), () => O.kbd(i + 1, picked ? 'active' : 'attn'))}<span class="nm">${esc(x.name)}</span>${when(x.rec, () => O.chip('recommended'))}${when(chosen && a.chosen === i, () => O.chip('chosen', 'ok', 'check'))}</span>`
        + `<span class="ak">Shape</span><span class="av">${md(x.shape)}</span>`
        + `<span class="ak">Costs</span><span class="av">${md(x.cost)}</span>`
        + `${when(x.wins, () => `<span class="ak">Why this one</span><span class="av">${md(x.wins)}</span>`)}`
        + `${when(x.loses, () => `<span class="ak">Where it loses</span><span class="av">${md(x.loses)}</span>`)}`
        + `${when(x.reconsider, () => `<span class="ak">Reconsider when</span><span class="av">${md(x.reconsider)}</span>`)}`
        + `${when(x.evidence && x.evidence.length, () => `<span class="ak">From research</span><span class="av">${each(x.evidence, (e) => `<span class="chip">${icon('search')}${esc(e)}</span> `)}</span>`)}`
        + `</${chosen ? 'div' : 'button'}>`;
    };
    const name = a.picked !== undefined ? a.list[a.picked].name : '';
    return `<div class="appr">${each(a.list, card)}</div>`
      + (chosen
        ? `<p class="inote"><span>${O.by(a.by || 'you', { verb: 'Chosen', at: a.at, reason: a.reason })}</span></p>`
        : `<div class="appr-foot">${O.btn(name ? `Choose ${name}` : 'Choose', { variant: 'primary', state: name ? '' : 'disabled' })}${when(name, () => `<div class="record grow"><span class="t-label">Will be recorded</span><code>approach you: ${esc(name)}</code></div>`)}</div>`);
  };

  // ---------- the steelman ----------

  // The six verdicts in plain words, each with its chip's tone and icon. The machine's word is the chip's title.
  O.VERDICTS = {
    READY: ['ready', 'ok', 'check'], REVISE: ['revise', '', 'edit'], NEEDS_DECISION: ['needs your decision', 'attention', 'question'], BLOCKED: ['blocked', 'bad', 'cross'],
    STILL_OPEN: ['still open', 'attention', 'question'], CHANGE_INDUCED_CONCERN: ['a change raised a concern', 'attention', 'warn'],
  };
  O.verdict = (v) => { const [word, tone, ic] = O.VERDICTS[v]; return `<span class="${cls('chip', tone)}" title="the steelman returned ${esc(v)}">${icon(ic)}${esc(word)}</span>`; };

  // budget draws the SteelmanBudget: one discovery, at most one closure, each a cell that says whether it is left,
  // running, used and how it came back, or will not be used. b: { discovery: pass, closure: pass }.
  // pass: { state: 'left' | 'running' | 'used' | 'failed' | 'blocked' | 'unused', verdict, at, clock, why }. A pass that
  // failed or came back blocked examined nothing, so it is still left.
  O.budget = (b) => {
    const cell = (name, p = {}, leftWords) => {
      const st = p.state || 'left';
      const look = st === 'running' ? 'now live' : st === 'failed' || st === 'blocked' ? 'now bad' : st === 'used' ? (p.verdict === 'READY' ? 'done' : 'done spent') : st === 'unused' ? 'done spent' : 'ahead';
      const words = st === 'running' ? `running · ${p.clock || ''}` : st === 'failed' ? `the step failed ${p.at || ''} · still 1 left` : st === 'blocked' ? `came back blocked ${p.at || ''} · still 1 left`
        : st === 'used' ? `used ${p.at || ''} · ${(O.VERDICTS[p.verdict] || [''])[0]}` : st === 'unused' ? (p.why || 'not used') : leftWords;
      return `<div class="${cls('stage', look)}"><span class="nm">${when(st === 'used', () => icon('check'))}${when(st === 'unused', () => icon('lock'))}${esc(name)}</span><span class="ds">${esc(words)}</span></div>`;
    };
    return `<div class="track two budget" role="group" aria-label="the steelman's budget: one discovery, at most one closure">${cell('Discovery · 1', b.discovery, '1 left · not run')}${cell('Closure · at most 1', b.closure, b.discovery && b.discovery.state === 'used' ? '1 left · not run' : '1 left · after discovery')}</div>`;
  };

  const DISP = { open: ['open', 'attention', 'question'], adopted: ['adopted', '', 'check'], rejected: ['rejected', '', 'cross'], deferred: ['deferred', '', 'clock'] };
  // finding draws a Finding: one of the steelman's numbered findings and its one disposition. f: { id, impact, evidence,
  //   change, affects: [{ c, rows }], disp, by, reason, at, revised, question, closure: { state: 'satisfied' | 'open' |
  //   'concern', text }, residual: { state: 'choose' | 'revise' | 'revised' | 'risk', words, by, version }, form:
  //   'reject' | 'defer', draft, unseen }. o: { frozen, fold }
  O.finding = (f, o = {}) => {
    const disp = f.disp || 'open';
    const [word, tone, ic] = DISP[disp];
    const settled = disp !== 'open';
    const folded = o.fold !== undefined ? o.fold : settled && !f.form && !f.closure && !f.open;
    const reasonLabel = disp === 'rejected' ? 'Rejected because' : disp === 'deferred' ? 'Deferred until' : f.by === 'convo' ? 'Its reason' : 'Your words';
    const head = `<div class="fh">${f.by === 'convo' && f.unseen ? '<span class="udot" title="you have not looked at this"></span>' : ''}${O.idc(f.id)}<span class="imp">${md(f.impact)}</span><span class="end">${when(o.frozen, () => icon('lock', 'frozen'))}<span class="${cls('chip', tone)}">${icon(ic)}${esc(word)}</span></span></div>`;
    const who = when(settled, () => `<div class="fwho">${O.by(f.by || 'you', { verb: word[0].toUpperCase() + word.slice(1), at: f.at })}${when(f.reason, () => `<span class="why">${esc(reasonLabel)}: ${md(f.reason)}</span>`)}${when(f.revised, () => `<span class="why">${icon('edit')}${md(f.revised)}</span>`)}</div>`);
    const body = when(!folded, () => `<div class="checks-list fb">`
      + `<span class="k">Affects</span><span>${each(f.affects, (a) => `<span class="chip">${icon('doc')}${esc(a.c)}</span> ${each(a.rows, (id) => `${O.idc(id)} `)}`)}</span>`
      + `<span class="k">Evidence</span><span class="mono">${esc(f.evidence)}</span>`
      + `<span class="k">Smallest change</span><span>${md(f.change)}</span>`
      + `${when(f.closure, () => `<span class="k">Closure</span><span>${f.closure.state === 'satisfied' ? O.chip('satisfied', 'ok', 'check') : f.closure.state === 'concern' ? O.chip('a change raised a concern', 'attention', 'warn') : O.chip('still open', 'attention', 'question')} ${md(f.closure.text || '')}</span>`)}`
      + `</div>`);
    const res = f.residual || {};
    const residual = when(res.state, () => `<div class="ff">${
      res.state === 'choose' ? `<span class="inote"><span>No pass is left. Choose how this ends:</span></span>${O.btn('Have it revised', { icon: 'edit', tip: 'The conversation revises the contract. No steelman pass will read the revision.' })}${O.btn('Accept it as a risk…', { tip: 'The contract is accepted with this left open, and says so.' })}`
        : res.state === 'riskForm' ? `<div class="form-row grow"><span class="t-label">Accepted as a risk, in your words</span><div class="field area focused">${esc(res.draft || '')}<span class="caret"></span></div></div>${O.btn(`Accept ${f.id} as a risk`, { variant: 'primary', state: res.draft ? '' : 'disabled' })}${O.btn('Cancel', { variant: 'quiet' })}`
          : res.state === 'revise' ? `${O.chip('being revised', 'live')}<span class="inote"><span>The conversation is revising ${esc(res.version || '')}. No steelman pass will read it.</span></span>`
            : res.state === 'revised' ? `${O.chip('revised, unread', '', 'steel')}<span class="inote"><span>${md(res.words || '')}</span></span>${O.by(res.by || 'you', { verb: 'Asked for' })}`
              : `${O.chip('accepted risk', '', 'warn')}${O.by(res.by || 'you', { verb: 'Accepted', at: res.at, reason: res.words })}`}</div>`);
    const form = f.form === 'reject' || f.form === 'defer';
    const controls = when(!o.frozen && !res.state, () => (form
      ? `<div class="ff"><div class="form-row grow"><span class="t-label">${f.form === 'reject' ? 'Why it is rejected' : 'Deferred until: the boundary that reopens it'}</span><div class="field area focused">${esc(f.draft || '')}<span class="caret"></span></div></div>`
        + `${O.btn(f.form === 'reject' ? `Reject ${f.id}` : `Defer ${f.id}`, { variant: 'primary', state: f.draft ? '' : 'disabled' })}${O.btn('Cancel', { variant: 'quiet' })}</div>`
      : settled
        ? when(!folded, () => `<div class="ff">${O.ctl('Change the disposition', 'edit')}</div>`)
        : `<div class="ff">${when(f.question, () => `<a class="inote link" href="${O.go('steelman-needs-decision')}"><span>${O.idc(f.question)} asks how. Answer it, or decide here.</span></a>`)}${O.btn('Adopt', { icon: 'check', tip: 'The conversation makes the change, and the contracts it touches gain a version' })}${O.btn('Reject…', { tip: 'Needs your reason' })}${O.btn('Defer…', { tip: 'Needs the boundary that reopens it' })}</div>`));
    return `<div class="${cls('finding', disp, f.by === 'convo' && 'convo', folded && 'folded')}" id="${esc(f.id)}">${head}${who}${body}${residual}${controls}</div>`;
  };

  // ledger draws the Ledger: every finding with its one disposition, the count of each, and whether it is frozen.
  // l: { findings, frozen (when and why), fold }
  O.ledger = (l) => {
    const n = (d) => l.findings.filter((f) => (f.disp || 'open') === d).length;
    const counts = [['adopted', n('adopted')], ['rejected', n('rejected')], ['deferred', n('deferred')]].filter(([, c]) => c).map(([w, c]) => `${c} ${w}`).join(' · ');
    return `<div class="ledger"><div class="sec sub${n('open') ? ' attention' : ''}">${icon(l.frozen ? 'lock' : 'doc')}<span class="name">${l.frozen ? 'Ledger, frozen' : 'Ledger'}</span><span class="n">${l.findings.length} findings${counts ? ` · ${counts}` : ''}${n('open') ? ` · <b class="is-attention">${n('open')} open</b>` : ''}</span>`
      + `${when(l.frozen, () => `<span class="rest">${esc(l.frozen)}</span>`)}</div>${each(l.findings, (f) => O.finding(f, { frozen: !!l.frozen, fold: l.fold }))}</div>`;
  };

  // passLine says one pass's result: which pass, its verdict, when, and exactly which versions it read.
  const passLine = (name, p) => `<p class="passline"><b>${esc(name)}</b> ${p.state === 'running' ? `${O.stateGlyph('working')}<span class="is-live">is reading ${esc(p.read)} · ${esc(p.clock)}</span>` : `returned ${O.verdict(p.verdict)} <span class="ink-3">${esc(p.at)} · ${p.verdict === 'BLOCKED' ? 'was given' : 'read'} ${esc(p.read)}</span>`}</p>`;
  const quoteBlock = (label, text) => `<div class="brief plainb"><span class="lbl">${esc(label)}</span>${O.prose(text)}</div>`;

  // steelman draws the design's Steelman section. s: { budget, canRun, cannot (why not), confirm ('discovery' |
  //   'closure'), reads, discovery: { state, verdict, at, clock, read, case, alternative, decisions: [{ id, text }],
  //   coverage, blockedOn, error }, ledger, closure: { state, verdict, at, clock, read, delta, concerns: [{ id, element,
  //   consequence, residual }], action, coverage, blockedOn, error, skipped }, end }
  O.steelman = (s) => {
    const d = s.discovery || {};
    const c = s.closure || {};
    const run = (which, label, reads, note) => (s.confirm === which
      ? (O.touch() ? O.btn(label, { variant: 'primary', icon: 'steel' })
        : `<span class="confirm"><span>${esc(which === 'closure' ? 'Run the one closure pass? It cannot be run again.' : 'Run the one discovery pass? It cannot be run again.')}</span>${O.btn(which === 'closure' ? 'Run closure' : 'Run discovery', { variant: 'primary' })}${O.btn('Not yet', { variant: 'quiet' })}</span>`)
      : O.btn(`${label}…`, { icon: 'steel', state: s.cannot ? 'disabled' : '' }))
      + `<p class="inote${s.cannot ? ' error' : ''}"><span>${esc(s.cannot || `It reads ${reads}. ${note}`)}</span></p>`;
    const notRun = when(!d.state, () => `<div class="runrow">${run('discovery', 'Run discovery', s.reads, 'One pass: it cannot be run again.')}</div>`);
    const dFailed = when(d.state === 'failed', () => `${O.inote(`The discovery step failed ${d.at}: ${d.error} Nothing was read, so the pass is still left.`, 'error')}<div class="runrow">${O.btn('Run discovery again', { icon: 'retry' })}<p class="inote"><span>It reads ${esc(s.reads)}.</span></p></div>`);
    const dBody = when(d.state === 'running', () => passLine('Discovery', d))
      + when(d.state === 'used', () => passLine('Discovery', d)
        + when(d.verdict === 'BLOCKED', () => `${O.inote(`Blocked on: ${d.blockedOn}`, 'error')}<p class="inote"><span>Nothing was examined, so the pass is still left. Once the contract says it, run discovery again.</span></p><div class="runrow">${O.btn('Run discovery again…', { icon: 'retry', state: 'disabled' })}<p class="inote"><span>Closed until ${esc(d.until || 'the missing part is written')}.</span></p></div>`)
        + when(d.case, () => quoteBlock('Strongest case for this design', d.case))
        + when(d.alternative, () => quoteBlock('Strongest alternative, and when it wins', d.alternative))
        + when(d.decisions && d.decisions.length, () => `<div class="sec sub attention">${icon('question')}<span class="name">Decisions it asks of you</span><span class="n">${d.decisions.length}</span></div>${O.needs(d.decisions.map((x) => ({ icon: 'question', ids: [x.id], text: x.text, act: x.answered ? 'Answered' : 'Answer', go: x.go || 'steelman-needs-decision' })))}`)
        + when(d.verdict === 'READY' && !(s.ledger && s.ledger.findings.length), () => O.inote('No findings. Nothing to change, and closure has nothing to check.', 'ok')));
    const ledger = when(s.ledger && s.ledger.findings.length, () => O.ledger(s.ledger));
    const coverage = (p) => when(p.coverage, () => `<div class="checks-list"><span class="k">Evidence and coverage</span><span>${md(p.coverage)}</span>${when(p.notInspected, () => `<span class="k">Not inspected</span><span>${md(p.notInspected)}</span>`)}</div>`);
    const closureRun = when(d.state === 'used' && d.verdict !== 'BLOCKED' && !c.state && s.canClose, () => `<div class="sec sub">${icon('steel')}<span class="name">Closure</span></div><div class="runrow">${run('closure', 'Run closure', s.closeReads, 'It checks them against the ledger as it stands, and freezes the ledger. One pass: it cannot be run again.')}${when(!s.cannot, () => O.btn('Go on without closure', { variant: 'quiet', tip: 'The contracts can be accepted with no closure pass. The ledger freezes at the first acceptance.' }))}</div>`);
    const cBody = when(c.state === 'running', () => `<div class="sec sub">${icon('steel')}<span class="name">Closure</span></div>${passLine('Closure', c)}`)
      + when(c.state === 'failed', () => `<div class="sec sub">${icon('steel')}<span class="name">Closure</span></div>${O.inote(`The closure step failed ${c.at}: ${c.error} Nothing was read, so the pass is still left.`, 'error')}<div class="runrow">${O.btn('Run closure again', { icon: 'retry' })}</div>`)
      + when(c.state === 'used', () => `<div class="sec sub${c.verdict === 'READY' ? '' : ' attention'}">${icon('steel')}<span class="name">Closure</span></div>${passLine('Closure', c)}`
        + when(c.delta, () => `<div class="checks-list"><span class="k">What it was told changed</span><span>${md(c.delta)}</span></div>`)
        + when(c.verdict === 'BLOCKED', () => O.inote(`Blocked on: ${c.blockedOn}`, 'error') + `<p class="inote"><span>Nothing was checked, so the pass is still left.</span></p><div class="runrow">${O.btn('Run closure again…', { icon: 'retry' })}</div>`)
        + when(c.concerns && c.concerns.length, () => `<div class="sec sub attention">${icon('warn')}<span class="name">Concerns the changes raised</span><span class="n">${c.concerns.length}</span></div>${each(c.concerns, (x) => O.finding({ id: x.id, impact: x.consequence, evidence: x.evidence || '', change: x.change, affects: x.affects, disp: 'open', residual: x.residual, open: true }, { frozen: true, fold: false }))}`)
        + when(c.action, () => `<div class="checks-list"><span class="k">What it asks for</span><span>${md(c.action)}</span></div>`)
        + when(c.verdict === 'READY', () => O.inote('Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.', 'ok'))
        + coverage(c));
    const end = when(s.end, () => `<p class="inote ${s.endKind || ''}">${when(s.endKind === 'ok', () => icon('check'))}<span>${md(s.end)}</span></p>`);
    return `${O.budget(s.budget)}${notRun}${dFailed}${dBody}${ledger}${when(d.state === 'used', () => coverage(d))}${closureRun}${cBody}${end}`;
  };

  // ---------- the contracts of a design ----------

  // What a contract's state is called, and its tone, before and after acceptance.
  O.CSTATE = {
    drafting: ['being drafted', 'live'], proposed: ['proposed', 'attention'], ready: ['ready to accept', 'attention'], revising: ['being revised', 'live'],
    refused: ['refused by the checks', 'bad'], accepted: ['accepted', 'ok'], aside: ['set aside', ''],
    waiting: ['waits its turn', ''], blocked: ['cannot start', 'attention'], building: ['building', 'live'], releasing: ['releasing', 'engine'], released: ['released', 'ok'], gaps: ['ended with gaps', 'attention'], stopped: ['stopped', ''],
  };
  const NODE_TONE = { drafting: 'draft', proposed: 'attention', ready: 'attention', revising: 'live', refused: 'bad', accepted: 'ok', aside: 'aside', waiting: 'quiet', blocked: 'attention', building: 'live', releasing: 'engine', released: 'ok', gaps: 'attention', stopped: 'aside' };
  O.dotOf = (c) => ({ draft: 'draft', aside: 'draft', quiet: 'quiet', attention: 'attention', live: 'live', engine: 'engine', ok: 'ok', bad: 'attention' }[NODE_TONE[c.state]] || 'quiet');

  // orderMap draws the StartOrder: every contract as a node, left to right in the order they can start, with a line
  // from each contract to the ones that start after it. Desk only: on the phone the order is the list under it.
  // list: [{ name, state, after: [{ name }], words }]. o: { cur }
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

  // afterChips draws what a contract starts after: a chip per predecessor, each with its reason as its title. With
  // o.edit each chip can be taken off, and a control adds one. o: { edit, menu (the add menu is open), others }
  O.afterChips = (c, o = {}) => {
    const none = !(c.after && c.after.length);
    return `<span class="afters">${none ? '<span class="ink-3">starts first</span>' : `<span class="ink-3">after</span>`}`
      + each(c.after, (a) => `<span class="${cls('chip', 'after', a.broken && 'attention', a.met && 'ok')}" title="${esc(a.why || '')}">${icon(a.met ? 'check' : 'after')}${esc(a.name)}${when(o.edit, () => `<button class="x" aria-label="Stop starting after ${esc(a.name)}">${icon('close')}</button>`)}</span>`)
      + when(o.edit, () => `<span class="rowctl">${O.ctl('after…', 'plus', { tip: 'Start this contract after another has released' })}${when(o.menu, () => O.edgeMenu(c, o.others))}</span>`)
      + `</span>`;
  };

  // edgeMenu draws the menu that adds a start-after: each other contract of the design; one that would make a loop is
  // disabled and says so.
  O.edgeMenu = (c, others) => `<div class="menu two" role="menu"><div class="menu-head">Start ${esc(c.name)} after</div>${each(others, (x) => `<button class="${cls('menu-item', x.loop && 'off', x.hover && 'hover')}" role="menuitem"${x.loop ? ' disabled' : ''}>${icon('after')}<span>${esc(x.name)}</span><span class="sub">${esc(x.loop ? `would make a loop: ${x.name} starts after ${c.name}` : x.have ? 'already starts after it' : x.sub || '')}</span></button>`)}</div>`;

  // contractMark draws what leads a contract's row: its document mark before acceptance, its epic's gauge after.
  O.contractMark = (c) => (c.gauge ? O.gauge(c.gauge) : `<span class="${cls('cmark2', NODE_TONE[c.state])}">${icon('doc')}</span>`);

  // contractRows draws the design's contracts as rows, in start order: the mark, the name and what is approved, the
  // level of care, what it starts after, its state and what it needs from you. o: { edit (the order is being changed:
  //   every start-after can be taken off or added), menuOn (the contract whose add menu is open), others, cur }
  O.contractRows = (list, o = {}) => O.tbl('auto minmax(0, 1.5fr) auto minmax(0, 1fr) auto', O.touch() ? null : ['', 'contract', 'care', 'starts', ''], (list || []).map((c) => {
    const [word, tone] = O.CSTATE[c.state] || [c.state, ''];
    return {
      go: o.edit ? undefined : c.go || 'contract-proposed', class: cls(o.cur === c.name && 'cur', c.state === 'aside' && 'asided'),
      cells: [O.contractMark(c),
        `<span class="rq"><span class="strong">${esc(c.name)}${when(c.version, () => ` <span class="id">v${c.version}</span>`)}</span><span class="ans">${esc(c.title)}</span>${when(c.blocker, () => `<span class="l3 is-attention">${icon('question')}${esc(c.blocker)}</span>`)}</span>`,
        `<span class="cares">${c.care ? O.careChip(c.care) : '<span class="ink-4">not yet rated</span>'}${when(c.lines && O.lengthLevel(c.lines) !== 'ok', () => ` ${O.lengthMeter(c.lines, { bare: true })}`)}</span>`,
        `<span class="wide">${O.afterChips(c, { edit: !!o.edit, menu: o.menuOn === c.name, others: o.others })}</span>`,
        `<span class="end full">${O.pill(c.words || word, tone)}${when(!o.edit, () => icon('chevronRight'))}</span>`],
      detail: c.detail || '',
    };
  }), 'auto minmax(0, 1fr) auto');

  // ---------- the log ----------

  // dlog draws the design's log: what was decided, when, and by whom, newest first. A line the conversation decided
  // carries its mark. list: [{ at, by, text }]
  O.dlog = (list, more) => `<div class="happen dlog">${each(list, (h) => `<div class="h"><span class="at">${esc(h.at)}</span><span>${h.by ? `${O.by(h.by)} ` : ''}${md(h.text)}${when(h.reason, () => ` <span class="why">${h.by === 'convo' ? 'Its reason' : 'Your words'}: ${md(h.reason)}</span>`)}</span></div>`)}</div>`
    + when(more, () => `<button class="fold-line">${icon('chevronRight')}<span>${esc(more)} earlier</span></button>`);

  // ---------- a goal-file run ----------

  // goalBanner says, at the top of a design or a contract a goal file drove, that nobody was asked, and how many
  // decisions were made for you. g: { file, n, unseen, ended }
  O.goalBanner = (g) => `<div class="brief goalb"><span class="lbl">${icon('file')}Ran from a goal file · nobody was asked</span><span><code>${esc(g.file)}</code>${when(g.ended, () => ` · ${esc(g.ended)}`)}</span>`
    + `<span>The conversation made <b>${g.n} decisions</b> for you${g.unseen ? `; <b class="is-new">${g.unseen} you have not looked at</b>` : '; you have looked at every one'}.</span>${when(g.go, () => `<a class="link" href="${O.go(g.go)}">Read what it decided ›</a>`)}</div>`;

  // decided draws the DecidedList: every decision the conversation made for you in a goal-file run, by kind, each with
  // its choice and its reason, and the way to the row it touched. list: [{ kind, id, what, choice, reason, c, unseen, go }]
  O.decided = (list) => {
    const kinds = ['Questions it answered', 'Assumptions it made', 'Findings it decided', 'Added rows it kept or struck', 'Contracts it accepted or set aside'];
    return each(kinds, (k) => {
      const rows = list.filter((x) => x.kind === k);
      return when(rows.length, () => `<div class="sec sub">${icon('agent')}<span class="name">${esc(k)}</span><span class="n">${rows.length}</span></div>`
        + O.tbl('auto auto minmax(0, 1fr) minmax(0, 1.2fr) auto', O.touch() ? null : ['', '', 'what', 'its choice, and its reason', ''], rows.map((x) => ({
          go: x.go || 'goal-contract', class: 'decidedrow',
          cells: [`<span>${x.unseen ? '<span class="udot" title="you have not looked at this"></span>' : '<span class="udot seen"></span>'}</span>`, `<span>${x.id ? O.idc(x.id) : ''}</span>`, `<span class="wide"><span class="strong">${md(x.what)}</span>${when(x.c, () => ` <span class="ink-3">· ${esc(x.c)}</span>`)}</span>`,
            `<span class="wide"><b class="is-engine">${md(x.choice)}</b> <span class="why">${md(x.reason)}</span></span>`, `<span class="end">${icon('chevronRight')}</span>`],
        })), 'auto auto minmax(0, 1fr) auto'));
    });
  };

  // ---------- the design's page ----------

  const LOOK = { Now: ['clock', 'live'], Contracts: ['doc', '4'], Steelman: ['steel', '2'], Approach: ['gear', '5'], Questions: ['question', '3'], Research: ['search', '1'], Log: ['retry', '1'], 'Decided without you': ['agent', 'engine'] };
  const sec = (name, o, body) => `<section aria-label="${esc(name)}" id="${esc(name.toLowerCase().replace(/[^a-z]+/g, '-'))}">${O.sec(name, { icon: (LOOK[name] || [])[0], hue: (LOOK[name] || [])[1], ...o })}${body}</section>`;

  // designBody draws a design's page, newest stage first: what you asked for, the track, now and what waits on you,
  // the contracts, the steelman, the approach, the questions, the research, the log. A part that does not exist yet is
  // not drawn. d: { slug, idea, ideaBy, conversation, goal, stage, tone, stageWords, now, ask, needs, contracts,
  //   contractsNote, map, steelman, approaches, questions, research, log, logMore, decided, edit, menu, others, problem }
  O.designBody = (d) => {
    const lede = `<section class="lede" aria-label="what you asked for">${when(d.problem, () => O.inote(d.problem, 'error'))}${when(d.goal, () => O.goalBanner(d.goal))}`
      + `<div class="${cls('idea', d.goal && 'fromgoal')}"><span class="lbl">${d.goal ? 'What the goal file asks for' : 'What you asked for'}</span><p class="summary">${md(d.idea)}</p></div><div class="doors">`
      + `${when(d.conversation, () => `<a class="door" href="${O.go(d.conversationGo || 'design-research')}">${icon('chat')}<b>Worked from</b><span>${esc(d.conversation)}</span>${icon('chevronRight')}</a>`)}`
      + `${when(d.goal, () => `<span class="door">${icon('file')}<b>Goal file</b><span class="mono">${esc(d.goal.file)}</span></span>`)}</div></section>`;
    const now = when(d.now || d.ask || (d.needs && d.needs.length), () => sec('Now', { rest: d.asOf }, `${when(d.now, () => `<p class="now-sentence">${md(d.now)}</p>`)}${d.ask || ''}${O.needs(d.needs)}${d.nowExtra || ''}`));
    const decided = when(d.decided, () => sec('Decided without you', { n: `${d.decided.length} · ${d.decided.filter((x) => x.unseen).length} not looked at`, rest: O.touch() ? '' : O.btn('Mark all as looked at', { variant: 'quiet' }) }, O.decided(d.decided)));
    const contracts = when(d.contracts && d.contracts.length, () => sec('Contracts', { n: d.contractsNote || d.contracts.length, rest: d.contractsRest }, `${O.orderMap(d.contracts, { cur: d.cur })}${O.contractRows(d.contracts, { edit: d.edit, menuOn: d.menuOn, others: d.others, cur: d.cur })}${d.contractsAfter || ''}`));
    const steel = when(d.steelman, () => sec('Steelman', { variant: d.steelmanAttention ? 'attention' : '', n: d.steelmanNote }, O.steelman(d.steelman)));
    const appr = when(d.approaches, () => sec('Approach', { variant: d.approaches.chosen === undefined && d.stage === 'Approach' ? 'attention' : '', n: d.approaches.chosen === undefined ? `${d.approaches.list.length} compared` : undefined }, O.approaches(d.approaches)));
    const qs = when(d.questions && d.questions.length, () => sec('Questions', { n: `${d.questions.filter((q) => q.answer).length} of ${d.questions.length} answered` }, O.questionList(d.questions)));
    const research = when(d.research && d.research.length, () => sec('Research', { n: d.researchNote }, O.researchList(d.research)));
    const log = when(d.log && d.log.length, () => sec('Log', {}, O.dlog(d.log, d.logMore)));
    return `${lede}${O.dtrack(d.stage, d.tone, d.stageWords)}${now}${decided}${contracts}${steel}${appr}${qs}${research}${log}${d.after || ''}`;
  };

  // designPills draws a design's state as pills: what it is doing, and what it needs.
  O.designPills = (d) => each(d.pills, ([text, tone]) => O.pill(text, tone));

  // recordPage draws a record's page for the frame it is in: at the desk the panel its tile opens beside the
  // conversation; on the phone a page of its own. p: { label, here, crumbs, crumbsDesk, up, back, close, state, cmds,
  //   menu, note, band, body, foot, over, scrollTo }
  O.recordPage = (p) => {
    const touch = O.touch();
    const title = touch
      ? O.titleRow({ back: p.back, crumbs: p.crumbs, here: p.here, one: true, state: p.state, noStrip: true, note: p.note })
      : O.recordTitle({ up: p.up, close: p.close, crumbs: p.crumbsDesk || [], here: p.here, one: true, state: p.state, cmds: p.cmds, menu: p.menu, note: p.note });
    return O.page({ label: p.label, class: touch ? '' : 'rpage', title, pinned: p.band || '', body: `<div class="spage"${attrs({ 'data-scroll-to': p.scrollTo })}><div class="inner">${p.body}</div></div>`, foot: p.foot || '', over: p.over });
  };

  // designCmds draws a design's commands at the desk: work it from another conversation, and More.
  O.designCmds = (d) => `${O.iconBtn('split', 'Work it from another conversation', { tipSide: 'left', go: 'design-two-convos' })}${O.iconBtn('more', 'Set the design aside, rename it', { tipSide: 'left' })}`;

  // designPage draws a design's page. o: { close, back, over, foot, menu }
  O.designPage = (d, o = {}) => {
    const touch = O.touch();
    const body = d.unavailable
      ? `<div class="blank">${O.inote(d.unavailable, d.loading ? '' : 'error')}${when(!d.loading, () => O.btn('Try again', { icon: 'retry' }))}</div>`
      : O.designBody(d);
    return O.recordPage({
      label: 'design', here: d.slug, crumbs: [{ t: d.dir || 'tidepool' }], back: o.back || 'design-research', close: o.close || 'rail-design', state: O.designPills(d), cmds: O.designCmds(d), menu: o.menu, note: d.cmdError,
      body, over: o.over, scrollTo: d.scrollTo,
      foot: o.foot !== undefined ? o.foot : when(touch && !d.unavailable, () => `<div class="cmdbar">${O.btn('Talk to its conversation', { icon: 'chat', class: 'grow', go: 'rail-design' })}${O.iconBtn('more', 'Set aside, work it from another conversation')}</div>`),
    });
  };

  // ---------- a design elsewhere: the inbox, a project's page ----------

  // designRow draws a design in the inbox, hanging under the conversation that works it: its mark, its name, its state
  // in words and what it needs from you; and under it, from a line, its contracts, each a contract's row until it is
  // accepted and its epic's row after. e: { id, slug, count, words, blocker, kids: [epicRow data], fold, go }
  O.designRow = (e, o = {}) => `<a class="${cls('row', 'epic', 'design', o.cur === e.id && 'cur', o.open === e.id && 'open')}" href="${O.go(e.go || e.id)}">`
    + `<span class="cmark">${icon('design')}</span><span class="title">${esc(e.slug)}</span><span class="age">${esc(e.count || '')}</span><span class="l2">${esc(e.words)}</span>${when(e.blocker, () => `<span class="l3">${icon('question')}${esc(e.blocker)}</span>`)}</a>`
    + when((e.kids && e.kids.length) || e.fold, () => `<div class="steers kids" aria-label="the contracts of ${esc(e.slug)}">${each(e.kids, (k) => O.epicRow(k, { cur: o.cur === k.id, open: o.open === k.id }))}${when(e.fold, () => `<div class="fold-line">${esc(e.fold)}</div>`)}</div>`);

  // designCard draws a design on a project's page, under its conversation: its state, what it is doing, each contract
  // or epic as a line, and what it needs from you. d: { slug, tone, state, now, kids: [{ name, state, words, after,
  //   gauge, go }], asks: [{ text, act, go }], count, go }
  O.designCard = (d) => `<div class="${cls('wcard', 'dcard', d.tone)}"><div class="top">${icon('design')}<span class="slug">${esc(d.slug)}</span><span class="end">${O.pill(d.state, d.pill === undefined ? d.tone : d.pill)}</span></div>`
    + `${when(d.now, () => `<p class="now">${esc(d.now)}</p>`)}`
    + `<div class="dkids">${each(d.kids, (k) => { const [word, tone] = O.CSTATE[k.state] || [k.state, '']; return `<a class="dkid" href="${O.go(k.go || 'contract-proposed')}">${O.contractMark(k)}<span class="nm">${esc(k.name)}</span><span class="${cls('st', tone && `is-${tone}`)}">${esc(k.words || word)}</span>${when(k.after, () => `<span class="af">${esc(k.after)}</span>`)}${icon('chevronRight')}</a>`; })}</div>`
    + `${each(d.asks, (a) => `<div class="asks">${icon('question')}<span>${esc(a.text)}</span>${O.btn(a.act || 'Open', { variant: 'primary', go: a.go })}</div>`)}`
    + `<div class="foot"><span>${esc(d.count || '')}</span><a class="link end" href="${O.go(d.go)}">Open the design</a></div></div>`;

  // ---------- starting ----------

  O.NEW_KINDS.design = 'design in';
  O.NEW_KINDS.goal = 'run a goal file in';
  O.NEW_KINDS.gotoDesign = 'go to';

  // startBody draws the StartForm: starting a design in a directory, from a goal file, or from the conversation you
  // are in. f: { mode: 'design' | 'goal' | 'convert', dir, idea, design (the switch), name, file, preview, fileError,
  //   starting, error, back }
  O.startBody = (f) => {
    const touch = O.touch();
    const dir = when(f.mode !== 'convert', () => `<div class="form-row"><span class="t-label">Directory</span>${O.field({ icon: 'folder', value: f.dir, state: f.dirError ? 'error' : '' })}${when(f.dirError, () => O.inote(f.dirError, 'error'))}</div>`);
    const idea = when(f.mode !== 'goal', () => `<div class="form-row"><span class="t-label">${f.mode === 'convert' ? 'What you asked for, in your words' : 'What do you want?'}</span><div class="field area${f.mode === 'convert' ? '' : ' focused'}">${f.idea ? esc(f.idea) : '<span class="ink-4">The end you want and why you want it. Not how.</span>'}${when(f.mode !== 'convert' && f.idea, '<span class="caret"></span>')}</div>`
      + `${when(f.mode === 'convert', () => O.inote('Taken from what you said in this conversation. Change it if it is not what you meant.'))}</div>`);
    const name = when(f.mode === 'convert', () => `<div class="form-row"><span class="t-label">Name</span>${O.field({ icon: 'design', value: f.name, state: 'focused' })}</div>`);
    const sw = when(f.mode === 'design', () => `<div class="swrow">${O.toggle(f.design !== false, 'Work it as a design')}<span><b>Work it as a design</b><span class="ds">Research, questions, an approach, one steelman pass, then contracts you accept one at a time. Nothing is built until you accept one.</span></span></div>`);
    const goal = when(f.mode === 'goal', () => `<div class="form-row"><span class="t-label">Goal file</span>${O.field({ icon: 'file', value: f.file, state: f.fileError ? 'error' : 'focused' })}${when(f.fileError, () => O.inote(f.fileError, 'error'))}</div>`
      + `${when(f.preview, () => `<div class="log goalfile"><span class="lbl">${esc(f.file)} · ${esc(f.previewNote || 'first lines')}</span>${esc(f.preview)}</div>`)}`
      + `<div class="brief goalb"><span class="lbl">${icon('agent')}Nobody is asked</span><span>The conversation answers its own questions from the goal and its research, decides each finding and each added row with its reason, and accepts the contracts. Every one of those is marked as the conversation's, for you to read afterwards.</span></div>`);
    const act = f.mode === 'goal' ? 'Start the run' : f.mode === 'convert' ? 'Make it a design' : f.design === false ? 'Start the session' : 'Start the design';
    const ok = f.mode === 'goal' ? f.file && !f.fileError : f.mode === 'convert' ? f.name && f.idea : f.idea && !f.dirError;
    return `${dir}${name}${idea}${sw}${goal}${when(f.error, () => O.inote(f.error, 'error'))}`
      + `<div class="foot">${when(f.back && !touch, () => O.btn(f.back, { variant: 'quiet', icon: 'back' }))}<span class="end">${when(f.starting, '<span class="inote">starting…</span>')}${O.btn(act, { variant: 'primary', kbd: touch ? '' : '⌘⏎', state: f.starting || !ok ? 'disabled' : '' })}</span></div>`;
  };
  // startPanel draws the StartForm over the page: a panel at the desk, a sheet on touch.
  O.startPanel = (title, f, hint) => (O.touch() ? O.sheet(`<div class="sheet-body">${O.startBody(f)}</div>`, { title }) : O.panel(title, O.startBody(f), { hint }));
})();
