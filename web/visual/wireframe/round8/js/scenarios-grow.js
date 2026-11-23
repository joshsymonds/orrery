// Round 8 wireframe: the design growing. Research the Director starts by itself, its questions asked in the
// conversation and answered there in a line each, the approaches, and the first draft. The design's pane is the record
// of it; the conversation is where he reads and answers.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const grow = D.reg('The design growing');

  // ---------- research ----------

  const rs = (over = {}) => D.design({ stage: 'Research', tone: 'live', pills: [['research · 4m', 'live'], ['4 questions for you', 'attention']], stageWords: { Research: '3 back · 1 running · 1 blocked', Questions: '4 asked in the conversation' },
    now: 'Three scouts are back, one is still reading, and one could not run. Four questions are open in the conversation.',
    needs: [{ icon: 'question', ids: ['Q1', 'Q2', 'Q3', 'Q4'], text: 'each has its own box under Questions', act: 'Go to them', go: 'design-questions' }],
    questions: D.QS.asked(), research: D.researchAll({ running: true }), researchNote: '3 returned · 1 running · 1 blocked', log: D.log('start'), scrollTo: '#research', ...over });
  const rsConvo = { items: D.talk('research', 6), work: D.work({ live: true, state: 'researching', asks: [{ name: D.SLUG, asks: '4 questions open, each with its own box', act: 'Open', go: 'design-questions' }] }), here: D.SLUG, dock: D.DOCK.working('Read', 'push/send.go', '0:42') };
  const open = (key, running = true) => D.researchAll({ running }).map((r) => (r.name === D.research[key].name ? { ...r, open: true } : r));
  grow('design-research', 'Research, running by itself', 'PROCESS.md 2 · correction 4 [C L2230 63c9ab18]',
    'The Director sends out read-only scouts without being asked and says so in the conversation. Each is a row in the design: its question, then its answer in a line, or what it is doing while it runs. Each running scout is also a line above the composer, and the inbox shows the design under its conversation, so a step of a design is never invisible, which is what he could not see before [T L748]. There is no control that starts research.', () => ({
      convo: rsConvo, record: () => O.designPage(rs()),
    }));
  grow('research-report', 'A research report, opened', 'PROCESS.md 2 · agreed [C L310], [C L580 queued]',
    'He reads research as the Director’s bullets in the conversation. A row opens to the scout’s own report for the times he wants the source: the answer, each claim with its file and line, what was not inspected, and the rows of the contracts that came from it.', () => ({
      convo: rsConvo, record: () => O.designPage(rs({ research: open('hash') })),
    }));
  grow('research-not-found', 'Research that did not find it', 'PROCESS.md 2 · agreed [C L310], [C L580 queued]',
    'NOT FOUND is an answer, in attention, with exactly what was checked. What rests on it is carried as an assumption, and the report says which row: pilot-push P1. The Director said the same in the conversation.', () => ({
      convo: rsConvo, record: () => O.designPage(rs({ research: open('shift') })),
    }));
  grow('research-blocked', 'A research step that could not run', 'PROCESS.md 2 · agreed [C L310], [C L580 queued]',
    'Research only reads. A step that would have had to write says so, gives the command it did not run, and says what the Director does about it. Nothing is asked of him.', () => ({
      convo: rsConvo, record: () => O.designPage(rs({ research: open('stale') })),
    }));

  // ---------- questions ----------

  const FB = 'owner’s feedback [C L2290 d4bc3c81]';
  const IDS = ['Q1', 'Q2', 'Q3', 'Q4'];
  const INTRO = D.TALK.asks[1];
  const early = (q) => (q.id === 'Q3' ? { ...q, contract: undefined, concerns: [] } : q);
  // qs gives the four questions at a moment, as both places draw them. over replaces any by id.
  const four = (upTo, over = {}) => { const now = { ...D.qNow(upTo), ...over }; return Object.fromEntries(IDS.map((id) => [id, early(now[id])])); };
  const listOf = (map) => IDS.map((id) => map[id]);
  const qd = (map, over = {}) => D.design({ stage: 'Research', tone: 'attention', pills: [['research · 2m', 'live'], ['4 questions for you', 'attention']], stageWords: { Research: '3 scouts out', Questions: '4 asked · 0 settled' },
    now: 'Three scouts are out, and four questions are open. Each has its own box here and in the conversation.',
    needs: [{ icon: 'question', ids: IDS, text: 'each has its own box under Questions', act: 'Go to them', go: 'design-questions' }],
    questions: listOf(map), qChat: 'design-questions', research: D.researchAll({ running: true }).slice(2).map((r) => ({ ...r, state: 'running', clock: '1:40', doing: 'reading', answer: '', evidence: [], age: '' })), researchNote: '3 running', log: D.log('start'), scrollTo: '#questions', ...over });
  const qc = (map, tail = [], dock = D.DOCK.waiting) => ({ items: [INTRO, D.qblock(IDS, map, 'design-questions'), ...tail], work: D.work({ live: true, state: '4 questions for you', asks: [{ name: D.SLUG, asks: `${listOf(map).filter((q) => !q.answer).length} questions open, each with its own box`, act: 'Open', go: 'design-questions' }] }), here: D.SLUG, dock, reader: { scroll: 'start' } });
  grow('design-questions', 'The Director asks: each question is its own thread', `PROCESS.md 3 · ${FB}`,
    'The Director still asks in the conversation, two to four at a time, each with its options and a recommendation, and the turn ends on them without the blocking question tool. What changed is the shape: each question is its own block with its own answer box, so he never answers “1. Yes. 2. Yes.” in one message. The same four threads are in the design under Questions, drawn from the same data. Each has Accept, which takes the recommendation and is the same as typing it.', () => ({
      convo: qc(four('asks')), record: () => O.designPage(qd(four('asks'))), phone: () => D.convo(qc(four('asks'))),
    }), { differs: ['On touch this is the conversation; the design, opened from its name in the title as a sheet, holds the same four threads.'] });
  const acc1 = () => four('asks', { Q1: D.SETTLED.Q1() });
  grow('question-accept', 'Accept takes the recommendation', FB,
    'He presses Accept on Q1 in the conversation. It settles at once, with no turn of the Director’s: the block folds to one line that says what was recorded, that he settled it, and how. The design shows the same line at the same moment, and one line in the transcript tells the Director it is his answer to Q1. The other three are untouched.', () => ({
      convo: qc(acc1(), [D.TALK.answered[0]]), record: () => O.designPage(qd(acc1(), { pills: [['research · 2m', 'live'], ['3 questions for you', 'attention']], stageWords: { Research: '3 scouts out', Questions: '4 asked · 1 settled' }, now: 'Q1 is settled. Three questions are open.', log: [D.LOG.q124[0], ...D.log('start')] })),
    }));
  const typing = () => four('asks', { Q1: D.SETTLED.Q1(), Q2: { ...D.Q.Q2, draft: 'Office and the pilots on shift.', focused: true } });
  grow('question-typing', 'Typing an answer in the design', FB,
    'The box under a question is the same in the design as in the conversation. Here he types his answer to Q2 in the design. Send makes it his answer to Q2 and nothing else; the Director reads it as that. While there is a draft, Send is the lit control and Accept steps back.', () => ({
      convo: qc(acc1(), [D.TALK.answered[0]]), record: () => O.designPage(qd(typing(), { pills: [['research · 2m', 'live'], ['3 questions for you', 'attention']], stageWords: { Research: '3 scouts out', Questions: '4 asked · 1 settled' }, now: 'Q1 is settled. Three questions are open.', scrollTo: '#Q2', log: [D.LOG.q124[0], ...D.log('start')] })),
    }));
  const ansMap = () => four('answered');
  const ans = (over = {}) => D.design({ stage: 'Questions', tone: 'attention', pills: [['Q3 is open', 'attention']], stageWords: D.words('Questions', '3 of 4 settled · Q3: the Director answered you', { Research: '4 back · 1 blocked' }),
    now: 'Three questions are settled, each in its own thread. On Q3 you asked something; the Director answered there, and it stays open until you say.',
    needs: [{ icon: 'question', ids: ['Q3'], text: 'Every change, or only the next two days? The Director answered what you asked, 13:22', act: 'Go to it', go: 'design-questions-answered' }],
    questions: listOf(ansMap()), qChat: 'design-questions-answered', research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q124'), scrollTo: '#questions', ...over });
  const aConvo = { items: [INTRO, D.qblock(IDS, ansMap(), 'design-questions-answered'), ...D.TALK.answered], work: D.work({ state: 'Q3 is open', asks: [{ name: D.SLUG, asks: 'Q3: the Director answered what you asked', act: 'Open', go: 'design-questions-answered' }] }), here: D.SLUG, dock: D.DOCK.done('13:22'), reader: { scroll: 'start' } };
  grow('design-questions-answered', 'A question can go back and forth before it settles', `PROCESS.md 3 · ${FB}`,
    'He often answers with a question, or with something that is none of the options. Each thread takes that. On Q3 he asked what the office does today; the Director answered in the same thread, the block says so in attention, and its box is still there. Nothing is recorded as his answer until he gives one [D2 L3982]. Three other questions settled meanwhile, each on its own: one by Accept in the conversation, one typed in the design, one typed in the conversation.', () => ({
      convo: aConvo, record: () => O.designPage(ans()),
    }));
  const open4 = () => ({ ...ansMap(), Q4: { ...D.SETTLED.Q4(), openThread: true } });
  grow('question-not-option', 'An answer that is none of the options', `PROCESS.md 3 [D2 L4596] · ${FB}`,
    '“However many.” is not one of Q4’s options. The Director reads it, says in the thread what it took it as, and records that with his words. The settled line keeps the thread behind it, so what he said and how it was read stay together. Had the reading been wrong, he would say so in the same box.', () => ({
      convo: { ...aConvo, items: [INTRO, D.qblock(IDS, open4(), 'question-not-option'), ...D.TALK.answered] }, record: () => O.designPage(ans({ questions: listOf(open4()), qChat: 'question-not-option', scrollTo: '#Q4' })),
    }));

  // ---------- approaches ----------

  const ap = (over = {}) => D.design({ stage: 'Design', tone: 'attention', pills: [['3 approaches compared', 'attention'], ['Q3 is open', 'attention']], stageWords: D.words('Design', '3 approaches · A recommended'),
    now: 'The Director compared three approaches in the conversation and recommends the first. It goes on with that one unless you say otherwise.',
    approaches: { ...D.approaches, asked: '13:28' }, questions: D.QS.answered(), research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q124'), scrollTo: '#approach', ...over });
  grow('design-approaches', 'The approaches, compared in the conversation', 'PROCESS.md 4 · agreed [C L310], [C L580 queued]',
    'A, B and C with the recommended one first and why the others lose: that is a message in the conversation. The design keeps the same comparison as cards with the same facts for each, and the research each rests on. There is nothing to press: he answers as he answers any question.', () => ({
      convo: { items: D.talk('approach', 4).slice(0, -2), work: D.work({ state: '3 approaches compared', asks: [{ name: D.SLUG, asks: 'three approaches: A, unless you say otherwise', act: 'Open', go: 'design-approaches' }] }), here: D.SLUG, dock: D.DOCK.waiting }, record: () => O.designPage(ap()),
    }));
  grow('design-approach-chosen', 'The approach, chosen in three words', 'PROCESS.md 4',
    '“Yes, the sender.” The chosen approach is marked, with who chose it and his words; the others stay, each with when to reconsider it.', () => ({
      convo: { items: D.talk('approach', 4), work: D.work({ live: true, state: 'drafting' }), here: D.SLUG, dock: D.DOCK.working('contract_row', 'F1 The office received the same alert many times.', '0:05') },
      record: () => O.designPage(ap({ tone: 'live', pills: [['drafting', 'live'], ['Q3 is open', 'attention']], stageWords: D.words('Design', 'a sender on the change record'), now: 'The approach is chosen. The Director is drafting.', approaches: D.CHOSEN, log: D.log('start', 'q124', 'approach') })),
    }));

  // ---------- the first draft ----------

  const draft = () => D.contract('office', { name: 'tide-alerts', title: 'The harbour office and the pilots on shift hear when a published tide table changes.', state: 'drafting', care: 'severe', careBy: ['F2'], lines: 17, after: [], open: 1,
    intent: D.IDEA, writing: 'What will be true when done', reqs: D.BASE.office.reqs.slice(0, 2).map((r, i) => (i === 1 ? { ...r, pending: 'adding' } : r)),
    additions: [], premises: [], exclusions: [], approach: '', alternatives: [], steps: [], then: '', checks: null, questions: [D.Q3_ASKED_BACK] });
  const dConvo = { items: D.talk('draft', 5), work: D.work({ grid: ['draft'], live: true, state: 'drafting' }), here: D.SLUG, dock: D.DOCK.working('contract_row', 'R2 One table makes one alert.', '0:04') };
  const dList = () => [{ name: 'tide-alerts', title: 'The harbour office and the pilots on shift hear when a published tide table changes.', care: 'severe', lines: 17, after: [], state: 'drafting', go: 'contract-drafting' }];
  grow('design-drafting', 'The first draft, being written', 'PROCESS.md 4 · agreed [C L1925], [C L1976]',
    'A draft is a contract of the design from its first row. The design lists it with its state; its level of care is already set by the worst thing that could go wrong, which he rated in his first reply.', () => ({
      convo: dConvo, record: () => O.designPage(ap({ tone: 'live', pills: [['drafting', 'live'], ['Q3 is open', 'attention']], stageWords: D.words('Design', 'drafting 1 contract'), now: 'The Director is drafting one contract. What could go wrong is written; what will be true when done is being written.', approaches: D.CHOSEN, contracts: dList(), contractsNote: '1 being drafted', log: D.log('start', 'q124', 'approach'), scrollTo: '#contracts' })),
    }));
  grow('contract-drafting', 'A contract while it is drafted', 'round 6 flows.md 7 · agreed [C L1925], [C L1976]',
    'The draft is read as it is written, row by row, in the middle, as anything opened is: its head says contract, then the design, then this contract. A section not yet written is not drawn; the one being written says so, and the row being added is dashed. Accept is closed until it is proposed.', () => ({
      convo: { ...dConvo, here: 'tide-alerts' },
      record: () => O.contractPage(draft(), { design: { slug: D.SLUG, words: 'drafting 1 contract', contracts: dList() }, bar: { state: 'drafting' } }),
    }));
})();
