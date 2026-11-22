// Round 8 wireframe: a contract. The record is the document: every part of this page is drawn from the contract's
// rows, and there is no text copy beside it. A contract belongs to a design, is read in the design's panel with the
// conversation that works it in the middle, and is accepted on its own.
(() => {
  'use strict';
  const { esc, cls, attrs, each, when, icon, md } = O;

  const code = (t) => `<code>${esc(t)}</code>`;
  const did = (verb, rest) => `<span class="verb">${esc(verb)}:</span> ${md(rest)}`;

  // rowCtl draws a row's controls: Talk, which puts the row on the message as what the message is about, and More,
  // which moves it. They show on hover at the desk and always on touch. o: { say, menu, menuFor, frozen }
  const rowCtl = (row, o) => when(!o.frozen, () => `<span class="${cls('rowctl', 'say', (o.say === row.id || o.menuFor === row.id) && 'on')}">${O.ctl('Talk about this row', 'chat', { only: true })}${when(o.canMove !== false, () => O.ctl('Move this row, or hold it in another contract too', 'more', { only: true }))}${when(o.menuFor === row.id, () => o.menu)}</span>`);

  // readFirst draws the ReadFirst list: every row of this contract that deserves a second look, by kind, with the way
  // to it. It is the page's answer to a mine missed on a first reading. list: [{ icon, text, ids, tone }]
  O.readFirst = (list) => when(list && list.length, () => `<div class="readfirst" aria-label="read these first"><span class="lbl">${icon('eye')}Read these first</span>${each(list, (x) => `<a class="${cls('rf', x.tone)}" href="#">${icon(x.icon)}<span class="t">${md(x.text)}</span><span class="ids">${each(x.ids, (id) => O.idc(id))}</span></a>`)}</div>`);

  // versionList draws a contract's versions, newest first: when, who wrote it, what changed, and which steelman pass
  // read it. v: { n, at, by, what (html), read: 'discovery' | 'closure' | '' , cur }
  O.versionList = (list) => O.tbl('auto auto minmax(0, 1fr) minmax(0, 2fr) auto', O.touch() ? null : ['', 'when', 'by', 'what changed', 'steelman'], list.map((v) => ({
    class: v.cur ? 'cur' : '',
    cells: [`<span>${v.newest ? O.chip(`v${v.n}`, 'new') : `<span class="chip">v${v.n}</span>`}</span>`, `<span class="id">${esc(v.at)}</span>`, `<span class="wide">${v.by === 'you' ? O.by('you') : esc(v.by)}</span>`, `<span class="wide">${v.what}</span>`,
      `<span class="end full">${v.read ? O.chip(`read by ${v.read}`, '', 'steel') : O.chip('no pass read it', '', 'warn')}</span>`],
  })), 'auto auto minmax(0, 1fr)');

  // dline draws a contract's DecisionLine: what is approved, the level of care and the row that set it, how many
  // decisions are open, its length, and its record: the version, who wrote it, what it starts after, its epic.
  // c: the contract. o: { versions (open), editAfter, menu, others }
  O.dline = (c, o = {}) => `<section class="dline"><h2>${esc(c.title)}</h2>`
    + `<div class="facts"><span>Level of care ${c.care ? O.careChip(c.care) : '<span class="ink-4">not yet rated</span>'}${when(c.careBy, () => ` <span class="ink-3">set by</span> ${each(c.careBy, (id) => O.idc(id))}`)}</span>`
    + `<span>Decisions needed: <b class="${c.open ? 'is-attention' : 'ink-1'}">${c.open || 'none'}</b></span>${when(c.lines, () => O.lengthMeter(c.lines))}${when(c.risks, () => `<span>${O.chip(`${c.risks} accepted risk`, '', 'warn')}</span>`)}</div>`
    + `<div class="facts"><span class="ink-3">${esc(c.record)}</span>${when(c.commit, () => O.commit(c.commit))}${when(c.acceptedBy, () => O.by(c.acceptedBy, { verb: 'Accepted', reason: c.acceptedWords }))}${when(c.asideBy, () => O.by(c.asideBy, { verb: 'Set aside', reason: c.asideWords }))}</div>`
    + `<div class="facts rec"><span class="by-line">${icon('chat')}<span>written by <a class="link" href="${O.go('design-research')}">${esc(c.writer || 'tidepool · Tide alerts for the office and the pilots')}</a></span></span>`
    + `${when(c.versions && c.versions.length, () => `<a class="link" href="${O.go(o.versions ? 'contract-proposed' : 'contract-versions')}">${icon(o.versions ? 'chevronDown' : 'chevronRight')}${c.versions.length} ${c.versions.length === 1 ? 'version' : 'versions'}</a>`)}`
    + `${O.afterChips(c, { edit: o.editAfter, menu: o.afterMenu, others: o.others })}`
    + `${when(c.epic, () => `<a class="link" href="${O.go(c.epicGo || 'design-epics-waiting')}">${icon('pools')}its epic · ${esc(c.epic)}</a>`)}</div>`
    + `${when(c.lengthNote, () => `<div class="lennote">${O.inote(c.lengthNote)}${when(c.lengthAct, () => O.btn(c.lengthAct, { icon: 'chat' }))}</div>`)}`
    + `</section>${when(o.versions && c.versions, () => O.versionList(c.versions))}`;

  const LOOK = { 'What you asked for': ['person', 'ref'], 'What could go wrong, and how much we care': ['warn', '3'], 'Things you did not ask for': ['plus', '2'], 'What will be true when done': ['check', '4'], 'What I’m assuming': ['question', '1'], 'What we won’t do': ['cross', 'halt'], 'How, and why not the other ways': ['gear', '5'], 'What leaves this machine or can’t be undone': ['open', 'engine'], 'Decisions I need from you': ['question', 'ref'], 'Checks the machines run': ['shell', 'ok'] };
  O.CONTRACT_SECTIONS = Object.keys(LOOK);

  // contractBody draws the ten sections, in the document's order, from the contract's rows. While it is being drafted
  // a section that is not written yet is not drawn, and the one being written says so. c: { state, intent, failures,
  //   additions, reqs, premises, exclusions, approach, alternatives, steps, then, questions, settled, checks, writing
  //   (the section being written), refusals: [{ row | section, why }], frozen }
  // o: { say, menuFor, menu, unread, pickedQ, ratingMenu (a failure's id), goal }
  O.contractBody = (c, o = {}) => {
    const drafting = c.state === 'drafting';
    const frozen = c.state === 'accepted' || c.state === 'aside' || c.frozen;
    const deciding = !frozen && !drafting;
    const ctl = { ...o, frozen, canMove: !frozen };
    const refusal = (id) => { const r = (c.refusals || []).find((x) => x.row === id); return r ? O.inote(`Refused by the checks: ${r.why}`, 'error') : ''; };
    const secRefusal = (key) => { const r = (c.refusals || []).find((x) => x.section === key); return r ? O.inote(`Refused by the checks: ${r.why}`, 'error') : ''; };
    const rowClass = (row) => cls(row.struck && 'struck', row.pending && 'pending', row.attention && 'attn', (o.say === row.id || o.menuFor === row.id) && 'hover', (c.refusals || []).some((x) => x.row === row.id) && 'refused');
    const s = (name, so, body) => {
      const writing = c.writing === name;
      return `<section aria-label="${name}">${O.sec(name, { icon: LOOK[name][0], hue: LOOK[name][1], ...so, rest: writing ? O.chip('being written', 'live') : so.rest })}${body}</section>`;
    };
    const has = (list) => list && list.length;

    const intent = when(c.intent, () => s('What you asked for', {}, `<p class="summary measure ink-2">${md(c.intent)}</p>${when(c.intentBy === 'convo', () => `<p class="inote"><span>${O.by('convo', { verb: 'Taken from the goal file' })}</span></p>`)}${secRefusal('intent')}`));

    const failures = when(has(c.failures) || c.writing === 'What could go wrong, and how much we care', () => s('What could go wrong, and how much we care', { n: has(c.failures) ? c.failures.length : undefined },
      when(has(c.failures), () => O.tbl('auto minmax(0, 1.3fr) auto minmax(0, 1fr)', ['', 'if this happened', 'how bad', 'what we do'], c.failures.map((f) => ({
        class: rowClass(f), anchor: f.id,
        cells: [`<span>${O.idc(f.id)}</span>`, `<span class="strong wide">${md(f.text)} ${O.flags(f)}</span>`,
          `<span class="rowctl">${O.careChip(f.rating)}${when(deciding && (f.inferred || o.ratingMenu === f.id), () => O.ctl('Rate it yourself', 'chevronDown', { only: true }))}${when(o.ratingMenu === f.id, () => O.menu([{ head: `How bad would ${f.id} be for you?` }, { label: 'limited', sub: 'you recover in minutes and lose only time' }, { label: 'serious', sub: 'real effort or money, or someone else is affected', hover: true }, { label: 'severe', sub: 'cannot be undone, harms someone, or exposes a secret' }], { class: 'two' }))}</span>`,
          `<span class="wide">${did(f.verb, f.response)} ${rowCtl(f, ctl)}</span>`],
        detail: refusal(f.id),
      })), 'auto minmax(0, 1fr) auto')
        + `<p class="inote"><span>Level of care: <b class="${c.care === 'severe' ? 'is-bad' : c.care === 'serious' ? 'is-live' : 'ink-1'}">${esc(c.care)}</b>, set by ${each(c.careBy, (id) => O.idc(id))}${when(c.careNote, () => ` · ${esc(c.careNote)}`)}</span></p>`)));

    const undecided = (c.additions || []).filter((a) => !a.state).length;
    const additions = when(has(c.additions) || !drafting || c.writing === 'Things you did not ask for', () => s('Things you did not ask for', { n: has(c.additions) ? c.additions.length : undefined, variant: deciding && undecided ? 'attention' : '' },
      has(c.additions) ? O.tbl('auto minmax(0, 1fr) minmax(0, 1fr) minmax(0, 1fr) auto', ['', 'what', 'why', 'cost', ''], c.additions.map((a) => ({
        class: rowClass({ ...a, struck: a.state === 'struck', attention: deciding && !a.state }), anchor: a.id,
        cells: [`<span>${O.idc(a.id)}</span>`, `<span class="strong wide">${md(a.what)} <span class="ink-3">at ${O.idc(a.where)}</span> ${O.flags(a)}</span>`, `<span class="wide">${md(a.why)}</span>`,
          `<span class="wide ink-3">${md(a.cost)}${when(a.with && a.with.length, () => ` <span class="with">Goes with it: ${each(a.with, (id) => O.idc(id))}</span>`)}</span>`,
          `<span class="end">${a.state === 'kept' ? `${O.chip('kept', '', 'check')}${O.by(a.by || 'you')}` : a.state === 'struck' ? `${O.chip('struck', '', 'cross')}${O.by(a.by || 'you')}`
            : deciding ? `<span class="keepdrop">${O.btn('Keep', { variant: a.hover === 'keep' ? 'primary' : '' })}${O.btn('Strike', { variant: 'quiet', tip: a.with && a.with.length ? `Removes ${a.with.join(', ')} with it` : undefined })}</span>` : O.chip('not decided')}${rowCtl(a, { ...ctl, canMove: false })}</span>`],
        detail: `${when(a.reason, () => `<p class="inote"><span class="why">${a.by === 'convo' ? 'Its reason' : 'Your words'}: ${md(a.reason)}</span></p>`)}${when(a.state === 'struck' && a.struckNote, () => O.inote(a.struckNote))}${refusal(a.id)}`,
      })), 'auto minmax(0, 1fr)') : '<p class="inote"><span>Nothing was added. Every row traces to something you said.</span></p>'));

    const reqs = when(has(c.reqs) || c.writing === 'What will be true when done', () => s('What will be true when done', { n: has(c.reqs) ? c.reqs.length : undefined },
      when(has(c.reqs), () => O.tbl('auto minmax(0, 1.2fr) minmax(0, 1fr)', ['', 'must be true', 'how we’ll know'], c.reqs.map((r) => ({
        class: rowClass(r), anchor: r.id,
        cells: [`<span>${O.idc(r.id)}</span>`, `<span class="strong wide">${md(r.text)} ${O.flags(r)}</span>`,
          `<span class="wide">${r.test ? `${esc(r.test)} passes: ${code(r.cmd)}${when(r.proves, () => `<span class="proves">${md(r.proves)}</span>`)}` : '<span class="is-bad">no evidence named</span>'} ${rowCtl(r, ctl)}</span>`],
        detail: `${refusal(r.id)}${when(r.hint, () => `<div class="hintrow">${O.inote(r.hint)}${when(r.hintAct, () => O.btn(r.hintAct, { icon: 'after' }))}</div>`)}`,
      })), 'auto minmax(0, 1fr)'))));

    const premises = when(has(c.premises) || c.writing === 'What I’m assuming', () => s('What I’m assuming', { n: has(c.premises) ? c.premises.length : undefined },
      when(has(c.premises), () => O.tbl('auto minmax(0, 1fr) minmax(0, 1fr)', ['', 'assumption', 'if wrong'], c.premises.map((p) => ({
        class: rowClass(p), anchor: p.id,
        cells: [`<span>${O.idc(p.id)}</span>`, `<span class="strong wide">${md(p.text)} ${O.flags(p)}</span>`,
          `<span class="wide">${p.survives === false ? O.chip('what you asked for cannot survive', 'bad') : O.chip('what you asked for survives')} ${md(p.ifWrong)} ${rowCtl(p, ctl)}</span>`],
        detail: `${when(p.reason, () => `<p class="inote"><span class="why">Its reason: ${md(p.reason)}</span></p>`)}${refusal(p.id)}`,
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
      cells: [`<span class="id">${i + 1}</span>`, `<span class="strong wide">${md(x.step)} ${O.flags(x)}</span>`, `<span class="wide">${esc(x.target)}</span>`, `<span>${x.undo === 'none' ? O.chip('none: cannot be undone', 'bad', 'warn') : esc(x.undo)}</span>`],
      detail: refusal(`step${i + 1}`),
    })), 'auto minmax(0, 1fr) auto') + when(c.then, () => `<p class="inote"><span>Then: ${md(c.then)}</span></p>`) + secRefusal('steps'))));

    const openQs = (c.questions || []).filter((q) => !q.answer);
    const doneQs = (c.questions || []).filter((q) => q.answer);
    const decisions = when(!drafting || has(c.questions), () => s('Decisions I need from you', { n: deciding && openQs.length ? openQs.length : undefined, variant: deciding && openQs.length ? 'attention' : '' },
      (deciding && openQs.length ? O.question(openQs[0], { picked: o.pickedQ, other: o.otherQ, n: 1, of: openQs.length > 1 ? openQs.length : 0, state: o.qState, error: o.qError })
        + each(openQs.slice(1), (q) => `<a class="need" href="#">${icon('question')}<span class="t">${O.idc(q.id)} ${md(q.q)}</span><span class="end">Next${icon('chevronRight')}</span></a>`) : '')
      + (!openQs.length ? `<p class="inote ok">${icon('check')}<span>None${doneQs.length ? '. Settled:' : '.'}</span></p>` : when(doneQs.length, () => '<p class="inote"><span>Settled:</span></p>'))
      + each(doneQs, O.qline)));

    const k = c.checks;
    const checks = when(k, () => s('Checks the machines run', {}, `<div class="checks-list"><span class="k">Done</span><span>${md(k.done)}</span>`
      + `<span class="k">Evidence</span><span>${md(k.evidence)}</span><span class="k">Steps</span><span>${md(k.steps)}</span>`
      + `<span class="k">Quality bar</span><span>Fixed for every epic: failing, low-quality or bad code is unacceptable; missing a platonic ideal is not a defect.</span>`
      + `${when(k.gate, () => `<span class="k">Review gate</span><span>${md(k.gate)}</span>`)}</div>${secRefusal('checks')}`));

    return `${intent}${failures}${additions}${reqs}${premises}${exclusions}${approach}${steps}${decisions}${checks}`;
  };

  // acceptBar draws the AcceptBar at a contract's foot: what is left to settle and Accept; Accept's confirm, with the
  // line that will be recorded and what follows; or what was done. a: { state: 'drafting' | 'closed' | 'revising' |
  //   'ready' | 'asking' | 'sending' | 'error' | 'newer' | 'accepted' | 'aside' | 'asideForm' | 'noConversation',
  //   left: [strings], name, version, next, undo, record, error, by, words, draft, epicGo }
  O.acceptBar = (a) => {
    const touch = O.touch();
    const talk = touch ? O.btn('Talk about it', { icon: 'chat', go: 'contract-talk' }) : '';
    const aside = O.btn('Set aside…', { variant: 'quiet', go: 'contract-set-aside-form' });
    const bar = (left, right, extra = '') => `<div class="${cls('cmdbar', 'acceptbar', extra)}">${left}<span class="end">${right}</span></div>`;
    const leftNote = (a.left || []).length ? O.inote(`${a.left.length} left: ${a.left.join('; ')}.`) : '';
    switch (a.state) {
      case 'drafting': return bar(O.inote('Still being drafted. It can be accepted once it is proposed.'), `${talk}${O.btn('Accept', { variant: 'primary', state: 'disabled' })}`);
      case 'revising': return bar(O.inote(`The conversation is revising v${a.version}. Accept opens again when v${a.version + 1} is proposed.`), `${talk}${aside}${O.btn('Accept', { variant: 'primary', state: 'disabled' })}`);
      case 'closed': return bar(leftNote, `${talk}${aside}${O.btn('Accept', { variant: 'primary', state: 'disabled' })}`);
      case 'noConversation': return bar(O.inote('Its conversation has ended: you can accept it or set it aside, but nothing can change it until a conversation takes the design.'), `${aside}${O.btn(`Accept v${a.version}…`, { variant: 'primary', state: (a.left || []).length ? 'disabled' : '' })}`);
      case 'ready': return bar(O.inote('Nothing is left to settle.', 'ok'), `${talk}${aside}${O.btn(`Accept v${a.version}…`, { variant: 'primary', go: 'contract-accept-confirm' })}`);
      case 'asking':
      case 'sending':
      case 'error': {
        const body = `<div class="askq"><b>Accept ${esc(a.name)} v${a.version}?</b><span>${md(a.next)}</span>${when(a.undo, () => `<span class="is-bad">${icon('warn')}${md(a.undo)}</span>`)}`
          + `<div class="record"><span class="t-label">Will be recorded</span><code>${esc(a.record)}</code></div>${when(a.state === 'error', () => O.inote(a.error, 'error'))}</div>`;
        const btns = `${O.btn('Not yet', { variant: 'quiet' })}${when(a.state === 'sending', '<span class="inote">accepting…</span>')}${O.btn(`Accept v${a.version}`, { variant: 'primary', state: a.state === 'sending' ? 'disabled' : '' })}`;
        return touch ? bar(O.inote('Nothing is left to settle.', 'ok'), `${talk}${O.btn(`Accept v${a.version}…`, { variant: 'primary' })}`) : bar(body, btns, 'asking');
      }
      case 'newer': return bar(O.inote(`v${a.version + 1} arrived while you were reading v${a.version}. Nothing was accepted. Read what changed, then accept.`, 'error'), `${talk}${O.btn(`Read v${a.version + 1}`, { variant: 'primary' })}`);
      case 'accepted': return bar(`<span class="inote ok">${icon('check')}<span>Accepted, and frozen at v${a.version}.</span></span>${O.by(a.by || 'you', { verb: 'Accepted', at: a.at })}`, O.btn(a.epicWords || 'Open its epic', { icon: 'pools', go: a.epicGo || 'design-epics-waiting' }));
      case 'asideForm': return touch ? bar(O.inote('Set aside: nothing is built from it, and it keeps its versions.'), `${O.btn('Set aside…', { variant: 'danger' })}`)
        : bar(`<div class="askq grow"><b>Set ${esc(a.name)} aside?</b><span>${md(a.next || 'Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again.')}</span>${when(a.undo, () => `<span class="is-attention">${icon('warn')}${md(a.undo)}</span>`)}<div class="form-row"><span class="t-label">Why, in your words</span><div class="field area focused">${esc(a.draft || '')}<span class="caret"></span></div></div></div>`,
          `${O.btn('Keep it proposed', { variant: 'quiet' })}${O.btn('Set aside', { variant: 'danger', state: a.draft ? '' : 'disabled' })}`, 'asking');
      case 'aside': return bar(`${O.inote(`Set aside ${a.at}. Nothing was built.`)}${O.by(a.by || 'you', { verb: 'Set aside', reason: a.words })}`, O.btn('Reopen', { icon: 'retry' }));
      default: return '';
    }
  };

  // acceptSheet draws Accept's confirm on touch: the same words as the desk's bar, as a sheet.
  O.acceptSheet = (a) => O.sheet(`<div class="sheet-body askq"><span>${md(a.next)}</span>${when(a.undo, () => `<span class="is-bad">${icon('warn')}${md(a.undo)}</span>`)}<div class="record"><span class="t-label">Will be recorded</span><code>${esc(a.record)}</code></div>${when(a.state === 'error', () => O.inote(a.error, 'error'))}</div>`
    + `<div class="foot">${O.btn('Not yet')}${O.btn(a.state === 'sending' ? 'Accepting…' : `Accept v${a.version}`, { variant: 'primary', state: a.state === 'sending' ? 'disabled' : '' })}</div>`, { title: `Accept ${a.name} v${a.version}?` });
  // asideSheet draws Set aside's form on touch.
  O.asideSheet = (a) => O.sheet(`<div class="sheet-body askq"><span>${md(a.next || 'Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again.')}</span>${when(a.undo, () => `<span class="is-attention">${icon('warn')}${md(a.undo)}</span>`)}<div class="form-row"><span class="t-label">Why, in your words</span><div class="field area focused">${esc(a.draft || '')}<span class="caret"></span></div></div></div>`
    + `<div class="foot">${O.btn('Keep it proposed')}${O.btn('Set aside', { variant: 'danger', state: a.draft ? '' : 'disabled' })}</div>`, { title: `Set ${a.name} aside?` });

  // contractBand draws the band at a contract's top: the design it belongs to, and every contract of that design with
  // this one marked, so the next one is one press away. d: { slug, words, blocker, contracts: [{ name, state, go }] }
  O.contractBand = (d, cur) => `<div class="band"><a class="epic-pin" href="${O.go(d.go || 'design-overview')}">${icon('design')}<span class="slug">${esc(d.slug)}</span><span class="words">${esc(d.words || '')}</span>${when(d.blocker, () => `<span class="blocker">${esc(d.blocker)}</span>`)}<span class="end"><span>open the design</span>${icon('chevronRight')}</span></a>`
    + `<nav class="tstrip" aria-label="this design's contracts">${each(d.contracts, (c) => { const [word, tone] = O.CSTATE[c.state] || [c.state, '']; return `<a class="${cls('tchip', 'cchip', cur === c.name && 'cur')}" href="${O.go(c.go || 'contract-proposed')}"${attrs({ 'aria-current': cur === c.name ? 'page' : undefined })}><span>${esc(c.name)}</span><span class="${cls('st', tone && `is-${tone}`)}">${esc(c.short || word)}</span></a>`; })}</nav></div>`;

  // contractCmds draws a contract's commands at the desk.
  O.contractCmds = (c, o = {}) => when(c.state !== 'accepted', () => O.iconBtn('more', 'Split this contract, move rows, rename it', { tipSide: 'left', go: 'split-by-hand' }));

  // contractPage draws a contract's page. c: the contract. o: { design (for the band), bar (the AcceptBar's data),
  //   versions, readFirst, say, menuFor, menu, unread, pickedQ, close, back, over, top (html above the sections), goal }
  O.contractPage = (c, o = {}) => {
    const [word, tone] = O.CSTATE[c.pill || c.state] || [c.state, ''];
    return O.recordPage({
      label: 'contract', here: c.name, crumbs: [{ t: 'tidepool' }, { t: o.design ? o.design.slug : 'tide-alerts' }], crumbsDesk: [{ t: o.design ? o.design.slug : 'tide-alerts', go: 'design-overview' }],
      up: o.up === undefined ? 'design-overview' : o.up, back: o.back || 'design-overview', close: o.close || 'rail-design',
      state: O.pill(c.pillWords || `${word}${c.version ? ` · v${c.version}` : ''}${c.age ? ` · ${c.age}` : ''}`, tone), cmds: O.contractCmds(c, o), menu: o.titleMenu, note: o.note,
      band: when(o.design, () => O.contractBand(o.design, c.name)),
      body: `${when(o.goal, () => O.goalBanner(o.goal))}${when(o.notice, () => o.notice)}${O.dline(c, o)}${O.readFirst(o.readFirst)}${o.top || ''}${O.contractBody(c, o)}`,
      foot: o.bar ? O.acceptBar(o.bar) : '', over: o.over, scrollTo: o.scrollTo,
    });
  };

  // moveMenu draws the menu that moves a row to another contract of the design, or holds it in one more. A requirement
  // lives in exactly one contract; a failure or an assumption may be held by more than one.
  // m: { id, also (the row may be held in more than one), targets: [{ name, sub, hover, has }] }
  O.moveMenu = (m) => `<div class="menu two" role="menu"><div class="menu-head">${m.also ? `Also hold ${esc(m.id)} in` : `Move ${esc(m.id)} to`}</div>${each(m.targets, (t) => `<button class="${cls('menu-item', t.hover && 'hover', t.has && 'off')}" role="menuitem"${t.has ? ' disabled' : ''}>${icon('doc')}<span>${esc(t.name)}</span><span class="sub">${esc(t.has ? 'already holds it' : t.sub)}</span></button>`)}<div class="menu-sep"></div><button class="menu-item" role="menuitem">${icon('plus')}<span>A new contract…</span><span class="sub">${esc(m.id)} is its first row</span></button></div>`;
  // rowMenu draws a row's More: what can be done with the row besides talking about it.
  O.rowMoreMenu = (row) => O.menu([{ label: 'Talk about this row', icon: 'chat' }, { label: 'Move to another contract…', icon: 'arrow', hover: true },
    ...(/^[FP]/.test(row.id) ? [{ label: 'Also hold in another contract…', icon: 'plus' }] : []), 'sep', { label: 'Copy its id', icon: 'doc', sub: row.id }]);

  // splitForm draws the SplitForm: choosing the rows of this contract that go to a new one. A row that another
  // chosen or kept row needs says so, and the order between the two contracts follows from what is chosen.
  // f: { from, name, groups: [{ name, rows: [{ id, text, on, note }] }], order, lines: [n, n], care: [a, b] }
  O.splitForm = (f) => `<div class="splitform"><div class="form-row"><span class="t-label">The new contract’s name</span>${O.field({ icon: 'doc', value: f.name, state: 'focused' })}</div>`
    + each(f.groups, (g) => `<div class="pickgroup"><span class="t-label">${esc(g.name)}</span>${each(g.rows, (r) => `<label class="${cls('pickline', r.on && 'on')}">${icon(r.on ? 'boxOn' : 'box')}${O.idc(r.id)}<span class="t">${md(r.text)}</span>${when(r.note, () => `<span class="note">${md(r.note)}</span>`)}</label>`)}</div>`)
    + `<div class="checks-list"><span class="k">Order</span><span>${md(f.order)}</span><span class="k">Length</span><span>${esc(f.from)}: ${O.lengthMeter(f.lines[0], { bare: true })} · ${esc(f.name)}: ${O.lengthMeter(f.lines[1], { bare: true })}</span>`
    + `<span class="k">Care</span><span>${esc(f.from)}: ${O.careChip(f.care[0])} · ${esc(f.name)}: ${O.careChip(f.care[1])}</span></div>`
    + `<div class="foot">${O.btn('Cancel', { variant: 'quiet' })}<span class="end">${O.btn(`Split off ${f.name}`, { variant: 'primary' })}</span></div></div>`;
})();
