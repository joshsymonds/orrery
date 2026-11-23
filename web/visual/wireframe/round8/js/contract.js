// Round 8 wireframe: a contract. The record is the document: every part of this page is drawn from the contract's
// rows, and there is no text copy beside it. A contract belongs to a design, is read in the design's pane with the
// conversation that works it in the middle, and is accepted on its own: in the conversation, by saying so, or here.
// Nothing on this page moves a row or splits the contract: the Director does that, in the conversation.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon, md } = O;

  const code = (t) => `<code>${esc(t)}</code>`;
  const did = (verb, rest) => `<span class="verb">${esc(verb)}:</span> ${md(rest)}`;

  // rowCtl draws a row's one control, as round 6 has it: Talk, which puts the row on the next message as what the
  // message is about. It shows on hover at the desk and always on touch. o: { say, frozen }
  const rowCtl = (row, o) => when(!o.frozen, () => `<span class="${cls('say', o.say === row.id && 'on')}">${O.ctl('Talk about this row', 'chat', { only: true })}</span>`);

  // versionList draws a contract's versions, newest first: when, who wrote it, what changed, and which steelman pass
  // read it. v: { n, at, by, what (html), read: 'discovery' | 'closure' | '', cur, newest }
  O.versionList = (list) => O.tbl('auto auto minmax(0, 1fr) minmax(0, 2fr) auto', O.touch() ? null : ['', 'when', 'by', 'what changed', 'steelman'], list.map((v) => ({
    class: v.cur ? 'cur' : '',
    cells: [`<span>${v.newest ? O.chip(`v${v.n}`, 'new') : `<span class="chip">v${v.n}</span>`}</span>`, `<span class="id">${esc(v.at)}</span>`, `<span class="wide">${v.by === 'you' ? O.by('you') : esc(v.by)}</span>`, `<span class="wide">${v.what}</span>`,
      `<span class="end full">${v.read ? O.chip(`read by ${v.read}`, '', 'steel') : O.chip('no pass read it', '', 'warn')}</span>`],
  })), 'auto auto minmax(0, 1fr)');

  // dline draws a contract's DecisionLine: what is approved, the level of care and the row that set it, how many
  // decisions are open, its length, and its record: the version, the conversation that wrote it, what it starts
  // after, its epic. c: the contract. o: { versions (open) }
  O.dline = (c, o = {}) => `<section class="dline"><h2>${esc(c.title)}</h2>`
    + `<div class="facts"><span>Level of care ${c.care ? O.careChip(c.care) : '<span class="ink-4">not yet rated</span>'}${when(c.careBy, () => ` <span class="ink-3">set by</span> ${each(c.careBy, (id) => O.idc(id))}`)}</span>`
    + `<span>Decisions needed: <b class="${c.open ? 'is-attention' : 'ink-1'}">${c.open || 'none'}</b></span>${when(c.lines, () => O.lengthMeter(c.lines))}</div>`
    + `${when(c.record || c.acceptedBy || c.asideBy, () => `<div class="facts"><span class="ink-3">${esc(c.record || '')}</span>${when(c.commit, () => O.commit(c.commit))}${when(c.acceptedBy, () => O.by(c.acceptedBy, { verb: 'Accepted', at: c.acceptedAt, reason: c.acceptedWords }))}${when(c.asideBy, () => O.by(c.asideBy, { verb: 'Set aside', at: c.asideAt, reason: c.asideWords }))}</div>`)}`
    + `<div class="facts rec"><span class="by-line">${icon('chat')}<span>written by the Director in <a class="link" href="${O.go('subject-design')}">${esc(c.writer || O.W.D.CONVO)}</a></span></span>`
    + `${when(c.versions && c.versions.length, () => `<a class="link" href="${O.go(o.versions ? 'contract-proposed' : 'contract-versions')}">${icon(o.versions ? 'chevronDown' : 'chevronRight')}${c.versions.length} ${c.versions.length === 1 ? 'version' : 'versions'}</a>`)}`
    + `${O.afterChips(c)}`
    + `${when(c.epic, () => `<a class="link" href="${O.go(c.epicGo || 'epic-from-design')}">${icon('pools')}its epic · ${esc(c.epic)}</a>`)}</div>`
    + `${when(c.lengthNote, () => `<div class="lennote">${O.inote(c.lengthNote)}</div>`)}`
    + `</section>${when(o.versions && c.versions, () => O.versionList(c.versions))}`;

  // ---------- the work, seen from the contract ----------

  const RSTATE = { proven: ['proven', 'ok', 'check'], flight: ['being worked', 'live', ''], held: ['held on you', 'attention', 'question'], failed: ['failed', 'bad', 'cross'], '': ['not reached', '', ''] };
  const RED = { holds: ['ok', 'check', 'fails at base'], met: ['bad', 'cross', 'passes at base'], running: ['live', '', 'running'], none: ['none', '', 'no test yet'] };
  const GREEN = { passes: ['ok', 'check', 'passes'], fails: ['bad', 'cross', 'fails'], running: ['live', '', 'running'], none: ['none', '', 'not yet'] };
  const proof = (map, key) => { const [tone, ic, word] = map[key] || map.none; return `<span class="cell ${tone}">${when(ic, () => icon(ic))}${esc(word)}</span>`; };

  // contractWork draws the work from the contract's side: the contract's epic, and for each requirement, in the
  // contract's order, how the work on it stands: its state (the same five the epic's rim is toned by), the tasks
  // working it, and its red and green proof. w: { epic, rim, state, tone, go, sentence, rows: [{ id, text, state,
  //   tasks: [{ name, tone, place, words }], red, green, note, go }] }
  O.contractWork = (w) => {
    const proven = w.rows.filter((r) => r.state === 'proven').length;
    return `<section aria-label="the work" id="the-work">${O.sec('The work', { icon: 'pools', hue: 'live', n: `${proven} of ${w.rows.length} requirements proven` })}`
      + `<a class="workhead" href="${O.go(w.go || 'epic-from-design')}">${O.rim({ ...w.rim, big: true })}<span class="wt"><b>${esc(w.epic)}</b> ${O.pill(w.state, w.tone)}</span><span class="ws">${md(w.sentence)}</span><span class="end">open the epic${icon('chevronRight')}</span></a>`
      + O.tbl('auto minmax(0, 1.4fr) auto minmax(0, 1fr) auto auto', ['', 'must be true', 'the work', 'tasks', 'red', 'green'], w.rows.map((r) => {
        const [word, tone, ic] = RSTATE[r.state || ''];
        return {
          go: r.go || w.go || 'epic-from-design', class: cls('workrow', r.state === 'held' && 'attn'), anchor: `work-${r.id}`,
          cells: [`<span>${O.idc(r.id)}</span>`, `<span class="strong wide">${md(r.text)}${when(r.note, () => `<span class="proves ${r.state === 'held' ? 'is-attention' : r.state === 'failed' ? 'is-bad' : ''}">${md(r.note)}</span>`)}</span>`,
            `<span><span class="${cls('chip', tone)}">${when(ic, () => icon(ic))}${esc(word)}</span></span>`,
            `<span class="wide tasks">${r.tasks && r.tasks.length ? each(r.tasks, (t) => `<span class="wtask">${O.pips(O.cellsOf(t))}<span>${esc(t.name)}</span>${when(t.words, () => `<span class="ink-3">${esc(t.words)}</span>`)}</span>`) : '<span class="ink-4">no task yet</span>'}</span>`,
            proof(RED, r.red), proof(GREEN, r.green)],
        };
      }), 'auto minmax(0, 1fr) auto')
      + `</section>`;
  };

  const LOOK = { 'What you asked for': ['person', 'ref'], 'What could go wrong, and how much we care': ['warn', '3'], 'Things you did not ask for': ['plus', '2'], 'What will be true when done': ['check', '4'], 'What I’m assuming': ['question', '1'], 'What we won’t do': ['cross', 'halt'], 'How, and why not the other ways': ['gear', '5'], 'What leaves this machine or can’t be undone': ['open', 'engine'], 'Decisions I need from you': ['question', 'ref'], 'Checks the machines run': ['shell', 'ok'] };
  O.CONTRACT_SECTIONS = Object.keys(LOOK);

  // contractBody draws the ten sections, in the document's order, from the contract's rows. While it is being drafted
  // a section that is not written yet is not drawn, and the one being written says so. c: { state, intent, failures,
  //   additions, reqs, premises, exclusions, approach, alternatives, steps, then, questions, checks, writing (the
  //   section being written), refusals: [{ row | section, why }], frozen }
  // o: { say, unread, qChat (the scenario its threads' conversation is drawn in) }
  O.contractBody = (c, o = {}) => {
    const drafting = c.state === 'drafting';
    const frozen = c.state === 'accepted' || c.state === 'aside' || c.frozen;
    const deciding = !frozen && !drafting;
    const ctl = { ...o, frozen };
    const refused = (why) => `<p class="inote error">${icon('warn')}<span>Refused by the checks: ${md(why)}</span></p>`;
    const refusal = (id) => { const r = (c.refusals || []).find((x) => x.row === id); return r ? refused(r.why) : ''; };
    const secRefusal = (key) => { const r = (c.refusals || []).find((x) => x.section === key); return r ? refused(r.why) : ''; };
    const rowClass = (row) => cls(row.struck && 'struck', row.pending && 'pending', row.attention && 'attn', o.say === row.id && 'hover', (c.refusals || []).some((x) => x.row === row.id) && 'refused');
    const s = (name, so, body) => {
      const writing = c.writing === name;
      return `<section aria-label="${name}">${O.sec(name, { icon: LOOK[name][0], hue: LOOK[name][1], ...so, rest: writing ? O.chip('being written', 'live') : so.rest })}${body}</section>`;
    };
    const has = (list) => list && list.length;

    const intent = when(c.intent, () => s('What you asked for', {}, `<p class="summary measure ink-2">${md(c.intent)}</p>${secRefusal('intent')}`));

    const failures = when(has(c.failures) || c.writing === 'What could go wrong, and how much we care', () => s('What could go wrong, and how much we care', { n: has(c.failures) ? c.failures.length : undefined },
      when(has(c.failures), () => O.tbl('auto minmax(0, 1.3fr) auto minmax(0, 1fr)', ['', 'if this happened', 'how bad', 'what we do'], c.failures.map((f) => ({
        class: rowClass(f), anchor: f.id,
        cells: [`<span>${O.idc(f.id)}</span>`, `<span class="strong wide">${md(f.text)} ${O.flags(f)}</span>`, `<span>${O.careChip(f.rating)}</span>`,
          `<span class="wide">${did(f.verb, f.response)} ${rowCtl(f, ctl)}</span>`],
        detail: `${when(f.ratedBy, () => `<p class="inote"><span>${O.by(f.ratedBy.who, { verb: 'Rated', at: f.ratedBy.at, reason: f.ratedBy.words })}</span></p>`)}${refusal(f.id)}`,
      })), 'auto minmax(0, 1fr) auto')
        + `<p class="inote"><span>Level of care: <b class="${c.care === 'severe' ? 'is-bad' : c.care === 'serious' ? 'is-live' : 'ink-1'}">${esc(c.care)}</b>, set by ${each(c.careBy, (id) => O.idc(id))}${when(c.careNote, () => ` · ${esc(c.careNote)}`)}</span></p>`)));

    const undecided = (c.additions || []).filter((a) => !a.state).length;
    const additions = when(has(c.additions) || !drafting || c.writing === 'Things you did not ask for', () => s('Things you did not ask for', { n: has(c.additions) ? c.additions.length : undefined, variant: deciding && undecided ? 'attention' : '' },
      has(c.additions) ? O.tbl('auto minmax(0, 1fr) minmax(0, 1fr) minmax(0, 1fr) auto', ['', 'what', 'why', 'cost', ''], c.additions.map((a) => ({
        class: rowClass({ ...a, struck: a.state === 'struck', attention: deciding && !a.state }), anchor: a.id,
        cells: [`<span>${O.idc(a.id)}</span>`, `<span class="strong wide">${md(a.what)} <span class="ink-3">at ${esc(a.where)}</span> ${O.flags(a)}</span>`, `<span class="wide">${md(a.why)}</span>`,
          `<span class="wide ink-3">${md(a.cost)}</span>`,
          `<span class="end">${a.state === 'kept' ? O.chip('kept', '', 'check') : a.state === 'struck' ? O.chip('struck', '', 'cross')
            : deciding ? `<span class="keepdrop">${O.btn('Keep', { variant: a.hover === 'keep' ? 'primary' : '' })}${O.btn('Strike', { variant: 'quiet' })}</span>` : O.chip('not decided')}${rowCtl(a, ctl)}</span>`],
        detail: `${when(a.state, () => `<p class="inote"><span>${O.by(a.by || 'you', { verb: a.state === 'kept' ? 'Kept' : 'Struck', at: a.at, reason: a.reason })}</span></p>`)}${when(!a.state && deciding, () => `<p class="inote"><span>Asked in the conversation ${esc(a.asked || '')}. Say “keep it” or “strike it” there, or press here.</span></p>`)}${when(a.state === 'struck' && a.struckNote, () => O.inote(a.struckNote))}${refusal(a.id)}`,
      })), 'auto minmax(0, 1fr)') : '<p class="inote"><span>Nothing was added. Every row traces to something you said.</span></p>'));

    const reqs = when(has(c.reqs) || c.writing === 'What will be true when done', () => s('What will be true when done', { n: has(c.reqs) ? c.reqs.length : undefined },
      when(has(c.reqs), () => O.tbl('auto minmax(0, 1.2fr) minmax(0, 1fr)', ['', 'must be true', 'how we’ll know'], c.reqs.map((r) => ({
        class: rowClass(r), anchor: r.id,
        cells: [`<span>${O.idc(r.id)}</span>`, `<span class="strong wide">${md(r.text)} ${O.flags(r)}</span>`,
          `<span class="wide">${r.test ? `${code(r.test)} passes: ${code(r.cmd)}${when(r.proves, () => `<span class="proves">${md(r.proves)}</span>`)}` : '<span class="is-bad">no evidence named</span>'} ${rowCtl(r, ctl)}</span>`],
        detail: refusal(r.id),
      })), 'auto minmax(0, 1fr)'))));

    const premises = when(has(c.premises) || c.writing === 'What I’m assuming', () => s('What I’m assuming', { n: has(c.premises) ? c.premises.length : undefined },
      when(has(c.premises), () => O.tbl('auto minmax(0, 1fr) minmax(0, 1fr)', ['', 'assumption', 'if wrong'], c.premises.map((p) => ({
        class: rowClass(p), anchor: p.id,
        cells: [`<span>${O.idc(p.id)}</span>`, `<span class="strong wide">${md(p.text)} ${O.flags(p)}</span>`,
          `<span class="wide">${p.survives === false ? O.chip('what you asked for cannot survive', 'bad') : O.chip('what you asked for survives')} ${md(p.ifWrong)} ${rowCtl(p, ctl)}</span>`],
        detail: refusal(p.id),
      })), 'auto minmax(0, 1fr)'))));

    const exclusions = when(has(c.exclusions), () => s('What we won’t do', {}, `<div class="prose"><ul>${each(c.exclusions, (x) => `<li>${md(x)}</li>`)}</ul></div>`));

    const approach = when(c.approach, () => s('How, and why not the other ways', {}, `<p class="summary measure ink-2">${md(c.approach)}</p>`
      + when(has(c.alternatives), () => O.tbl('minmax(0, 1fr) minmax(0, 1.2fr) minmax(0, 1fr)', ['alternative', 'why not', 'reconsider when'], c.alternatives.map((a) => ({
        cells: [`<span class="strong wide">${md(a.alt)}</span>`, `<span class="wide">${md(a.whyNot)}</span>`, `<span class="wide ink-3">${md(a.reconsider)}</span>`],
      })), 'minmax(0, 1fr)'))));

    const irreversible = (c.steps || []).filter((x) => x.undo === 'none');
    const unread = deciding && o.unread && irreversible.length;
    const steps = when(has(c.steps) || c.writing === 'What leaves this machine or can’t be undone', () => s('What leaves this machine or can’t be undone', {
      n: has(c.steps) ? `${c.steps.length} steps${irreversible.length ? ` · ${irreversible.length} cannot be undone` : ''}` : undefined, variant: unread ? 'attention' : '',
      rest: unread ? '<span class="unread">read this before Accept</span>' : deciding && irreversible.length && o.unread === false ? '<span class="ink-3">you read this</span>' : '',
    }, when(has(c.steps), () => O.tbl('auto minmax(0, 1.4fr) minmax(0, 1fr) auto', ['', 'step', 'target', 'undo'], c.steps.map((x, i) => ({
      class: cls(x.undo === 'none' && 'undo-none', rowClass(x)),
      cells: [`<span class="id">${i + 1}</span>`, `<span class="strong wide">${md(x.step)} ${O.flags(x)}</span>`, `<span class="wide">${md(x.target)}</span>`, `<span>${x.undo === 'none' ? O.chip('none: cannot be undone', 'bad', 'warn') : esc(x.undo)}</span>`],
      detail: refusal(`step${i + 1}`),
    })), 'auto minmax(0, 1fr) auto') + when(c.then, () => `<p class="inote"><span>Then: ${md(c.then)}</span></p>`) + secRefusal('steps'))));

    const openQs = (c.questions || []).filter((q) => !q.answer);
    const doneQs = (c.questions || []).filter((q) => q.answer);
    const decisions = when(!drafting || has(c.questions), () => s('Decisions I need from you', { n: deciding && openQs.length ? openQs.length : undefined, variant: deciding && openQs.length ? 'attention' : '' },
      (deciding ? O.questionList(openQs, { where: 'design', convoGo: o.qChat }) : '')
      + (!openQs.length ? `<p class="inote ok">${icon('check')}<span>None${doneQs.length ? '. Settled:' : '.'}</span></p>` : when(doneQs.length, () => '<p class="inote"><span>Settled:</span></p>'))
      + O.questionList(doneQs, { where: 'design', convoGo: o.qChat })));

    const k = c.checks;
    const checks = when(k, () => s('Checks the machines run', {}, `<div class="checks-list"><span class="k">Done</span><span>${md(k.done)}</span>`
      + `<span class="k">Evidence</span><span>${md(k.evidence)}</span><span class="k">Steps</span><span>${md(k.steps)}</span>`
      + `<span class="k">Quality bar</span><span>Fixed for every epic: failing, low-quality or bad code is unacceptable; missing a platonic ideal is not a defect.</span>`
      + `${when(k.gate, () => `<span class="k">Review gate</span><span>${md(k.gate)}</span>`)}</div>${secRefusal('checks')}`));

    return `${intent}${failures}${additions}${reqs}${premises}${exclusions}${approach}${steps}${decisions}${checks}`;
  };

  // acceptBar draws the AcceptBar at a contract's foot: what is left to settle and Accept, or what was done. Accept is
  // one press, as the product has it; the same thing is done by saying so in the conversation, and the bar says which
  // way it was done. The 'asking' state is drawn only by proposal P1.
  // a: { state: 'drafting' | 'closed' | 'revising' | 'ready' | 'asking' | 'sending' | 'error' | 'newer' | 'accepted' |
  //   'aside' | 'asideForm' | 'noConversation', left: [strings], name, version, next, undo, record, error, by, words,
  //   via ('the conversation' | 'the app'), at, draft, epicGo, ask (Accept asks first: the proposal) }
  O.acceptBar = (a) => {
    const touch = O.touch();
    const talk = touch ? O.btn('Talk about it', { icon: 'chat', go: 'contract-talk' }) : '';
    const aside = O.btn('Set aside…', { variant: 'quiet', go: 'contract-set-aside-form' });
    const bar = (left, right, extra = '') => `<div class="${cls('cmdbar', 'acceptbar', extra)}">${left}<span class="end">${right}</span></div>`;
    const leftNote = (a.left || []).length ? O.inote(`${a.left.length} left: ${a.left.join('; ')}. Each can be said in the conversation.`) : '';
    const accept = (state) => O.btn(a.ask ? `Accept v${a.version}…` : `Accept v${a.version}`, { variant: 'primary', state, go: a.ask ? 'proposal-accept-confirm' : state ? undefined : 'contract-accepted' });
    switch (a.state) {
      case 'drafting': return bar(O.inote('Still being drafted. It can be accepted once it is proposed.'), `${talk}${O.btn('Accept', { variant: 'primary', state: 'disabled' })}`);
      case 'revising': return bar(O.inote(`The Director is revising v${a.version}. Accept opens again when v${a.version + 1} is proposed.`), `${talk}${aside}${O.btn('Accept', { variant: 'primary', state: 'disabled' })}`);
      case 'closed': return bar(leftNote, `${talk}${aside}${O.btn('Accept', { variant: 'primary', state: 'disabled' })}`);
      case 'noConversation': return bar(O.inote('Its conversation has ended: you can accept it or set it aside, but nothing can change it until a conversation takes the design up.'), `${aside}${accept((a.left || []).length ? 'disabled' : '')}`);
      case 'ready': return bar(O.inote('Nothing is left to settle. Accept here, or say so in the conversation.', 'ok'), `${talk}${aside}${accept('')}`);
      case 'sending': return bar('<span class="inote">accepting…</span>', `${talk}${accept('disabled')}`);
      case 'error': return bar(O.inote(a.error, 'error'), `${talk}${aside}${accept('')}`);
      case 'asking': {
        const body = `<div class="askq"><b>Accept ${esc(a.name)} v${a.version}?</b><span>${md(a.next)}</span>${when(a.undo, () => `<span class="is-bad">${icon('warn')}${md(a.undo)}</span>`)}`
          + `<div class="record"><span class="t-label">Will be recorded</span><code>${esc(a.record)}</code></div></div>`;
        return touch ? bar(O.inote('Nothing is left to settle.', 'ok'), `${talk}${O.btn(`Accept v${a.version}…`, { variant: 'primary' })}`) : bar(body, `${O.btn('Not yet', { variant: 'quiet' })}${O.btn(`Accept v${a.version}`, { variant: 'primary' })}`, 'asking');
      }
      case 'newer': return bar(O.inote(`v${a.version + 1} arrived while you were reading v${a.version}. Nothing was accepted. Read what changed, then accept.`, 'error'), `${talk}${O.btn(`Read v${a.version + 1}`, { variant: 'primary' })}`);
      case 'accepted': return bar(`<span class="inote ok">${icon('check')}<span>Accepted, and frozen at v${a.version}${a.via ? `, in ${a.via}` : ''}.</span></span>${O.by(a.by || 'you', { verb: 'Accepted', at: a.at, reason: a.words })}`, O.btn(a.epicWords || 'Open its epic', { icon: 'pools', go: a.epicGo || 'epic-from-design' }));
      case 'asideForm': return touch ? bar(O.inote('Set aside: nothing is built from it, and it keeps its versions.'), `${O.btn('Set aside…', { variant: 'danger' })}`)
        : bar(`<div class="askq grow"><b>Set ${esc(a.name)} aside?</b><span>${md(a.next || 'Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again.')}</span>${when(a.undo, () => `<span class="is-attention">${icon('warn')}${md(a.undo)}</span>`)}<div class="form-row"><span class="t-label">Why, in your words</span><div class="field area focused">${esc(a.draft || '')}<span class="caret"></span></div></div></div>`,
          `${O.btn('Keep it proposed', { variant: 'quiet' })}${O.btn('Set aside', { variant: 'danger', state: a.draft ? '' : 'disabled' })}`, 'asking');
      case 'aside': return bar(`${O.inote(`Set aside ${a.at}${a.via ? `, in ${a.via}` : ''}. Nothing was built.`)}${O.by(a.by || 'you', { verb: 'Set aside', reason: a.words })}`, O.btn('Reopen', { icon: 'retry', go: 'contract-reopened' }));
      default: return '';
    }
  };

  // acceptSheet draws Accept's confirm on touch (proposal P1): the same words as the desk's bar, as a sheet.
  O.acceptSheet = (a) => O.sheet(`<div class="sheet-body askq"><span>${md(a.next)}</span>${when(a.undo, () => `<span class="is-bad">${icon('warn')}${md(a.undo)}</span>`)}<div class="record"><span class="t-label">Will be recorded</span><code>${esc(a.record)}</code></div></div>`
    + `<div class="foot">${O.btn('Not yet')}${O.btn(`Accept v${a.version}`, { variant: 'primary' })}</div>`, { title: `Accept ${a.name} v${a.version}?` });
  // asideSheet draws Set aside's form on touch.
  O.asideSheet = (a) => O.sheet(`<div class="sheet-body askq"><span>${md(a.next || 'Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again.')}</span>${when(a.undo, () => `<span class="is-attention">${icon('warn')}${md(a.undo)}</span>`)}<div class="form-row"><span class="t-label">Why, in your words</span><div class="field area focused">${esc(a.draft || '')}<span class="caret"></span></div></div></div>`
    + `<div class="foot">${O.btn('Keep it proposed')}${O.btn('Set aside', { variant: 'danger', state: a.draft ? '' : 'disabled' })}</div>`, { title: `Set ${a.name} aside?` });

  // contractBand draws the band at a contract's top: the design it belongs to, and every contract of that design with
  // this one marked, so the next one is one press away. After acceptance a chip leads with its epic's rim. On touch
  // the design is already named in the record's head, so the band is the chips alone.
  // d: { slug, words, blocker, contracts: [{ name, state, rim, go }] }
  O.contractBand = (d, cur) => `<div class="band">${when(!O.touch(), () => `<a class="epic-pin" href="${O.go(d.go || 'design-overview')}">${icon('design')}<span class="slug">${esc(d.slug)}</span><span class="words">${esc(d.words || '')}</span>${when(d.blocker, () => `<span class="blocker">${esc(d.blocker)}</span>`)}<span class="end"><span>open the design</span>${icon('chevronRight')}</span></a>`)}`
    + `<nav class="tstrip" aria-label="this design's contracts">${each(d.contracts, (c) => { const [word, tone] = O.CSTATE[c.state] || [c.state, '']; return `<a class="${cls('tchip', 'cchip', cur === c.name && 'cur')}" href="${O.go(c.go || 'contract-proposed')}"${attrs({ 'aria-current': cur === c.name ? 'page' : undefined })}>${when(c.rim, () => O.rim(c.rim))}<span>${esc(c.name)}</span><span class="${cls('st', tone && `is-${tone}`)}">${esc(c.short || word)}</span></a>`; })}</nav></div>`;

  // contractPage draws a contract's page, in its design's pane. c: the contract. o: { design (for the band), bar (the
  //   AcceptBar's data), versions, work (the work, once accepted), say, unread, qChat, close, over, top (html above
  //   the sections), delegated, notice, grid (the dots of the design's face) }
  O.contractPage = (c, o = {}) => {
    const [word, tone] = O.CSTATE[c.pill || c.state] || [c.state, ''];
    const slug = o.design ? o.design.slug : O.W.D.SLUG;
    return O.recordPage({
      label: 'contract', kind: 'working on', face: O.designFace(o.grid || (o.design ? o.design.contracts.map(O.dotOf) : [])), rowKind: 'contract', rowFace: O.contractMark(c),
      up: slug, upGo: o.upGo || 'design-overview', here: c.name, close: o.close || 'subject-design',
      state: O.pill(c.pillWords || `${word}${c.version ? ` · v${c.version}` : ''}${c.age ? ` · ${c.age}` : ''}`, tone), note: o.note,
      band: when(o.design, () => O.contractBand(o.design, c.name)),
      body: `${when(o.delegated, () => O.delegated(o.delegated))}${when(o.notice, () => o.notice)}${O.dline(c, o)}${when(o.work, () => O.contractWork(o.work))}${o.top || ''}${O.contractBody(c, o)}`,
      foot: o.bar ? O.acceptBar(o.bar) : '', over: o.over, scrollTo: o.scrollTo,
    });
  };
})();
