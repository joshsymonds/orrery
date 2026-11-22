// Round 8 wireframe: the design growing while its conversation works. Research arriving, the questions it asks, the
// approaches it compares, and the draft's sections forming: the failure table and its level of care, the assumptions
// and their if-wrong clauses.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const grow = D.reg('The design growing');

  const exploring = (over = {}) => D.design({ stage: 'Explore', tone: 'live', pills: [['exploring · 8m', 'live']], stageWords: { Explore: '3 reports back · 1 reading · 1 blocked' },
    now: 'Three reports are back, one is still reading, and one is blocked: its reproduction writes files, so research did not run it.',
    research: D.researchAll({ running: true }), researchNote: '3 returned · 1 running · 1 blocked', log: D.log('start'), ...over });
  const researchConvo = { items: D.talk('research'), work: D.work({ live: true, state: 'exploring' }), dock: D.DOCK.working('Read', 'push/send.go', '0:42') };
  const open = (key) => exploring({ research: D.researchAll({ running: true }).map((r) => (r.name === D.research[key].name ? { ...r, open: true } : r)), scrollTo: '#research' });

  grow('design-research', 'Research arriving', 'Each research step is a row from the moment it starts: its question, then its answer in a line when it returns. A report that could not find something says NOT FOUND and wears a chip; one that could not do what it needed is blocked and says why; a running one says what it is reading. Nothing here waits on you.', () => ({
    convo: researchConvo, tone: 'live', record: () => O.designPage(exploring()),
  }));
  grow('research-report', 'A research report, opened', 'A report is its answer, then one line for each claim with the file and line that shows it, then what was looked for and not found with the command that looked, then what was not inspected. Under it: the rows of the design that came from it.', () => ({
    convo: researchConvo, tone: 'live', record: () => O.designPage(open('office')),
  }));
  grow('research-not-found', 'A report that found nothing', 'NOT FOUND is an answer, drawn in attention so it is not read as a fact. The report says what was checked and what was out of reach, and names the assumption the design now rests on; that assumption wears “rests on a NOT FOUND” wherever it is drawn.', () => ({
    convo: researchConvo, tone: 'live', record: () => O.designPage(open('shift')),
  }));
  grow('research-blocked', 'A report that is blocked', 'Research only reads. When the question needs something run that writes files, the report is blocked: it gives the exact command and says it was not run. The conversation can hand the command to a test run; nothing asks you.', () => ({
    convo: researchConvo, tone: 'live', record: () => O.designPage(open('stale')),
  }));

  // ---------- questions ----------

  const asking = (o = {}, over = {}) => D.design({ stage: 'Explore', tone: 'attention', pills: [['asks you 2 questions · 4m', 'attention']], stageWords: { Explore: '5 reports · asks you 2 questions' },
    now: 'Two questions only you can answer, before the conversation compares ways to do this.',
    ask: O.question(D.Q.Q1, { n: 1, of: 2, ...o }),
    needs: [{ icon: 'question', ids: ['Q2'], text: D.Q.Q2.q, act: 'Next', go: 'design-questions' }],
    research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start'), ...over });
  const askWork = D.work({ asks: [{ name: 'tide-alerts', asks: 'asks: who should hear about a change?', act: 'Answer', go: 'design-questions' }], state: 'asks you 2 questions' });
  const askConvo = { items: D.talk('questions'), work: askWork, here: D.SLUG, dock: D.DOCK.waiting };
  grow('design-questions', 'The conversation asks', 'A question the conversation asks through the design is the Ask, under Now: who asks, the question, its options with what each does, the recommended one marked with its reason. Two questions are “1 of 2”; the page keeps one loud thing. It can also be answered in words in the conversation, which records it as yours.', () => ({
    convo: askConvo, tone: 'attention', record: () => O.designPage(asking()),
  }), { differs: ['On touch the options are 48 high and key caps are not drawn.'] });
  grow('design-question-picked', 'A question, picked', 'Pick, then confirm, as an epic’s question is answered. The line that will be recorded is shown before it is sent, with “you” in it.', () => ({
    convo: askConvo, tone: 'attention', record: () => O.designPage(asking({ picked: 1 })),
  }));
  grow('design-question-other', 'A question, answered in other words', 'Something else takes a typed answer. The conversation reads it; nothing is chosen for you.', () => ({
    convo: askConvo, tone: 'attention', record: () => O.designPage(asking({ other: 'The office, the pilots on shift, and the duty harbour master.' })),
  }));
  const answeredD = () => D.design({ stage: 'Approach', tone: 'live', pills: [['comparing approaches · 1m', 'live']], stageWords: D.words('Approach', 'comparing three'),
    now: 'Both questions are answered. The conversation is comparing ways to do it.', questions: D.QS12, research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q12') });
  grow('design-questions-answered', 'Questions, answered', 'A settled question is one line: who answered, the question, the answer, and your own words when you gave any. It stays on the design for good, and each row it shaped says “from Q2”.', () => ({
    convo: { items: D.talk('answered'), work: D.work({ live: true, state: 'comparing approaches' }), dock: D.DOCK.working('step_start', 'research · pilot pushes', '0:12') }, tone: 'live', record: () => O.designPage(answeredD()),
  }));

  // ---------- approaches ----------

  const comparing = (appr) => D.design({ stage: 'Approach', tone: 'attention', pills: [['asks you to choose an approach · 2m', 'attention']], stageWords: D.words('Approach', 'three compared · yours to choose'),
    now: 'Three ways to do it. One is recommended; the choice is yours.', approaches: { ...D.approaches, ...appr }, questions: D.QS12, research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q12') });
  const apprWork = D.work({ asks: [{ name: 'tide-alerts', asks: 'three approaches to choose from', act: 'Choose', go: 'design-approaches' }], state: 'asks you to choose an approach' });
  const apprConvo = { items: D.talk('approach'), work: apprWork, here: D.SLUG, dock: D.DOCK.waiting };
  grow('design-approaches', 'Approaches, compared', 'Two or three ways to do it, side by side with the same four facts for each: its shape, what it costs, where it wins or loses, and when to think again. The recommended one is marked and says why. Each names the research it rests on.', () => ({
    convo: apprConvo, tone: 'attention', record: () => O.designPage(comparing({})),
  }), { differs: ['On touch the approaches stack, one card each, the recommended one first.'] });
  grow('design-approach-picked', 'An approach, picked', 'Pick, then confirm, with the line that will be recorded.', () => ({
    convo: apprConvo, tone: 'attention', record: () => O.designPage(comparing({ picked: 0 })),
  }));
  const drafting = (over = {}) => D.design({ stage: 'Draft', tone: 'live', pills: [['drafting · 6m', 'live']], stageWords: D.words('Draft', 'writing what will be true when done'),
    now: 'The conversation is drafting: what could go wrong is written, and what will be true when done is being written now.',
    contracts: [{ name: 'tide-alerts', title: 'The harbour office and the pilots on shift hear when a published tide table changes.', care: 'severe', after: [], state: 'drafting', go: 'contract-drafting' }], contractsNote: '1 · being drafted',
    approaches: D.CHOSEN, questions: D.QS12, research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q12', 'approach'), ...over });
  grow('design-approach-chosen', 'An approach, chosen', 'The chosen approach keeps its card and says who chose it; the others stay beside it with why they lose and when to think again, and become “why not the other ways” in each contract. From here the design has a contract, being drafted.', () => ({
    convo: { items: D.talk('chosen').concat(D.TALK.draft.slice(0, 1)), work: D.work({ live: true, grid: ['live'], state: 'drafting' }), dock: D.DOCK.working('contract_row', 'F3 An alert named the wrong port', '0:02') }, tone: 'live', record: () => O.designPage(drafting({ scrollTo: '#approach' })),
  }));
  grow('design-drafting', 'The design while its draft is written', 'The design’s page reads newest stage first. While the draft is written it has one contract, named for the design, and its row says what it holds so far.', () => ({
    convo: { items: D.talk('draft'), work: D.work({ live: true, grid: ['live'], state: 'drafting' }), dock: D.DOCK.working('contract_row', 'R5 One table makes one alert.', '0:04') }, tone: 'live', record: () => O.designPage(drafting()),
  }));

  // ---------- the draft's sections forming ----------

  // The one contract before the split holds every row written so far.
  const ALLF = [...D.contract('feed').failures, ...D.contract('office').failures.map((f) => ({ ...f, also: undefined })), D.contract('pilots').failures[1], ...D.contract('history').failures].sort((a, b) => Number(a.id.slice(1)) - Number(b.id.slice(1)));
  const draft = (over = {}, marks = {}) => {
    const c = D.contract('office', { name: 'tide-alerts', title: 'The harbour office and the pilots on shift hear when a published tide table changes.', state: 'drafting', pillWords: 'being drafted · 6m', intent: D.IDEA, care: 'severe', careBy: ['F3'], lines: 0, after: [], record: 'being drafted since 13:33 · not proposed yet',
      failures: ALLF, additions: undefined, reqs: [], premises: [], exclusions: [], approach: '', alternatives: [], steps: [], then: '', checks: undefined, ...over });
    ['failures', 'reqs', 'premises'].forEach((k) => { c[k] = c[k].map((r) => (marks[r.id] ? { ...r, ...marks[r.id] } : r)); });
    return c;
  };
  const DRAFT_BAND = () => ({ slug: D.SLUG, words: 'being drafted', go: 'design-drafting', contracts: [{ name: 'tide-alerts', state: 'drafting', go: 'contract-drafting' }] });
  const draftConvo = { items: D.talk('draft'), work: D.work({ live: true, grid: ['live'], state: 'drafting' }), here: 'tide-alerts', dock: D.DOCK.working('contract_row', 'R5 One table makes one alert.', '0:04') };
  const R = (key, id) => D.contract(key).reqs.find((r) => r.id === id);

  grow('contract-drafting', 'A contract’s sections forming', 'The record is the document, so the draft can be read while it is written: a row appears when the conversation writes it. A section that is not written yet is not drawn; the one being written says so, and its newest row is dashed until it is whole. A draft has no version and cannot be accepted.', () => ({
    convo: draftConvo, tone: 'live', label: 'contract',
    record: () => O.contractPage(draft({ writing: 'What will be true when done', reqs: [R('feed', 'R1'), R('office', 'R4'), { ...R('office', 'R5'), pending: 'adding', test: '', cmd: '' }] }), { design: DRAFT_BAND(), bar: { state: 'drafting' } }),
  }));
  grow('contract-failures', 'The failure table, and the level of care', 'Each failure is written as you would experience it and rated limited, serious or severe. The worst row sets the level of care, and the line under the table names it. A rating the conversation inferred, where you said nothing, is marked and can be set by you from the row.', () => ({
    convo: { ...draftConvo, dock: D.DOCK.working('contract_row', 'F6 An alert went out for a withdrawn table', '0:02') }, tone: 'live', label: 'contract',
    record: () => O.contractPage(draft({ writing: 'What could go wrong, and how much we care', careNote: 'you said so in Q2' }, { F3: { from: ['Q2'] }, F6: { inferred: true }, F7: { pending: 'adding' } }), { design: DRAFT_BAND(), bar: { state: 'drafting' }, ratingMenu: O.touch() ? undefined : 'F6' }),
    phoneOver: () => O.sheet(O.menu([{ label: 'limited', sub: 'you recover in minutes and lose only time' }, { label: 'serious', sub: 'real effort or money, or someone else is affected' }, { label: 'severe', sub: 'cannot be undone, harms someone, or exposes a secret' }], { class: 'two' }), { title: 'How bad would F6 be for you?', sub: 'The conversation inferred “limited”. You have not said.' }),
  }), { differs: ['On touch the ratings are a sheet.'] });
  const PREM = [...D.contract('feed').premises, ...D.contract('office').premises, ...D.contract('pilots').premises];
  grow('contract-assumptions', 'Assumptions, and what happens if each is wrong', 'An assumption is a fact the design depends on, with where it was seen. Its if-wrong clause opens with a verdict: what you asked for survives, or cannot. One that rests on something research did not find says so in the row.', () => ({
    convo: { ...draftConvo, dock: D.DOCK.working('contract_row', 'P4 Pilots’ phones already receive pushes', '0:03') }, tone: 'live', label: 'contract',
    record: () => O.contractPage(draft({ writing: 'What I’m assuming', reqs: [R('feed', 'R1'), R('feed', 'R2'), R('office', 'R4'), R('office', 'R5'), R('office', 'R6'), R('pilots', 'R8'), R('pilots', 'R9')], premises: PREM }, { F3: { from: ['Q2'] }, P4: { pending: 'adding' } }), { design: DRAFT_BAND(), bar: { state: 'drafting' }, scrollTo: 'section[aria-label="What I’m assuming"]' }),
  }));
})();
