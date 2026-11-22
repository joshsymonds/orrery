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
    needs: [{ icon: 'question', ids: ['Q1', 'Q2', 'Q3', 'Q4'], text: 'asked in the conversation at 13:04', act: 'Answer there', go: 'design-questions' }],
    questions: D.QS.asked(), research: D.researchAll({ running: true }), researchNote: '3 returned · 1 running · 1 blocked', log: D.log('start'), scrollTo: '#research', ...over });
  const rsConvo = { items: D.talk('research', 6), work: D.work({ live: true, state: 'researching', asks: [{ name: D.SLUG, asks: '4 questions, asked at 13:04', act: 'Open', go: 'design-questions' }] }), here: D.SLUG, dock: D.DOCK.working('Read', 'push/send.go', '0:42') };
  const open = (key, running = true) => D.researchAll({ running }).map((r) => (r.name === D.research[key].name ? { ...r, open: true } : r));
  grow('design-research', 'Research, running by itself', 'PROCESS.md 2 · correction 4 [C L2230 63c9ab18]',
    'The Director sends out read-only scouts without being asked and says so in the conversation. Each is a row in the design: its question, then its answer in a line, or what it is doing while it runs. The design’s tile carries the running dot, and the inbox shows the design under its conversation, so a step of a design is never invisible, which is what he could not see before [T L748]. There is no control that starts research.', () => ({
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

  const qs = (over = {}) => D.design({ stage: 'Questions', tone: 'attention', pills: [['4 questions for you', 'attention']], stageWords: D.words('Questions', '4 asked · 0 settled', { Research: '4 back · 1 blocked' }),
    now: 'The research is back. Four questions are open; the Director asked them in the conversation and goes on drafting what does not depend on them.',
    needs: [{ icon: 'question', ids: ['Q1', 'Q2', 'Q3', 'Q4'], text: 'asked in the conversation at 13:04, each with a recommendation', act: 'Answer there', go: 'design-questions' }],
    questions: D.QS.asked(), research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start'), scrollTo: '#questions', ...over });
  const qConvo = { items: D.talk('research', 5), work: D.work({ state: '4 questions for you', asks: [{ name: D.SLUG, asks: '4 questions, asked at 13:04: answer by number', act: 'Open', go: 'design-questions' }] }), here: D.SLUG, dock: D.DOCK.waiting };
  grow('design-questions', 'The Director asks, in the conversation', 'PROCESS.md 3',
    'Questions are asked in prose, numbered, two to four at a time, each with its options and a recommendation. They are in the conversation, where he answers, and the turn ends on them without the blocking question tool. The design keeps each one as a row that says where it was asked; the band and the tile say four things wait on him.', () => ({
      convo: qConvo, record: () => O.designPage(qs()),
    }));
  const ans = (over = {}) => D.design({ stage: 'Questions', tone: 'attention', pills: [['Q3 is open', 'attention']], stageWords: D.words('Questions', '3 of 4 settled · Q3: you asked back', { Research: '4 back · 1 blocked' }),
    now: 'Three questions are settled from your reply. On Q3 you asked back; the Director answered, and it stays open until you say.',
    needs: [{ icon: 'question', ids: ['Q3'], text: 'Every change, or only the next two days? The Director answered your question at 13:22', act: 'Answer there', go: 'design-questions-answered' }],
    questions: D.QS.answered(), qChat: 'design-questions-answered', research: D.researchAll(), researchNote: '4 returned · 1 blocked', log: D.log('start', 'q124'), scrollTo: '#questions', ...over });
  const aConvo = { items: D.talk('answered', 4), work: D.work({ state: 'Q3 is open', asks: [{ name: D.SLUG, asks: 'Q3: every change, or only the next two days?', act: 'Open', go: 'design-questions-answered' }] }), here: D.SLUG, dock: D.DOCK.done('13:22') };
  grow('design-questions-answered', 'He answers in one message; the record takes it from his words', 'PROCESS.md 3 · correction 4 [C L2230 63c9ab18]',
    'One reply, by number, a few words each. The Director records each answer with a tool, and one line in the transcript says what was recorded. In the design each settled question shows the answer, that he settled it, and the words it was taken from, exactly as typed. His third line was a question back, so Q3 is not settled: it says he asked back, and stays open. Nothing is ever recorded as his that he did not say [D2 L3982].', () => ({
      convo: aConvo, record: () => O.designPage(ans()),
    }));
  grow('design-question-page', 'The second way: a question’s options on the page', 'agreed [C L310], [C L580 queued] · ranked second by correction 4 [C L2230 63c9ab18]',
    'Every question can be settled by talking. Its options are also controls in the design: “or here” opens them, pick and confirm, and the line that will be recorded is shown first. Answering here tells the Director, as a reply would. It is the second way, so it is folded until asked for.', () => ({
      convo: aConvo, record: () => O.designPage(ans({ qOpen: 'Q3', qPicked: 0 })),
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
    'The draft is read as it is written, row by row, in the design’s pane: the head of the pane still says design, then the design, then this contract. A section not yet written is not drawn; the one being written says so, and the row being added is dashed. Accept is closed until it is proposed.', () => ({
      convo: { ...dConvo, here: 'tide-alerts' },
      record: () => O.contractPage(draft(), { design: { slug: D.SLUG, words: 'drafting 1 contract', contracts: dList() }, bar: { state: 'drafting' } }),
    }));
})();
