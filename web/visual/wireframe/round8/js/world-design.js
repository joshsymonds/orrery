// Round 8 wireframe: the synthetic world of the contract stage. It keeps round 6's cast (tidepool, the harbour office,
// its tide tables) and follows one piece of work the way PROCESS.md finds the owner working: a conversation that is
// already about the problem starts a design; its Director researches, asks in prose, proposes a split, runs the
// steelman, and proposes four contracts; he answers in a line or two of chat. Nothing here is real data.
//
// The design is tide-alerts, in tidepool. Its contracts are change-feed, office-alerts, pilot-push and alert-history.
// Each contract numbers its own rows (R1, F1, P1, A1), as his contracts do; a row of another contract is named with
// it: "office-alerts R3". The design's questions are Q1 to Q6; the steelman's findings are D1 to D6.
(() => {
  'use strict';
  const W = O.W;
  const D = {};
  W.D = D;

  D.SLUG = 'tide-alerts';
  D.TITLE = 'Why a pilot saw yesterday’s tide table';
  D.CONVO = `tidepool · ${D.TITLE}`;
  D.IDEA = 'The harbour office and the pilots on shift are told when a published tide table changes, and what changed, so nobody plans a berth from a stale table.';
  D.IDEA_FROM = 'written by the Director from this conversation, 13:02';

  // ---------- research ----------

  D.research = {
    hash: { name: 'publisher hash', q: 'How is a table published, and what identifies one?', state: 'returned', age: '13:06',
      answer: '`tables/publish.go` writes the table, then one content hash per table.',
      evidence: [{ at: 'tables/publish.go:41', text: 'hash := sha256.Sum256(body)' }, { at: 'tables/publish.go:58', text: 'store.Put(port, day, body, hash)' }, { at: 'tables/store_test.go:112', text: 'TestPutIsIdempotent: the same body twice leaves one row' }],
      notInspected: '`tools/legacy`, the importer that predates `publish.go`.', became: [{ id: 'P1', text: 'A published table has one content hash.', c: 'change-feed' }] },
    office: { name: 'office endpoint', q: 'Where does the harbour office receive data today?', state: 'returned', age: '13:08',
      answer: 'One HTTPS endpoint, named in `config/office.toml`. Nothing retries a send to it.',
      evidence: [{ at: 'config/office.toml:12', text: 'endpoint = "https://office.harbour.example/in"' }, { notFound: true, what: 'A retry or a timeout for that endpoint.', checked: "rg -n 'office' ./internal ./cmd" }],
      notInspected: 'The office’s own service: it is not in this repository.', became: [{ id: 'P1', text: 'The office’s endpoint answers within five seconds.', c: 'office-alerts' }, { id: 'A1', text: 'Retry a failed send three times.', c: 'office-alerts' }] },
    shift: { name: 'who is on shift', q: 'Which pilots are on shift, and where is that stored?', state: 'returned', age: '13:09',
      answer: 'NOT FOUND', answerMore: 'No rota is stored in this repository.',
      evidence: [{ notFound: true, what: 'A rota, or anything that says who is on shift.', checked: "rg -n 'rota|shift' . ; ls internal/" }],
      notInspected: 'The rota service the harbour app calls. It is another repository.', became: [{ id: 'P1', text: 'The rota service says who is on shift. Research found no rota in this repository.', c: 'pilot-push' }] },
    push: { name: 'pilot pushes', q: 'How do pilots’ phones get pushes today?', state: 'running', clock: '0:42', doing: 'Read push/send.go' },
    pushDone: { name: 'pilot pushes', q: 'How do pilots’ phones get pushes today?', state: 'returned', age: '13:12',
      answer: 'The harbour app’s own push sender, `push/send.go`, one call per device.', evidence: [{ at: 'push/send.go:12', text: 'func Send(ctx, device, title, body) error' }], notInspected: 'Whether a push reaches a phone that is asleep.', became: [{ id: 'P2', text: 'Pilots’ phones already receive pushes from the harbour app.', c: 'pilot-push' }] },
    stale: { name: 'stale report', q: 'Reproduce the report: a pilot saw yesterday’s table at 06:10.', state: 'blocked', age: '13:10', blockedShort: 'the reproduction writes fixtures, so it was not run',
      answer: 'Not reproduced.', blocked: 'The reproduction writes fixtures under `tables/testdata`, and research only reads. The command is below; the Director hands it to a test run in a scratch workspace.',
      repro: 'go test ./tables -run StaleAfterPublish', reproNote: 'not run', notInspected: 'Everything the reproduction would have shown.' },
    failed: { name: 'office volume', q: 'How many tables change on a normal day?', state: 'failed', age: '13:11', errorShort: 'the API refused the request',
      error: 'The step ended with no report: the API refused the request (529). Nothing was read. The Director has started it again.' },
  };
  D.researchAll = (o = {}) => [o.running ? D.research.push : D.research.pushDone, { ...D.research.stale }, D.research.shift, D.research.office, D.research.hash];

  // ---------- questions ----------

  // A question is asked in the conversation, in prose, and kept on the design. n: its number in the message that asked.
  D.Q = {
    Q1: { id: 'Q1', n: 1, asked: '13:04', q: 'What would you mind going wrong, and how badly?', short: 'What would you mind going wrong, and how badly?',
      more: 'My guesses: the same alert sent many times, serious; an alert that names the wrong port, severe; a change missed while the watcher was down, serious.',
      opts: [{ name: 'As guessed', desc: 'The three ratings stand.', rec: true, why: 'a pilot sent to the wrong berth cannot be taken back.' }] },
    Q2: { id: 'Q2', n: 2, asked: '13:04', q: 'Who should hear about a change?', short: 'Who should hear about a change?',
      opts: [{ name: 'The harbour office only', desc: 'One endpoint. Pilots keep asking the office.' }, { name: 'The office and the pilots on shift', desc: 'The office’s endpoint, and a push to each pilot on today’s rota.', rec: true, why: 'the pilots are the ones who plan a berth from the table.' }, { name: 'Everyone with the harbour app', desc: 'About four hundred phones for every change.' }] },
    Q3: { id: 'Q3', n: 3, asked: '13:04', contract: 'office-alerts', concerns: ['R1'], q: 'Alert on every change, or only on changes to the next two days’ tables?', short: 'Every change, or only the next two days?', age: '2h',
      opts: [{ name: 'The next two days only', desc: 'Later tables change often and nobody acts on them yet.', rec: true, why: 'the office plans two days out.' }, { name: 'Every change', desc: 'About forty alerts a day at today’s rate of change.' }] },
    Q4: { id: 'Q4', n: 4, asked: '13:04', q: 'How it splits: I expect three or four contracts. Unless you object, the research decides.', short: 'How many contracts?',
      opts: [{ name: 'Let the research decide', desc: 'Each part that depends only on the change record becomes its own contract.', rec: true, why: 'each can be read, accepted and built on its own.' }, { name: 'One contract', desc: 'About 84 lines at severe care.' }] },
    Q5: { id: 'Q5', n: 1, asked: '14:20', from: 'D4', contract: 'change-feed', concerns: ['R3'], q: 'A change was missed while the watcher was down. Send it late, or only report it?', short: 'A change missed while down: send it late, or report it?',
      opts: [{ name: 'Send it late, marked late', desc: 'The office and the pilots get it on start, with the time it should have gone.', rec: true, why: 'a late alert still stops a berth planned from the old table.' }, { name: 'Report it, send nothing', desc: 'The office sees a list of what was missed. Nobody is alerted about an old change.' }] },
    Q6: { id: 'Q6', n: 2, asked: '14:20', from: 'D5', contract: 'pilot-push', concerns: ['R1'], q: 'A pilot with a phone and a tablet gets the change twice. Send to both, or to the one used last?', short: 'Two devices: both, or the one used last?',
      opts: [{ name: 'Both devices', desc: 'As drafted. One push per device.', rec: true, why: 'a push missed on the phone in a locker is worse than one that arrives twice.' }, { name: 'The device used last', desc: 'What the steelman suggests. One push per pilot.' }] },
  };
  // answered gives a question as settled. by: 'you' | 'director'. how: 'accepted' (he pressed Accept, which takes the
  // recommendation), 'answer' (he typed in the question's own box), or 'reply' (a message in the main conversation).
  // where: the place he did it. words: what he typed, kept as he typed it. thread: what was said about this question.
  D.answered = (q, answer, by = 'you', extra = {}) => ({ ...q, answer, by, ...extra });
  const BACK = [
    { by: 'you', at: '13:21', where: 'the conversation', text: 'What does the office do with a change to next month’s table today?' },
    { by: 'director', at: '13:22', text: 'Nothing: today no change reaches the office at all. Their planner looks two days ahead, so a change to next month’s table would be read by nobody. That is why I recommend the next two days.' },
  ];
  D.SETTLED = {
    Q1: () => D.answered(D.Q.Q1, 'As guessed', 'you', { at: '13:19', how: 'accepted', where: 'the conversation' }),
    Q2: () => D.answered(D.Q.Q2, 'The office and the pilots on shift', 'you', { at: '13:20', how: 'answer', where: 'the design', words: 'Office and the pilots on shift.' }),
    Q3: () => D.answered(D.Q.Q3, 'The next two days only', 'you', { at: '15:06', how: 'answer', where: 'the design', words: 'Two days then.',
      thread: [...BACK, { by: 'you', at: '15:06', where: 'the design', text: 'Two days then.' }, { by: 'director', at: '15:07', text: 'Recorded: the next two days only. office-alerts R1 says so, as v2.' }] }),
    Q4: () => D.answered(D.Q.Q4, 'Let the research decide', 'you', { at: '13:21', how: 'answer', where: 'the conversation', words: 'However many.',
      thread: [{ by: 'you', at: '13:21', where: 'the conversation', text: 'However many.' }, { by: 'director', at: '13:22', text: 'Taken as: let the research decide. Say if you meant a number.' }] }),
    Q5: () => D.answered(D.Q.Q5, 'Send it late, marked late', 'you', { at: '14:34', how: 'accepted', where: 'the conversation' }),
    Q6: () => D.answered(D.Q.Q6, 'Both devices', 'you', { at: '14:36', how: 'answer', where: 'the conversation', words: 'Both, they asked for that.' }),
  };
  // Q3 after he asked about it in its own box: the Director answered in the thread, and it is still open.
  D.Q3_ASKED_BACK = { ...D.Q.Q3, thread: BACK };

  // ---------- approaches ----------

  D.approaches = { list: [
    { name: 'A sender on the change record', rec: true, shape: 'The publisher’s write records a change; a sender reads each change once and alerts.', cost: 'Two small packages. No new service.', wins: 'An alert follows its change by seconds, and a change missed while down can be replayed.', evidence: ['publisher hash', 'office endpoint'] },
    { name: 'Poll each table once a minute', shape: 'A timer compares every port’s table with the last one seen.', cost: 'A query per port per minute, forever.', loses: 'Alerts are up to a minute late before anything else goes wrong.', reconsider: 'The publisher cannot record a change.', evidence: ['publisher hash'] },
    { name: 'Alert from the publisher itself', shape: 'Publishing a table posts to the office in the same call.', cost: 'No new package.', loses: 'Publishing a table then fails whenever the office’s endpoint is down.', reconsider: 'Never.', evidence: ['office endpoint'] },
  ] };

  // ---------- the contracts ----------

  const CHECKS = (pkg, n) => ({ done: `\`go test ./${pkg}/...\`; then the full gate, \`just check\`.`, evidence: `The ${n} tests named under “how we’ll know”.`, steps: 'Read-only: schema check. Implementer: schema check, then head, ancestry, clean and owned files, then the gate `check`.' });
  const BASE = {
    feed: {
      key: 'feed', name: 'change-feed', title: 'A published tide table that changes is recorded as a change, with what changed.', care: 'serious', careBy: ['F2'], lines: 22, after: [],
      intent: 'When a published tide table changes, that change is kept as a record of its own, with what changed, so anything that tells people can start from it.',
      failures: [
        { id: 'F1', text: 'A change was recorded for a table that had not changed.', rating: 'limited', verb: 'prevent', response: 'compare the content hash before recording.' },
        { id: 'F2', text: 'A change was missed while the watcher was down.', rating: 'serious', verb: 'recover', response: 'replay from the last hash seen, on start.' },
      ],
      additions: [],
      reqs: [
        { id: 'R1', text: 'A table that changes is recorded as a change within a second.', test: 'TestChangeRecorded', cmd: 'go test ./changes -run ChangeRecorded', proves: 'The record follows the publisher’s write.' },
        { id: 'R2', text: 'An unchanged table records nothing.', test: 'TestNoChangeUnchanged', cmd: 'go test ./changes -run NoChangeUnchanged', proves: 'A republish with the same content is not a change.' },
        { id: 'R3', text: 'A change missed while the watcher was down is recorded when it starts.', test: 'TestReplayOnStart', cmd: 'go test ./changes -run ReplayOnStart', proves: 'Nothing is lost across a restart.' },
      ],
      premises: [{ id: 'P1', text: 'A published table has one content hash. Seen at `tables/publish.go:41`.', ifWrong: 'R2 needs another key.' }],
      exclusions: ['No change to how tables are published. Recording a change reads the publisher’s write and does not alter it.'],
      approach: 'The publisher’s write is followed by one change record for each table whose content hash differs from the last one seen.',
      alternatives: [{ alt: 'Poll each table once a minute.', whyNot: 'Up to a minute late, and a query per port per minute.', reconsider: 'The publisher cannot record a change.' }],
      steps: [{ step: 'Merge the epic’s candidate into main, so changes start being recorded.', target: '`origin/main`', undo: 'revert the merge' }],
      then: 'A real edit to a table leaves one change record.', checks: CHECKS('changes', 'three'),
    },
    office: {
      key: 'office', name: 'office-alerts', title: 'The harbour office hears within a minute when a published tide table changes.', care: 'severe', careBy: ['F2'], lines: 31, after: [{ name: 'change-feed', why: 'It sends what change-feed R1 records.' }],
      intent: 'The harbour office is told when a tide table changes after it was published, so nobody there plans a berth from a stale table.',
      failures: [
        { id: 'F1', text: 'The office received the same alert many times.', rating: 'serious', verb: 'reduce', response: 'one alert per table; repeats are dropped.' },
        { id: 'F2', text: 'An alert named the wrong port, and a pilot was sent to it.', rating: 'severe', verb: 'prevent', response: 'the port is read from the table, never from the request.' },
        { id: 'F3', text: 'An alert went out for a table the office had already withdrawn.', rating: 'limited', verb: 'accept', response: 'the office ignores it; a withdrawn table is rare.' },
      ],
      additions: [{ id: 'A1', where: 'R4', what: 'Retry a failed send three times.', why: 'The office’s endpoint dropped 2 of the last 100 test sends.', cost: 'One file. No new service.' }],
      reqs: [
        { id: 'R1', text: 'A changed table alerts the office within a minute.', test: 'TestAlertWithinMinute', cmd: 'go test ./alerts -run AlertWithinMinute', proves: 'The send follows the change record, not a timer.' },
        { id: 'R2', text: 'One table makes one alert.', test: 'TestOneAlertPerTable', cmd: 'go test ./alerts -run OneAlertPerTable', proves: 'A repeat of the same change sends nothing.' },
        { id: 'R3', text: 'The alert names the table’s own port.', test: 'TestPortFromTable', cmd: 'go test ./alerts -run PortFromTable', proves: 'The port in the alert is the one in the table.' },
        { id: 'R4', text: 'A failed send is retried three times.', test: 'TestRetryThrice', cmd: 'go test ./alerts -run RetryThrice', proves: 'One dropped send does not lose the alert.' },
      ],
      premises: [{ id: 'P1', text: 'The office’s endpoint answers within five seconds. Measured over 100 test sends.', ifWrong: 'Sends queue, and R1’s minute is at risk.' }],
      exclusions: ['No SMS or email. The office asked for its endpoint only.', 'No change to the office’s own service.'],
      approach: 'A sender reads each change record once and posts one alert per changed table to the office’s endpoint.',
      alternatives: [{ alt: 'Poll each table once a minute.', whyNot: 'Alerts up to a minute late, and a query per port per minute.', reconsider: 'The publisher cannot record a change.' }, { alt: 'Alert from the publisher itself.', whyNot: 'Ties publishing a table to the office’s endpoint being up.', reconsider: 'Never.' }],
      steps: [{ step: 'Merge the epic’s candidate into main, so the sender ships.', target: '`origin/main`', undo: 'revert the merge' }, { step: 'Turn alerts on for the harbour office, so they start receiving them.', target: 'the office’s endpoint', undo: 'none' }],
      then: 'One real change to a table alerts the office once, within a minute.',
      checks: { ...CHECKS('alerts', 'four'), gate: 'FLOOR · reviewer-ro · 900 s · must: no alert without a change record.' },
    },
    pilots: {
      key: 'pilots', name: 'pilot-push', title: 'Pilots on shift get the change on their phones.', care: 'severe', careBy: ['F1'], lines: 19, after: [{ name: 'change-feed', why: 'It sends what change-feed R1 records.' }],
      intent: 'The pilots who are on shift are told when a tide table changes, so none of them plans a berth from the old one.',
      failures: [
        { id: 'F1', text: 'A push named the wrong port, and a pilot was sent to it.', rating: 'severe', verb: 'prevent', response: 'the port is read from the table, never from the request.' },
        { id: 'F2', text: 'A pilot who was off shift was woken by a push.', rating: 'limited', verb: 'prevent', response: 'only pilots on today’s rota are sent to.' },
      ],
      additions: [],
      reqs: [
        { id: 'R1', text: 'A pilot on today’s rota gets the change as a push.', test: 'TestPushToOnShift', cmd: 'go test ./pilotpush -run PushToOnShift', proves: 'Each device of an on-shift pilot is sent to once.' },
        { id: 'R2', text: 'A pilot who is off shift gets nothing.', test: 'TestNoPushOffShift', cmd: 'go test ./pilotpush -run NoPushOffShift', proves: 'The rota decides who is sent to.' },
      ],
      premises: [
        { id: 'P1', text: 'The rota service says who is on shift. Research found no rota in this repository; the harbour app asks a service in another one.', ifWrong: 'pilot-push stops; the office’s alerts are untouched.', survives: false },
        { id: 'P2', text: 'Pilots’ phones already receive pushes from the harbour app. Seen at `push/send.go:12`.', ifWrong: 'A push sender is needed first.' },
      ],
      exclusions: ['No push to anyone who is not on today’s rota.'],
      approach: 'A second reader of the change record asks the rota service who is on shift and sends one push per device.',
      alternatives: [{ alt: 'Let the harbour app poll for changes.', whyNot: 'A phone that is asleep does not poll.', reconsider: 'Pushes are turned off for the app.' }],
      steps: [{ step: 'Merge the epic’s candidate into main, so the push reader ships.', target: '`origin/main`', undo: 'revert the merge' }, { step: 'Send the first real push to the pilots on shift.', target: 'pilots’ phones', undo: 'none' }],
      then: 'One real change reaches each on-shift pilot’s phone once.', checks: CHECKS('pilotpush', 'two'),
    },
    history: {
      key: 'history', name: 'alert-history', title: 'The office can look back at every alert that was sent.', care: 'limited', careBy: ['F1'], lines: 12, after: [{ name: 'office-alerts', why: 'It lists what office-alerts R1 sends.' }, { name: 'pilot-push', why: 'It lists what pilot-push R1 sends.' }],
      intent: 'A place where the office can see what was sent, to whom and when.',
      failures: [{ id: 'F1', text: 'The history showed an alert that was never sent.', rating: 'limited', verb: 'prevent', response: 'a row is written only after a send returns.' }],
      additions: [{ id: 'A1', where: 'R1, R2', what: 'A history of alerts: this whole contract.', why: 'The office asked “did you send it?” twice during the stale-table report.', cost: 'One table and one page.' }],
      reqs: [
        { id: 'R1', text: 'Every alert sent is listed with its time and who received it.', test: 'TestHistoryListsSends', cmd: 'go test ./history -run ListsSends', proves: 'A send and its row agree.' },
        { id: 'R2', text: 'An alert that failed to send is listed as failed.', test: 'TestHistoryListsFailures', cmd: 'go test ./history -run ListsFailures', proves: 'A failure is not shown as sent.' },
      ],
      premises: [], exclusions: ['No editing or deleting a history row.'],
      approach: 'Each sender writes one row after its send returns; one page lists them newest first.', alternatives: [],
      steps: [{ step: 'Merge the epic’s candidate into main, so the history page ships.', target: '`origin/main`', undo: 'revert the merge' }],
      then: 'The page lists the last real alert.', checks: CHECKS('history', 'two'),
    },
  };
  D.BASE = BASE;
  const ROWS = ['failures', 'additions', 'reqs', 'premises', 'steps'];
  // contract gives a fresh copy of one contract: over replaces its fields, marks adds fields to rows by id.
  D.contract = (key, over = {}, marks = {}) => {
    const c = { ...JSON.parse(JSON.stringify(BASE[key])), ...over };
    ROWS.forEach((k) => { c[k] = (c[k] || []).map((r) => (r.id && marks[r.id] ? { ...r, ...marks[r.id] } : r)); });
    return c;
  };
  // list gives the design's contracts as the rows of its overview, each in the state a scenario names. A start-after
  // says whether it is met (the predecessor released) or broken (it was set aside or ended short).
  D.KEYS = ['feed', 'office', 'pilots', 'history'];
  D.list = (states) => {
    const list = D.KEYS.filter((k) => states[k]).map((k) => {
      const b = BASE[k];
      return { name: b.name, title: b.title, care: b.care, lines: b.lines, reqCount: b.reqs.length, after: JSON.parse(JSON.stringify(b.after)), go: 'contract-proposed', ...states[k] };
    });
    list.forEach((c) => c.after.forEach((a) => {
      const pred = list.find((x) => x.name === a.name);
      if (!pred) return;
      if (pred.state === 'released') a.met = true;
      if (['aside', 'gaps', 'stopped'].includes(pred.state)) a.broken = true;
    }));
    return list;
  };
  // band gives the band at a contract's top: the design, and its contracts as chips.
  D.band = (states, words, blocker) => ({ slug: D.SLUG, words, blocker, go: 'design-overview', contracts: D.list(states) });

  // Versions of office-alerts, newest first.
  D.versions = {
    v1: { n: 1, at: '15:03', by: 'the Director', what: '<span class="ink-2">First proposed, after the steelman’s closure: three ways it could go wrong, one row you did not ask for, four requirements, one decision.</span>', read: 'closure' },
    v2: { n: 2, at: '15:07', by: 'the Director', what: `${O.idc('Q3')} settled by you: the next two days only. ${O.idc('R1')} now says so.`, read: '' },
  };

  // ---------- the steelman ----------

  D.findings = () => [
    { id: 'D1', impact: 'A table republished with the same content gets a new publish time, and the draft compares publish times: every republish would be a change.', evidence: 'tables/publish.go:58 · store.Put writes published_at on every call', change: 'change-feed R2 compares the content hash, not the publish time.', affects: [{ c: 'change-feed', rows: ['R2', 'F1'] }] },
    { id: 'D2', impact: '“One alert per table” holds inside each contract but not across them: the office’s alert and the pilots’ push are two alerts for one change, which is what was asked for, and the rows should say so.', evidence: 'office-alerts F1 and R2; pilot-push R1', change: 'office-alerts F1 and R2 say one alert per table and channel.', affects: [{ c: 'office-alerts', rows: ['F1', 'R2'] }, { c: 'pilot-push', rows: ['R1'] }] },
    { id: 'D3', impact: 'A wrong port is rated severe in both sending contracts, but only pilot-push tests where the port comes from. On the office’s path the port could still be read from the request.', evidence: 'office-alerts R3 names TestPortFromTable in ./pilotpush', change: 'office-alerts R3’s test runs on the office’s path, in `./alerts`.', affects: [{ c: 'office-alerts', rows: ['R3', 'F2'] }] },
    { id: 'D4', impact: 'change-feed R3 says a change missed while down is recorded on start, and nothing says whether it is then sent. A day-old alert could wake every pilot.', evidence: 'change-feed R3; office-alerts R1; pilot-push R1', change: 'A choice: send it late and marked late, or report it and send nothing.', affects: [{ c: 'change-feed', rows: ['R3'] }, { c: 'office-alerts', rows: ['R1'] }, { c: 'pilot-push', rows: ['R1'] }], question: 'Q5' },
    { id: 'D5', impact: 'pilot-push sends to every device a pilot has. A pilot with a phone and a tablet gets the same change twice, which office-alerts F1 calls a repeat for the office.', evidence: 'pilot-push R1; push/send.go:12 takes one device per call', change: 'pilot-push R1 sends to the device the pilot used last, and no other.', affects: [{ c: 'pilot-push', rows: ['R1'] }], question: 'Q6' },
    { id: 'D6', impact: 'The history grows without end: nothing drops an old row. At forty alerts a day that is small for years, so this is a note more than a fault.', evidence: 'alert-history R1; no row names a retention', change: 'A row under “Things you did not ask for” that drops history older than a year.', affects: [{ c: 'alert-history', rows: ['R1'] }] },
  ];
  // disposed gives the findings with dispositions set by id. d: { D1: { disp, by, reason, at, revised, ... } }
  D.disposed = (d) => D.findings().map((f) => ({ ...f, ...(d[f.id] || {}) }));
  // What the Director did by itself when discovery returned: it adopted what only needed the text changed, and
  // deferred the note. D4 and D5 are choices, so they wait for him.
  D.DIRECTOR_ONLY = {
    D1: { disp: 'adopted', by: 'director', at: '14:20', reason: 'The evidence is a line of code and the change is one row.', revised: 'change-feed R2 and F1 changed.' },
    D2: { disp: 'adopted', by: 'director', at: '14:20', reason: 'It is what you asked for, said plainly.', revised: 'office-alerts F1 and R2 changed; pilot-push R1 changed.' },
    D3: { disp: 'adopted', by: 'director', at: '14:20', reason: 'A wrong port is the severe row.', revised: 'office-alerts R3 changed.' },
    D6: { disp: 'deferred', by: 'director', at: '14:20', reason: 'the history holds a year of rows. It adds a row nobody asked for, so it waits.' },
  };
  D.DISPOSED = {
    ...D.DIRECTOR_ONLY,
    D4: { disp: 'adopted', by: 'you', at: '14:34', reason: 'From your answer to **Q5**: you accepted the recommendation, send it late.', revised: 'change-feed R3 changed; office-alerts R1 changed.' },
    D5: { disp: 'rejected', by: 'you', at: '14:36', reason: 'From your answer to **Q6**: “Both, they asked for that.”' },
  };
  D.READ1 = 'the four drafts: change-feed, office-alerts, pilot-push and alert-history';
  D.READ2 = 'the four drafts as revised, and the ledger';
  D.discovery = (over = {}) => ({
    state: 'used', verdict: 'NEEDS_DECISION', at: '14:20', read: D.READ1,
    case: ['Every alert starts from one record of one change, so the office and the pilots can never be told different things about the same table, and a change missed while the watcher was down is still there to be sent. The publisher is not touched, so publishing a table cannot fail because the office is down.'],
    alternative: ['Polling each table once a minute needs no change record at all. It wins if the publisher’s write cannot be followed reliably, or if tables come from more than one publisher. Neither is so today: `tables/publish.go` is the only writer.'],
    coverage: 'Read `tables/`, `config/office.toml` and `push/send.go` at 4f1c2aa, and the four drafts.', notInspected: 'The rota service and the office’s own service; neither is in this repository.',
    ...over,
  });
  D.closure = (over = {}) => ({
    state: 'used', verdict: 'READY', at: '15:02', read: D.READ2,
    delta: 'D1 to D4 adopted: change-feed `R2` compares the content hash; office-alerts `F1` and `R2` and pilot-push `R1` say per channel; office-alerts `R3` is tested on the office’s path; a missed change is sent late, marked late.',
    coverage: 'Read the four drafts as revised, and the ledger as frozen at 14:50.', ...over,
  });
  D.BUDGET = {
    none: { discovery: { state: 'left' }, closure: { state: 'left' } },
    running: { discovery: { state: 'running', clock: '3:12' }, closure: { state: 'left' } },
    discovered: (v = 'NEEDS_DECISION') => ({ discovery: { state: 'used', at: '14:20', verdict: v }, closure: { state: 'left' } }),
    closing: { discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'running', clock: '2:07' } },
    closed: (v = 'READY') => ({ discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'used', at: '15:02', verdict: v } }),
    skipped: { discovery: { state: 'used', at: '14:20', verdict: 'REVISE' }, closure: { state: 'unused', why: 'not used: nothing was left open' } },
  };

  // ---------- the log ----------

  D.LOG = {
    start: { at: '13:02', by: 'director', text: 'Started the design, from what you said at 13:01 and 13:02.' },
    q124: [
      { at: '13:19', by: 'you', text: 'Settled **Q1**: as guessed. You accepted the recommendation.' },
      { at: '13:20', by: 'you', text: 'Settled **Q2**: the office and the pilots on shift.', reason: 'Office and the pilots on shift.' },
      { at: '13:21', by: 'you', text: 'Settled **Q4**: let the research decide.', reason: 'However many.' },
    ],
    approach: { at: '13:31', by: 'you', text: 'Chose the approach: a sender on the change record.', reason: 'Yes, the sender.' },
    split: { at: '13:57', by: 'director', text: 'Split the draft into four contracts.', reason: 'One contract ran to 84 lines; three parts depend only on the change record. You said “however many”.' },
    discovery: { at: '14:20', by: 'orrery', text: 'The steelman’s discovery returned: needs your decision · 6 findings.' },
    d1236: { at: '14:20', by: 'director', text: 'Adopted **D1**, **D2** and **D3**; deferred **D6**.', reason: 'Each needs only the text changed, or adds a row nobody asked for.' },
    q56: [
      { at: '14:34', by: 'you', text: 'Settled **Q5**: send it late, marked late; so **D4** is adopted. You accepted the recommendation.' },
      { at: '14:36', by: 'you', text: 'Settled **Q6**: both devices; so **D5** is rejected.', reason: 'Both, they asked for that.' },
    ],
    closure: { at: '15:02', by: 'orrery', text: 'The steelman’s closure returned: ready.' },
    proposed: { at: '15:03', by: 'director', text: 'Proposed change-feed, office-alerts, pilot-push and alert-history, v1 each.' },
    acceptFeed: { at: '15:04', by: 'you', text: 'Accepted change-feed v1, in the app. Its epic started.' },
  };
  D.log = (...keys) => keys.flatMap((k) => D.LOG[k]).reverse();

  // ---------- the conversation ----------

  const step = (at, name, summary, time, go) => ({ k: 'stepend', at, agent: `research · ${name}`, end: 'returned', summary, stats: { time }, go });
  const ASKS_13 = ['Three read-only scouts are out against main: how a table is published, where the office receives data, and who is on shift. While they run, four questions.',
    'Each has its own box, here and in the design. Answer in it, ask me about it there, or press Accept to take my recommendation.'];
  const answeredLine = (id, text, more, go) => ({ k: 'design', v: 'recorded', label: 'Answered', text, more, slug: id, go: go || 'design-questions-answered' });
  D.TALK = {
    before: [
      { k: 'you', at: '12:48', text: ['Why did a pilot see yesterday’s table at 06:10?'] },
      { k: 'tools', list: [{ name: 'Read', arg: 'tables/publish.go' }, { name: 'Grep', arg: 'published_at', note: '6 matches' }] },
      { k: 'reply', at: '12:51', md: ['The table was republished at 05:52 and nothing tells anyone. The app shows whatever it last fetched, and the pilot’s phone had fetched at 05:40.'] },
      { k: 'you', at: '13:01', text: ['So the office and the pilots both need telling when a published table changes, and what changed.'] },
      { k: 'reply', at: '13:01', md: ['Yes. That is more than a fix: there are two audiences, a send that cannot be taken back, and a question of what happens to a change missed while something was down. I would brainstorm it into contracts.'] },
    ],
    start: [
      { k: 'you', at: '13:02', text: ['Agreed, let’s brainstorm this.'] },
      { k: 'tools', list: [{ name: 'design_start', arg: 'tide-alerts' }] },
      { k: 'design', v: 'started', text: 'Started a design from this conversation.', slug: D.SLUG, go: 'design-first-moment' },
    ],
    asks: [
      { k: 'tools', list: [{ name: 'design_research', arg: 'How is a table published, and what identifies one?' }, { name: 'design_research', arg: 'Where does the harbour office receive data today?' }, { name: 'design_research', arg: 'Which pilots are on shift, and where is that stored?' }, { name: 'design_ask', arg: 'Q1 to Q4' }] },
      { k: 'reply', at: '13:04', md: ASKS_13 },
      { k: 'questions', ids: ['Q1', 'Q2', 'Q3', 'Q4'], designGo: 'design-questions' },
    ],
    research: [
      step('13:06', 'publisher hash', '`tables/publish.go` writes the table, then one content hash per table.', '3m 12s', 'research-report'),
      step('13:08', 'office endpoint', 'One HTTPS endpoint, in `config/office.toml`. NOT FOUND: any retry for it.', '4m 40s', 'research-report'),
      step('13:09', 'who is on shift', 'NOT FOUND: no rota is stored in this repository.', '5m 02s', 'research-not-found'),
      { k: 'reply', at: '13:10', md: ['All three scouts are back.', { ul: ['**The publisher:** `tables/publish.go:41` writes one content hash per table, so a change is a hash that differs.', '**The office:** one endpoint, `config/office.toml:12`. Nothing retries a send to it.', '**Who is on shift:** not found. No rota is stored here; the harbour app asks a service in another repository. I’ll carry that as an assumption and say so in its row.'] }, 'The four questions are still open.'] },
    ],
    answered: [
      answeredLine('Q1', 'Q1 settled: as guessed.', 'you accepted the recommendation'),
      answeredLine('Q2', 'Q2 settled: the office and the pilots on shift.', 'from your answer in the design'),
      answeredLine('Q4', 'Q4 settled: let the research decide.', 'from your answer: “However many.”'),
      { k: 'design', v: 'asked', label: 'Question', text: 'Q3 is still open: the Director answered what you asked, in its thread.', slug: 'Q3', go: 'design-questions-answered' },
      { k: 'reply', at: '13:22', md: ['Three are settled: the ratings stand, with the wrong port severe; the office and the pilots on shift hear; the research decides the split. Q3 stays open, and I answered what you asked in its thread.'] },
    ],
    approach: [
      { k: 'reply', at: '13:28', md: ['Three ways to do it.', { ul: ['**A. A sender on the change record (recommended).** The publisher’s write records a change; a sender reads each change once. An alert follows its change by seconds, and a missed change can be replayed.', '**B. Poll each table once a minute.** Loses: up to a minute late, and a query per port per minute.', '**C. Alert from the publisher itself.** Loses: publishing then fails whenever the office is down.'] }, 'A, unless you say otherwise.'] },
      { k: 'you', at: '13:31', text: ['Yes, the sender.'] },
      { k: 'design', v: 'recorded', label: 'Recorded', text: 'The approach is yours: a sender on the change record.', slug: D.SLUG, go: 'design-approach-chosen' },
    ],
    draft: [
      { k: 'reply', at: '13:33', md: ['Drafting. What could go wrong is written; what will be true when done is next.'] },
      { k: 'tools', list: [{ name: 'contract_row', arg: 'F2 An alert named the wrong port, and a pilot was sent to it. · severe' }, { name: 'contract_row', arg: 'R1 A changed table alerts the office within a minute.' }, { name: 'contract_row', arg: 'R2 One table makes one alert.', status: 'running', clock: '0:04' }] },
    ],
    split: [
      { k: 'reply', at: '13:57', md: ['Written as one contract this is 84 lines at severe care, so it is four contracts that together keep the whole of it:', { table: { head: ['contract', 'what it holds', 'starts'], rows: [['**change-feed**', 'a change is recorded, with what changed', 'first'], ['**office-alerts**', 'the office hears within a minute', 'after change-feed'], ['**pilot-push**', 'pilots on shift get a push', 'after change-feed'], ['**alert-history**', 'the office can look back; nobody asked for this, so the whole contract is listed as an addition', 'after both senders']] } }, 'The steelman reads all four as one design next. I’ll bring you only what needs your call.'] },
      { k: 'design', v: 'started', label: 'Design', text: 'Split into four contracts.', more: 'change-feed · office-alerts · pilot-push · alert-history', slug: D.SLUG, go: 'design-split' },
    ],
    steelman: [
      { k: 'tools', list: [{ name: 'design_steelman', arg: 'discovery · the four drafts' }] },
      { k: 'design', v: 'steelman', attention: true, label: 'Steelman', text: 'Discovery returned: needs your decision.', more: '6 findings · 2 are choices', slug: D.SLUG, go: 'steelman-returned' },
      { k: 'reply', at: '14:20', md: ['The steelman is back with six findings. I’m adopting three from the code, since each only needs the text changed (D1 to D3), and deferring one that would add a row nobody asked for (D6).', 'Two are choices. Each is a question with its own box, here and in the design, with my recommendation marked.'] },
      { k: 'questions', ids: ['Q5', 'Q6'], designGo: 'steelman-returned' },
    ],
    decided: [
      answeredLine('Q5', 'Q5 settled: send it late, marked late. D4 is adopted.', 'you accepted the recommendation', 'steelman-decided'),
      answeredLine('Q6', 'Q6 settled: both devices. D5 is rejected.', 'from your answer: “Both, they asked for that.”', 'steelman-decided'),
      { k: 'tools', list: [{ name: 'design_finding', arg: 'D4 adopted · from Q5' }, { name: 'design_finding', arg: 'D5 rejected · from Q6' }] },
      { k: 'reply', at: '14:41', md: ['Both are in. The drafts are revised, and the one closure pass is checking the revisions against the ledger.'] },
    ],
    closure: [
      { k: 'tools', list: [{ name: 'design_steelman', arg: 'closure · the revised drafts and the ledger' }] },
      { k: 'design', v: 'steelman', label: 'Steelman', text: 'Closure returned: ready.', more: 'every adopted finding is satisfied', slug: D.SLUG, go: 'closure-ready' },
    ],
    proposed: [
      { k: 'tools', list: [{ name: 'contract_propose', arg: 'change-feed · office-alerts · pilot-push · alert-history' }] },
      { k: 'design', v: 'proposed', text: 'Proposed four contracts, v1 each.', more: 'change-feed · office-alerts · pilot-push · alert-history', slug: D.SLUG, go: 'design-overview' },
      { k: 'reply', at: '15:03', md: ['Closure is ready, and all four contracts are proposed.', { ul: ['**change-feed** (care: serious), 3 requirements: a changed table is recorded within a second; an unchanged one records nothing; a change missed while down is recorded on start and sent late.', '**office-alerts** (care: severe), 4 requirements: the office hears within a minute; one alert per table and channel; the alert names the table’s own port; a failed send is retried three times. **Its last step cannot be undone:** alerts are turned on for the harbour office.', '**pilot-push** (care: severe), 2 requirements: a pilot on today’s rota gets a push on every device; one off shift gets nothing. It rests on the rota service, which research could not see. **Its last step cannot be undone:** the first real push.', '**alert-history** (care: limited), 2 requirements. Nobody asked for it; it is one row to keep or strike.'] }, 'Still yours: Q3 on office-alerts (every change, or the next two days), which has its box on the contract; the retry row on office-alerts; and the history. Accept each in Orrery, or tell me to accept them here.'] },
    ],
    accepted: [
      { k: 'design', v: 'accepted', text: 'You accepted change-feed v1, in the app.', more: 'its epic started', slug: 'change-feed', go: 'contract-accepted' },
      { k: 'epicevent', v: 'created', text: 'Created the epic from the accepted contract.', slug: 'change-feed', rim: { reqs: ['', '', ''] }, go: 'design-epics-waiting' },
    ],
    q3: [
      answeredLine('Q3', 'Q3 settled: the next two days only.', 'from your answer in the design: “Two days then.”', 'contract-decision-answered'),
      { k: 'tools', list: [{ name: 'contract_revise', arg: 'office-alerts v2 · R1' }] },
      { k: 'design', v: 'recorded', label: 'Recorded', text: 'office-alerts is now v2: R1 says the next two days.', slug: 'office-alerts', go: 'contract-decision-answered' },
    ],
    kept: [
      { k: 'you', at: '15:09', text: ['Keep the retry. And keep the history, they asked twice.'] },
      { k: 'tools', list: [{ name: 'contract_keep', arg: 'office-alerts A1 · kept · “Keep the retry.”' }, { name: 'contract_keep', arg: 'alert-history A1 · kept · “And keep the history, they asked twice.”' }] },
      { k: 'design', v: 'recorded', label: 'Recorded', text: 'Both added rows kept, from your reply.', more: 'office-alerts A1 · alert-history A1', slug: D.SLUG, go: 'contract-addition-kept' },
    ],
    acceptChat: [
      { k: 'you', at: '15:12', text: ['Accept office-alerts and pilot-push.'] },
      { k: 'tools', list: [{ name: 'contract_accept', arg: 'office-alerts v2 · for you · “Accept office-alerts and pilot-push.”' }, { name: 'contract_accept', arg: 'pilot-push v1 · for you · “Accept office-alerts and pilot-push.”' }] },
      { k: 'design', v: 'accepted', text: 'Accepted office-alerts v2 and pilot-push v1, from your reply.', more: 'their epics wait for change-feed', slug: D.SLUG, go: 'contract-accept-chat' },
      { k: 'reply', at: '15:12', md: ['Both are accepted, as you said. Their epics exist and wait for change-feed to release. alert-history is the one still open.'] },
    ],
    allAccepted: [
      { k: 'design', v: 'accepted', text: 'You accepted alert-history v1, in the app.', more: 'its epic waits for office-alerts and pilot-push', slug: 'alert-history', go: 'design-epics-waiting' },
    ],
    released: [
      { k: 'epicevent', v: 'release', text: 'Released v0.47.0. office-alerts and pilot-push have started.', slug: 'change-feed', rim: { reqs: ['proven', 'proven', 'proven'], centre: 'done' }, go: 'design-epics-running' },
      { k: 'reply', at: '15:58', md: ['change-feed released as v0.47.0, all three requirements proven. office-alerts and pilot-push started by themselves; alert-history starts when both have released.'] },
    ],
  };
  const ORDER = ['before', 'start', 'asks', 'research', 'answered', 'approach', 'draft', 'split', 'steelman', 'decided', 'closure', 'proposed', 'accepted', 'q3', 'kept', 'acceptChat', 'allAccepted', 'released'];
  // qNow gives every question as it stands at a moment of the conversation: the same data its thread is drawn from in
  // the conversation and in the design.
  D.qNow = (upTo) => {
    const at = ORDER.indexOf(upTo);
    const from = (part) => at >= ORDER.indexOf(part);
    const S = D.SETTLED;
    return {
      Q1: from('answered') ? S.Q1() : D.Q.Q1, Q2: from('answered') ? S.Q2() : D.Q.Q2, Q4: from('answered') ? S.Q4() : D.Q.Q4,
      Q3: from('q3') ? S.Q3() : from('answered') ? D.Q3_ASKED_BACK : D.Q.Q3,
      Q5: from('decided') ? S.Q5() : D.Q.Q5, Q6: from('decided') ? S.Q6() : D.Q.Q6,
    };
  };
  // qblock gives the block of question threads the Director's message is followed by, in the states given.
  D.qblock = (ids, qs, designGo) => ({ k: 'questions', list: ids.map((id) => qs[id]), designGo });
  // talk gives the conversation up to and including a part, as its newest items. A block of questions is drawn as its
  // questions stand at that moment; over replaces any of them by id.
  D.talk = (upTo, tail = 9, over = {}) => {
    const qs = { ...D.qNow(upTo), ...over };
    return ORDER.slice(0, ORDER.indexOf(upTo) + 1).flatMap((k) => D.TALK[k]).slice(-tail).map((it) => (it.k === 'questions' && it.ids ? D.qblock(it.ids, qs, it.designGo) : it));
  };

  D.DOCK = {
    working: (tool, what, clock) => ({ state: 'working', tool, what, clock, name: 'tidepool' }),
    waiting: { state: 'waiting', name: 'tidepool', placeholder: 'Each question has its own box. Say anything else here' },
    done: (when = '15:03') => ({ state: 'done', what: `· ${when}`, name: 'tidepool', placeholder: 'Ask for a change, or ask why' }),
  };

  // ---------- what the conversation works on, and what runs under it ----------

  // The steps of the design that run by themselves, as the lines above the composer say them.
  D.STEPS = {
    scouts: [{ key: 'scout-publish', who: 'scout', what: 'how a table is published', doing: 'Read tables/publish.go', clock: '1:40' }, { key: 'scout-office', who: 'scout', what: 'where the office receives data', doing: 'Grep office', clock: '1:40' }, { key: 'scout-shift', who: 'scout', what: 'who is on shift', doing: 'Grep rota', clock: '1:39' }],
    scout: [{ key: 'scout-push', who: 'scout', what: 'how pilots’ phones get pushes', doing: 'Read push/send.go', clock: '0:42' }],
    discovery: [{ key: 'steelman', who: 'steelman', what: 'discovery · reading the four drafts as one design', clock: '3:12' }],
    closure: [{ key: 'steelman', who: 'steelman', what: 'closure · checking the revisions against the ledger', clock: '2:07' }],
  };
  // work gives what the conversation works on, for the subject in its head, and what runs under it, for the lines above
  // its composer. grid: a dot per contract. asks: what the design needs from you. live: a step of the design is
  // running; steps says which, and is taken from the state's words when it is not given.
  D.work = (o = {}) => {
    const st = o.state || '';
    const steps = o.steps || (!o.live ? [] : /discovery/.test(st) ? D.STEPS.discovery : /closure/.test(st) ? D.STEPS.closure : /research/.test(st) ? D.STEPS.scout : []);
    return {
      goal: o.goal,
      designs: [{ slug: D.SLUG, cap: 'tide', grid: o.grid || [], asks: o.asks || [], live: o.live, state: o.state || 'being worked', go: o.go || 'design-overview' }],
      epics: (o.epics || []).map((e) => ({ of: D.SLUG, ...e })), agents: o.agents || [], background: o.background || [], steps,
    };
  };
  const RIM = (reqs, centre) => ({ reqs, centre });
  D.EPICS = {
    feedBuilding: { slug: 'change-feed', state: 'building · 1 of 3 proven', rim: RIM(['proven', 'flight', '']), go: 'design-epics-waiting' },
    feedReleased: { slug: 'change-feed', state: 'released v0.47.0 · 3 of 3 proven', rim: RIM(['proven', 'proven', 'proven'], 'done'), go: 'design-epics-running' },
    officeWaiting: { slug: 'office-alerts', state: 'waits for change-feed to release', rim: RIM(['', '', '', '']), go: 'design-epics-waiting' },
    officeBuilding: { slug: 'office-alerts', state: 'building · 1 of 4 proven', rim: RIM(['proven', 'flight', 'flight', '']), go: 'epic-from-design' },
    pilotsWaiting: { slug: 'pilot-push', state: 'waits for change-feed to release', rim: RIM(['', '']), go: 'design-epics-waiting' },
    pilotsBuilding: { slug: 'pilot-push', state: 'building · 0 of 2 proven', rim: RIM(['flight', '']), go: 'design-epics-running' },
    historyWaiting: { slug: 'alert-history', state: 'waits for office-alerts and pilot-push', rim: RIM(['', '']), go: 'design-epics-running' },
    feedWaitingFirst: { slug: 'change-feed', state: 'building · 0 of 3 proven', rim: RIM(['flight', '', '']), go: 'design-epics-waiting' },
    pilotsGaps: { slug: 'pilot-push', state: 'ended with gaps · 1 of 2 proven', rim: RIM(['failed', 'proven']), go: 'design-epic-gaps' },
    officeReleased: { slug: 'office-alerts', state: 'released v0.48.0 · 4 of 4 proven', rim: RIM(['proven', 'proven', 'proven', 'proven'], 'done'), go: 'design-epics-released' },
    pilotsReleased: { slug: 'pilot-push', state: 'released v0.48.1 · 2 of 2 proven', rim: RIM(['proven', 'proven'], 'done'), go: 'design-epics-released' },
    historyReleased: { slug: 'alert-history', state: 'released v0.49.0 · 2 of 2 proven', rim: RIM(['proven', 'proven'], 'done'), go: 'design-epics-released' },
    historyBlocked: { slug: 'alert-history', state: 'cannot start: pilot-push ended with gaps', rim: RIM(['', '']), go: 'design-epic-gaps' },
  };
  D.AGENTS = [{ desc: 'Read how the harbour app registers a device', agent: 'haiku-high-ro', activity: 'Read push/register.go', clock: '0:31' }, { desc: 'Count tables changed per day last month', agent: 'haiku-high-ro', activity: 'Bash sqlite3 tables.db', clock: '1:02' }];
  D.SHELLS = [{ desc: 'just dev: the tide tables server on :8088', activity: 'shell', clock: '41:10' }];

  // ---------- the inbox and the project ----------

  // row gives the conversation's row in the inbox, with the design hanging under it and the design's contracts, or
  // their epics, under that. o: { state, l2, l2kind, design: { words, blocker, count, waits, kids, fold, live } }
  D.ROW_ID = 'subject-design';
  D.row = (o = {}) => ({
    id: D.ROW_ID, state: o.state || 'waiting', title: D.TITLE, age: o.age || '6m', l2kind: o.l2kind === undefined ? 'asks' : o.l2kind, l2: o.l2 || 'Four contracts are proposed. Accept each in Orrery, or tell me to accept them here.', unseen: o.unseen,
    epics: [{ design: true, id: 'design-overview', slug: D.SLUG, count: o.count || '4 contracts', words: 'design · proposed 6m ago', blocker: 'each contract has something for you', waits: 4, go: 'design-overview',
      kids: [
        { id: 'contract-ready', slug: 'change-feed', contract: true, count: 'v1', words: 'contract · proposed · serious care', blocker: 'Nothing left: accept it here, or say so', go: 'contract-ready' },
        { id: 'contract-proposed', slug: 'office-alerts', contract: true, count: 'v1', words: 'contract · proposed · severe care', blocker: '1 decision · 1 added row · a step that cannot be undone', go: 'contract-proposed' },
        { id: 'contract-irreversible', slug: 'pilot-push', contract: true, count: 'v1', words: 'contract · proposed · severe care', blocker: 'A step that cannot be undone: the first real push', go: 'contract-irreversible' },
        { id: 'contract-addition-whole', slug: 'alert-history', contract: true, count: 'v1', words: 'contract · proposed · limited care', blocker: 'Nobody asked for it: keep or strike', go: 'contract-addition-whole' },
      ], ...(o.design || {}) }],
  });
  // The inbox's directories, with this conversation in tidepool where round 6's contract conversation was.
  const baseDirs = W.dirs;
  W.attn = { waiting: 9, fresh: 2 };
  W.dirs = (o = {}) => baseDirs(o).map((d) => (d.name !== 'tidepool' ? d : { ...d, rows: d.rows.map((r) => (r.id === 'convo-contract' ? D.row(o.designRow || {}) : r)) }));
  const baseWaiting = W.waitingDirs;
  W.waitingDirs = (o = {}) => baseWaiting().map((d) => (d.name !== 'tidepool' ? d : { ...d, rows: d.rows.map((r) => (r.id === 'convo-contract' ? D.row(o.designRow || {}) : r)) }));
})();
