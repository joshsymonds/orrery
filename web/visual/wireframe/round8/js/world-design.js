// Round 8 wireframe: the synthetic world of the contract stage. It keeps round 6's cast (tidepool, the harbour office,
// its tide tables) and follows one idea from a sentence in a conversation to four accepted contracts and their epics.
// Nothing here is real data.
//
// The design is tide-alerts, in tidepool. Its rows keep one id for life across the whole design: R1 to R11, F1 to F7,
// P1 to P4, A1 and A2, Q1 to Q5, and the steelman's findings D1 to D6. Its contracts are change-feed, office-alerts,
// pilot-push and alert-history.
(() => {
  'use strict';
  const W = O.W;
  const D = {};
  W.D = D;

  D.SLUG = 'tide-alerts';
  D.TITLE = 'Tide alerts for the office and the pilots';
  D.CONVO = `tidepool · ${D.TITLE}`;
  D.IDEA = 'Pilots keep planning berths from stale tide tables. I want the harbour office and the pilots told when a published table changes, and the alert should say what changed.';

  // ---------- research ----------

  D.research = {
    hash: { name: 'publisher hash', q: 'How is a table published, and what identifies one?', state: 'returned', age: '13:06',
      answer: '`tables/publish.go` writes the table, then one content hash per table.',
      evidence: [{ at: 'tables/publish.go:41', text: 'hash := sha256.Sum256(body)' }, { at: 'tables/publish.go:58', text: 'store.Put(port, day, body, hash)' }, { at: 'tables/store_test.go:112', text: 'TestPutIsIdempotent: the same body twice leaves one row' }],
      notInspected: '`tools/legacy`, the importer that predates `publish.go`.', became: [{ id: 'P1', text: 'A published table has one content hash.', c: 'change-feed' }] },
    office: { name: 'office endpoint', q: 'Where does the harbour office receive data today?', state: 'returned', age: '13:08',
      answer: 'One HTTPS endpoint, named in `config/office.toml`. Nothing retries a send to it.',
      evidence: [{ at: 'config/office.toml:12', text: 'endpoint = "https://office.harbour.example/in"' }, { notFound: true, what: 'A retry or a timeout for that endpoint.', checked: "rg -n 'office' ./internal ./cmd" }],
      notInspected: 'The office’s own service: it is not in this repository.', became: [{ id: 'P2', text: 'The office’s endpoint answers within five seconds.', c: 'office-alerts' }, { id: 'A1', text: 'Retry a failed send three times.', c: 'office-alerts' }] },
    shift: { name: 'who is on shift', q: 'Which pilots are on shift, and where is that stored?', state: 'returned', age: '13:09',
      answer: 'NOT FOUND', answerMore: 'No rota is stored in this repository.',
      evidence: [{ notFound: true, what: 'A rota, or anything that says who is on shift.', checked: "rg -n 'rota|shift' . ; ls internal/" }],
      notInspected: 'The rota service the harbour app calls. It is another repository.', became: [{ id: 'P3', text: 'The rota service says who is on shift.', c: 'pilot-push' }] },
    push: { name: 'pilot pushes', q: 'How do pilots’ phones get pushes today?', state: 'running', clock: '0:42', doing: 'Read push/send.go' },
    pushDone: { name: 'pilot pushes', q: 'How do pilots’ phones get pushes today?', state: 'returned', age: '13:12',
      answer: 'The harbour app’s own push sender, `push/send.go`, one call per device.', evidence: [{ at: 'push/send.go:12', text: 'func Send(ctx, device, title, body) error' }], notInspected: 'Whether a push reaches a phone that is asleep.', became: [{ id: 'P4', text: 'Pilots’ phones already receive pushes from the harbour app.', c: 'pilot-push' }] },
    stale: { name: 'stale report', q: 'Reproduce the report: a pilot saw yesterday’s table at 06:10.', state: 'blocked', age: '13:10', blockedShort: 'the reproduction writes fixtures, so it was not run',
      answer: 'Not reproduced.', blocked: 'The reproduction writes fixtures under `tables/testdata`, and research only reads. The command is below; the conversation can hand it to a test run in a scratch workspace.',
      repro: 'go test ./tables -run StaleAfterPublish', reproNote: 'not run', notInspected: 'Everything the reproduction would have shown.' },
    failed: { name: 'office volume', q: 'How many tables change on a normal day?', state: 'failed', age: '13:11', errorShort: 'the API refused the request',
      error: 'The step ended with no report: the API refused the request (529). Nothing was read.' },
  };
  D.researchAll = (o = {}) => [o.running ? D.research.push : D.research.pushDone, { ...D.research.stale }, D.research.shift, D.research.office, D.research.hash];

  // ---------- questions ----------

  D.Q = {
    Q1: { id: 'Q1', q: 'Who should hear about a change?', short: 'Who should hear about a change?', opts: [{ name: 'The harbour office only', desc: 'One endpoint. Pilots keep asking the office.' }, { name: 'The office and the pilots on shift', desc: 'The office’s endpoint, and a push to each pilot on today’s rota.', rec: true, why: 'the pilots are the ones who plan a berth from the table.' }, { name: 'Everyone with the harbour app', desc: 'About four hundred phones for every change.' }] },
    Q2: { id: 'Q2', q: 'How bad would it be if an alert named the wrong port?', short: 'How bad is an alert that names the wrong port?', opts: [{ name: 'Limited', desc: 'Someone notices and it costs a few minutes.' }, { name: 'Serious', desc: 'Real effort to put right, or someone else is affected.' }, { name: 'Severe', desc: 'It cannot be undone, or it harms someone.', rec: true, why: 'a pilot could be sent to the wrong berth.' }] },
    Q3: { id: 'Q3', contract: 'office-alerts', concerns: ['R4'], q: 'Alert on every change, or only on changes to the next two days’ tables?', short: 'Alert on every change, or only the next two days?', age: '26m',
      opts: [{ name: 'The next two days only', desc: 'Later tables change often and nobody acts on them yet.', rec: true, why: 'the office plans two days out.' }, { name: 'Every change', desc: 'About forty alerts a day at today’s rate of change.' }] },
    Q4: { id: 'Q4', contract: 'change-feed', concerns: ['R3', 'D4'], q: 'A change was missed while the watcher was down. Send it late, or only report it?', short: 'A change missed while down: send it late, or report it?', age: '6m',
      opts: [{ name: 'Send it late, marked late', desc: 'The office and the pilots get it on start, with the time it should have gone.', rec: true, why: 'a late alert still stops a berth planned from the old table.' }, { name: 'Report it, send nothing', desc: 'The office sees a list of what was missed. Nobody is alerted about an old change.' }] },
    Q5: { id: 'Q5', q: 'Split this into four contracts?', short: 'Split into four contracts?', more: 'One contract would be 84 lines. Three of the four parts depend only on the change record, so each can be read, accepted and built on its own.',
      opts: [{ name: 'Four: the change record, the office, the pilots, the history', desc: 'change-feed first; office-alerts and pilot-push after it; alert-history after both.', rec: true, why: 'each line of the split is a real dependency, and the severe row sits in two short contracts.' }, { name: 'Two: the change record, then everything that sends', desc: 'One long sending contract at severe care: 62 lines.' }, { name: 'Keep it one contract', desc: '84 lines at severe care.' }] },
  };
  D.answered = (q, i, by = 'you', extra = {}) => ({ ...q, answer: q.opts[i].name, by, ...extra });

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
      key: 'feed', name: 'change-feed', title: 'A published tide table that changes is recorded as a change, with what changed.', care: 'serious', careBy: ['F5'], lines: 22, after: [],
      intent: 'When a published tide table changes, I want that change kept as a record of its own, with what changed, so anything that tells people can start from it.',
      failures: [
        { id: 'F1', text: 'A change was recorded for a table that had not changed.', rating: 'limited', verb: 'prevent', response: 'compare the content hash before recording.' },
        { id: 'F5', text: 'A change was missed while the watcher was down.', rating: 'serious', verb: 'recover', response: 'replay from the last hash seen, on start.' },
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
      steps: [{ step: 'Merge the epic’s candidate into main, so changes start being recorded.', target: 'origin/main', undo: 'revert the merge' }],
      then: 'A real edit to a table leaves one change record.', checks: CHECKS('changes', 'three'),
    },
    office: {
      key: 'office', name: 'office-alerts', title: 'The harbour office hears within a minute when a published tide table changes.', care: 'severe', careBy: ['F3'], lines: 31, after: [{ name: 'change-feed', why: 'It sends what R1 records.' }],
      intent: 'Tell the harbour office when a tide table changes after it was published, so nobody there plans a berth from a stale table.',
      failures: [
        { id: 'F2', text: 'The office received the same alert many times.', rating: 'serious', verb: 'reduce', response: 'one alert per table; repeats are dropped.' },
        { id: 'F3', text: 'An alert named the wrong port, and a pilot was sent to it.', rating: 'severe', verb: 'prevent', response: 'the port is read from the table, never from the request.', also: ['pilot-push'] },
        { id: 'F6', text: 'An alert went out for a table the office had already withdrawn.', rating: 'limited', verb: 'accept', response: 'the office ignores it; a withdrawn table is rare.' },
      ],
      additions: [{ id: 'A1', where: 'R7', what: 'Retry a failed send three times.', why: 'The office’s endpoint dropped 2 of the last 100 test sends.', cost: 'One file. No new service.', with: ['R7'] }],
      reqs: [
        { id: 'R4', text: 'A changed table alerts the office within a minute.', test: 'TestAlertWithinMinute', cmd: 'go test ./alerts -run AlertWithinMinute', proves: 'The send follows the change record, not a timer.' },
        { id: 'R5', text: 'One table makes one alert.', test: 'TestOneAlertPerTable', cmd: 'go test ./alerts -run OneAlertPerTable', proves: 'A repeat of the same change sends nothing.' },
        { id: 'R6', text: 'The alert names the table’s own port.', test: 'TestPortFromTable', cmd: 'go test ./alerts -run PortFromTable', proves: 'The port in the alert is the one in the table.' },
        { id: 'R7', text: 'A failed send is retried three times.', test: 'TestRetryThrice', cmd: 'go test ./alerts -run RetryThrice', proves: 'One dropped send does not lose the alert.', from: ['A1'] },
      ],
      premises: [{ id: 'P2', text: 'The office’s endpoint answers within five seconds. Measured over 100 test sends.', ifWrong: 'Sends queue, and R4’s minute is at risk.' }],
      exclusions: ['No SMS or email. The office asked for its endpoint only.', 'No change to the office’s own service.'],
      approach: 'A sender reads each change record once and posts one alert per changed table to the office’s endpoint.',
      alternatives: [{ alt: 'Poll each table once a minute.', whyNot: 'Alerts up to a minute late, and a query per port per minute.', reconsider: 'The publisher cannot record a change.' }, { alt: 'Alert from the publisher itself.', whyNot: 'Ties publishing a table to the office’s endpoint being up.', reconsider: 'Never.' }],
      steps: [{ step: 'Merge the epic’s candidate into main, so the sender ships.', target: 'origin/main', undo: 'revert the merge' }, { step: 'Turn alerts on for the harbour office, so they start receiving them.', target: 'the office’s endpoint', undo: 'none' }],
      then: 'One real change to a table alerts the office once, within a minute.',
      checks: { ...CHECKS('alerts', 'four'), gate: 'FLOOR · reviewer-ro · 900 s · must: no alert without a change record.' },
    },
    pilots: {
      key: 'pilots', name: 'pilot-push', title: 'Pilots on shift get the change on their phones.', care: 'severe', careBy: ['F3'], lines: 19, after: [{ name: 'change-feed', why: 'It sends what R1 records.' }],
      intent: 'Tell the pilots who are on shift when a tide table changes, so none of them plans a berth from the old one.',
      failures: [
        { id: 'F3', text: 'An alert named the wrong port, and a pilot was sent to it.', rating: 'severe', verb: 'prevent', response: 'the port is read from the table, never from the request.', also: ['office-alerts'] },
        { id: 'F4', text: 'A pilot who was off shift was woken by a push.', rating: 'limited', verb: 'prevent', response: 'only pilots on today’s rota are sent to.' },
      ],
      additions: [],
      reqs: [
        { id: 'R8', text: 'A pilot on today’s rota gets the change as a push.', test: 'TestPushToOnShift', cmd: 'go test ./pilotpush -run PushToOnShift', proves: 'Each device of an on-shift pilot is sent to once.' },
        { id: 'R9', text: 'A pilot who is off shift gets nothing.', test: 'TestNoPushOffShift', cmd: 'go test ./pilotpush -run NoPushOffShift', proves: 'The rota decides who is sent to.' },
      ],
      premises: [
        { id: 'P3', text: 'The rota service says who is on shift. It is not in this repository.', ifWrong: 'pilot-push stops; the office’s alerts are untouched.', survives: false, notFound: 'who is on shift' },
        { id: 'P4', text: 'Pilots’ phones already receive pushes from the harbour app. Seen at `push/send.go:12`.', ifWrong: 'A push sender is needed first.' },
      ],
      exclusions: ['No push to anyone who is not on today’s rota.'],
      approach: 'A second reader of the change record asks the rota service who is on shift and sends one push per device.',
      alternatives: [{ alt: 'Let the harbour app poll for changes.', whyNot: 'A phone that is asleep does not poll.', reconsider: 'Pushes are turned off for the app.' }],
      steps: [{ step: 'Merge the epic’s candidate into main, so the push reader ships.', target: 'origin/main', undo: 'revert the merge' }, { step: 'Send the first real push to the pilots on shift.', target: 'pilots’ phones', undo: 'none' }],
      then: 'One real change reaches each on-shift pilot’s phone once.', checks: CHECKS('pilotpush', 'two'),
    },
    history: {
      key: 'history', name: 'alert-history', title: 'The office can look back at every alert that was sent.', care: 'limited', careBy: ['F7'], lines: 12, after: [{ name: 'office-alerts', why: 'It lists what R4 sends.' }, { name: 'pilot-push', why: 'It lists what R8 sends.' }],
      intent: 'A place where the office can see what was sent, to whom and when.',
      failures: [{ id: 'F7', text: 'The history showed an alert that was never sent.', rating: 'limited', verb: 'prevent', response: 'a row is written only after a send returns.' }],
      additions: [{ id: 'A2', where: 'R10', what: 'A history of alerts.', why: 'The office asked “did you send it?” twice during the stale-table report.', cost: 'One table and one page.', with: ['R10', 'R11'] }],
      reqs: [
        { id: 'R10', text: 'Every alert sent is listed with its time and who received it.', test: 'TestHistoryListsSends', cmd: 'go test ./history -run ListsSends', proves: 'A send and its row agree.', from: ['A2'] },
        { id: 'R11', text: 'An alert that failed to send is listed as failed.', test: 'TestHistoryListsFailures', cmd: 'go test ./history -run ListsFailures', proves: 'A failure is not shown as sent.', from: ['A2'] },
      ],
      premises: [], exclusions: ['No editing or deleting a history row.'],
      approach: 'Each sender writes one row after its send returns; one page lists them newest first.', alternatives: [],
      steps: [{ step: 'Merge the epic’s candidate into main, so the history page ships.', target: 'origin/main', undo: 'revert the merge' }],
      then: 'The page lists the last real alert.', checks: CHECKS('history', 'two'),
    },
  };
  const ROWS = ['failures', 'additions', 'reqs', 'premises', 'steps'];
  // contract gives a fresh copy of one contract: over replaces its fields, marks adds fields to rows by id.
  D.contract = (key, over = {}, marks = {}) => {
    const c = { ...JSON.parse(JSON.stringify(BASE[key])), ...over };
    ROWS.forEach((k) => { c[k] = (c[k] || []).map((r) => (r.id && marks[r.id] ? { ...r, ...marks[r.id] } : r)); });
    return c;
  };
  // list gives the design's contracts as the rows of its overview, each in the state a scenario names.
  D.KEYS = ['feed', 'office', 'pilots', 'history'];
  // A start-after says whether it is met (the predecessor released) or broken (it was set aside or ended short).
  D.list = (states) => {
    const list = D.KEYS.filter((k) => states[k]).map((k) => {
      const b = BASE[k];
      return { name: b.name, title: b.title, care: b.care, lines: b.lines, after: JSON.parse(JSON.stringify(b.after)), go: 'contract-proposed', ...states[k] };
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
    v1: { n: 1, at: '14:02', by: D.CONVO, what: '<span class="ink-2">First proposed: three ways it could go wrong, one row you did not ask for, four requirements, one decision.</span>', read: 'discovery' },
    v2: { n: 2, at: '14:41', by: D.CONVO, what: `${O.idc('F2')} one alert per table and channel, where v1 said one per table (from ${O.idc('D2')}). ${O.idc('R5')} says the same. ${O.idc('R6')} gained the test of the port on the office’s path (from ${O.idc('D3')}).`, read: '' },
    v3: { n: 3, at: '15:06', by: 'you', what: `${O.idc('Q3')} answered: the next two days only. ${O.idc('R4')} now says “for a table in the next two days”. ${O.idc('A1')} kept.`, read: '' },
  };

  // ---------- the steelman ----------

  D.findings = () => [
    { id: 'D1', impact: 'A table republished with the same content gets a new publish time, and the draft compares publish times: every republish would be a change.', evidence: 'tables/publish.go:58 · store.Put writes published_at on every call', change: 'R2 compares the content hash, not the publish time.', affects: [{ c: 'change-feed', rows: ['R2', 'F1'] }] },
    { id: 'D2', impact: '“One alert per table” holds inside each contract but not across them: the office’s alert and the pilots’ push are two alerts for one change, which is what you asked for, and the rows should say so.', evidence: 'office-alerts F2 and R5; pilot-push R8', change: 'F2 and R5 say one alert per table and channel.', affects: [{ c: 'office-alerts', rows: ['F2', 'R5'] }, { c: 'pilot-push', rows: ['R8'] }] },
    { id: 'D3', impact: 'F3 is rated severe in both contracts, but only pilot-push tests where the port comes from. On the office’s path the port could still be read from the request.', evidence: 'office-alerts R6 names TestPortFromTable in ./pilotpush', change: 'R6’s test runs on the office’s path, in ./alerts.', affects: [{ c: 'office-alerts', rows: ['R6', 'F3'] }] },
    { id: 'D4', impact: 'R3 says a change missed while down is recorded on start, and nothing says whether it is then sent. A day-old alert could wake every pilot.', evidence: 'change-feed R3; office-alerts R4; pilot-push R8', change: 'Decide: send it late and marked late, or report it and send nothing.', affects: [{ c: 'change-feed', rows: ['R3'] }, { c: 'office-alerts', rows: ['R4'] }, { c: 'pilot-push', rows: ['R8'] }], question: 'Q4' },
    { id: 'D5', impact: 'pilot-push sends to every device a pilot has. A pilot with a phone and a tablet gets the same change twice, which F2 calls a repeat for the office.', evidence: 'pilot-push R8; push/send.go:12 takes one device per call', change: 'R8 sends to the device the pilot used last, and no other.', affects: [{ c: 'pilot-push', rows: ['R8'] }] },
    { id: 'D6', impact: 'The history grows without end: nothing drops an old row. At forty alerts a day that is small for years, so this is a note more than a fault.', evidence: 'alert-history R10; no row names a retention', change: 'A row under “Things you did not ask for” that drops history older than a year.', affects: [{ c: 'alert-history', rows: ['R10'] }] },
  ];
  // disposed gives the findings with dispositions set by id. d: { D1: { disp, by, reason, at, revised, ... } }
  D.disposed = (d) => D.findings().map((f) => ({ ...f, ...(d[f.id] || {}) }));
  D.DISPOSED = {
    D1: { disp: 'adopted', at: '14:22', revised: 'change-feed v2 changed R2 and F1.' },
    D2: { disp: 'adopted', at: '14:23', revised: 'office-alerts v2 changed F2 and R5; pilot-push v2 changed R8.' },
    D3: { disp: 'adopted', at: '14:23', revised: 'office-alerts v2 changed R6.' },
    D4: { disp: 'adopted', at: '14:36', reason: 'Send it late, marked late (Q4).', revised: 'change-feed v2 changed R3; office-alerts v2 changed R4.' },
    D5: { disp: 'rejected', at: '14:25', reason: 'Pilots asked for both: a push missed on the phone in a locker is worse than one that arrives twice.' },
    D6: { disp: 'deferred', at: '14:27', reason: 'the history holds a year of rows. Look again in November 2027.' },
  };
  D.READ1 = 'change-feed v1, office-alerts v1, pilot-push v1 and alert-history v1';
  D.READ2 = 'change-feed v2, office-alerts v2, pilot-push v2 and alert-history v1';
  D.discovery = (over = {}) => ({
    state: 'used', verdict: 'NEEDS_DECISION', at: '14:20', read: D.READ1,
    case: ['Every alert starts from one record of one change, so the office and the pilots can never be told different things about the same table, and a change missed while the watcher was down is still there to be sent. The publisher is not touched, so publishing a table cannot fail because the office is down.'],
    alternative: ['Polling each table once a minute needs no change record at all. It wins if the publisher’s write cannot be followed reliably, or if tables come from more than one publisher. Neither is so today: `tables/publish.go` is the only writer.'],
    decisions: [{ id: 'Q4', text: 'A change missed while down: send it late, or only report it? (from D4)', go: 'steelman-needs-decision' }],
    coverage: 'Read `tables/`, `config/office.toml` and `push/send.go` at 4f1c2aa, and the four contracts.', notInspected: 'The rota service and the office’s own service; neither is in this repository.',
    ...over,
  });
  D.closure = (over = {}) => ({
    state: 'used', verdict: 'READY', at: '15:02', read: D.READ2,
    delta: 'Adopted D1 to D4: `R2` compares the content hash; `F2`, `R5` and `R8` say per channel; `R6` is tested on the office’s path; a missed change is sent late, marked late.',
    coverage: 'Read the four contracts at the versions named, and the ledger as frozen at 14:50.', ...over,
  });
  D.BUDGET = {
    none: { discovery: { state: 'left' }, closure: { state: 'left' } },
    running: { discovery: { state: 'running', clock: '3:12' }, closure: { state: 'left' } },
    discovered: (v = 'NEEDS_DECISION') => ({ discovery: { state: 'used', at: '14:20', verdict: v }, closure: { state: 'left' } }),
    closing: { discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'running', clock: '2:07' } },
    closed: (v = 'READY') => ({ discovery: { state: 'used', at: '14:20', verdict: 'NEEDS_DECISION' }, closure: { state: 'used', at: '15:02', verdict: v } }),
    skipped: { discovery: { state: 'used', at: '14:20', verdict: 'REVISE' }, closure: { state: 'unused', why: 'not used: accepted without it' } },
  };

  // ---------- the log ----------

  D.LOG = {
    start: { at: '13:02', by: 'you', text: 'Started the design from this conversation.' },
    q12: { at: '13:21', by: 'you', text: `Answered ${'**Q1**'} the office and the pilots on shift; ${'**Q2**'} severe.` },
    approach: { at: '13:31', by: 'you', text: 'Chose the approach: a sender on the change record.' },
    split: { at: '13:57', by: 'you', text: 'Answered **Q5**: four contracts.' },
    proposed: { at: '14:02', text: 'The conversation proposed change-feed, office-alerts, pilot-push and alert-history, v1 each.' },
    discovery: { at: '14:20', text: 'The steelman’s discovery returned: needs your decision · 6 findings.' },
    d13: { at: '14:23', by: 'you', text: 'Adopted **D1**, **D2** and **D3**.' },
    d5: { at: '14:25', by: 'you', text: 'Rejected **D5**.', reason: 'Pilots asked for both.' },
    d6: { at: '14:27', by: 'you', text: 'Deferred **D6**.', reason: 'Until the history holds a year of rows.' },
    q4: { at: '14:36', by: 'you', text: 'Answered **Q4**: send it late, marked late. Adopted **D4**.' },
    v2: { at: '14:41', text: 'The conversation proposed v2 of change-feed, office-alerts and pilot-push.' },
    closure: { at: '15:02', text: 'The steelman’s closure returned: ready.' },
    acceptFeed: { at: '15:04', by: 'you', text: 'Accepted change-feed v2. Its epic started.' },
  };
  D.log = (...keys) => keys.map((k) => D.LOG[k]).reverse();

  // ---------- the conversation ----------

  const step = (at, name, summary, time, go) => ({ k: 'stepend', at, agent: `research · ${name}`, end: 'returned', summary, stats: { time }, go });
  D.TALK = {
    start: [
      { k: 'you', at: '13:02', text: [D.IDEA] },
      { k: 'design', v: 'started', text: 'Started a design from what you asked for.', slug: D.SLUG, go: 'design-first-moment' },
      { k: 'reply', at: '13:02', md: ['I will read how a table is published and where the office receives data before I ask you anything. Each report lands on the design as it returns.'] },
    ],
    research: [
      { k: 'tools', list: [{ name: 'step_start', arg: 'research · How is a table published, and what identifies one?' }, { name: 'step_start', arg: 'research · Where does the harbour office receive data today?' }, { name: 'step_start', arg: 'research · Which pilots are on shift, and where is that stored?' }] },
      step('13:06', 'publisher hash', 'tables/publish.go writes the table, then one content hash per table.', '3m 12s', 'research-report'),
      step('13:08', 'office endpoint', 'One HTTPS endpoint, in config/office.toml. NOT FOUND: any retry for it.', '4m 40s', 'research-report'),
      step('13:09', 'who is on shift', 'NOT FOUND: no rota is stored in this repository.', '5m 02s', 'research-report'),
      { k: 'reply', at: '13:10', md: ['Two things I could not find. Nothing retries a send to the office, and nothing here knows who is on shift: the harbour app asks a rota service that lives in another repository. I will carry the second as an assumption, marked as resting on something not found.'] },
    ],
    questions: [
      { k: 'reply', at: '13:15', md: ['Two things only you can tell me before I compare ways to do this. They are on the design: answer there, or tell me here.'] },
      { k: 'design', v: 'asks', label: 'Design', text: 'Asks you 2 questions.', more: 'Q1 who should hear · Q2 how bad is a wrong port', slug: D.SLUG, go: 'design-questions' },
    ],
    answered: [
      { k: 'you', at: '13:21', text: ['The office and the pilots on shift. A wrong port is as bad as it gets: a pilot could be sent to the wrong berth.'] },
      { k: 'reply', at: '13:21', md: ['Recorded both as yours: **Q1** the office and the pilots on shift, **Q2** severe.'] },
    ],
    approach: [
      { k: 'reply', at: '13:28', md: ['Three ways to do it are on the design, side by side. I recommend a sender on the change record: an alert follows its change by seconds, and a change missed while the watcher was down can still be sent.'] },
      { k: 'design', v: 'asks', text: 'Three approaches to choose from.', more: 'one recommended', slug: D.SLUG, go: 'design-approaches' },
    ],
    chosen: [
      { k: 'design', v: 'accepted', text: 'You chose the approach: a sender on the change record.', slug: D.SLUG, go: 'design-approach-chosen' },
    ],
    draft: [
      { k: 'reply', at: '13:33', md: ['Drafting. What could go wrong is written; what will be true when done is next.'] },
      { k: 'tools', list: [{ name: 'contract_row', arg: 'F3 An alert named the wrong port, and a pilot was sent to it. · severe' }, { name: 'contract_row', arg: 'R4 A changed table alerts the office within a minute.' }, { name: 'contract_row', arg: 'R5 One table makes one alert.', status: 'running', clock: '0:04' }] },
    ],
    split: [
      { k: 'reply', at: '13:55', md: ['Written as one contract this is 84 lines at severe care. It divides along what depends on what: the change record first, the office and the pilots each after it, the history after both.'] },
      { k: 'design', v: 'asks', text: 'Asks: split into four contracts?', more: 'Q5', slug: D.SLUG, go: 'split-proposed' },
    ],
    proposed: [
      { k: 'design', v: 'accepted', text: 'You answered Q5: four contracts.', slug: D.SLUG, go: 'design-overview' },
      { k: 'design', v: 'proposed', text: 'Proposed four contracts, v1 each.', more: 'change-feed · office-alerts · pilot-push · alert-history', slug: D.SLUG, go: 'design-overview' },
      { k: 'reply', at: '14:02', md: ['The four contracts are proposed. The steelman has one pass at them before any can be accepted; say when, or start it from the design.'] },
    ],
    steelman: [
      { k: 'you', at: '14:05', text: ['Run it.'] },
      { k: 'tools', list: [{ name: 'steelman_discover', arg: 'tide-alerts · four contracts at v1' }] },
      { k: 'design', v: 'steelman', attention: true, label: 'Steelman', text: 'Discovery returned: needs your decision.', more: '6 findings · 1 decision', slug: D.SLUG, go: 'steelman-needs-decision' },
      { k: 'reply', at: '14:20', md: ['Six findings. Four ask for a change I can make once you adopt them; one of those needs your choice first (**Q4**). The other two are yours to judge: whether a pilot’s second device should be skipped, and whether the history needs an end.'] },
    ],
    disposed: [
      { k: 'you', at: '14:36', text: ['Send it late, marked late.'] },
      { k: 'tools', list: [{ name: 'contract_revise', arg: 'change-feed · R2, R3, F1' }, { name: 'contract_revise', arg: 'office-alerts · F2, R4, R5, R6' }, { name: 'contract_revise', arg: 'pilot-push · R8' }] },
      { k: 'design', v: 'proposed', text: 'Proposed v2 of three contracts.', more: 'from D1 to D4', slug: D.SLUG, go: 'contract-versions' },
      { k: 'reply', at: '14:41', md: ['The four adopted findings are in. One closure pass is left; it would check these revisions against the ledger and nothing else.'] },
    ],
    closure: [
      { k: 'tools', list: [{ name: 'steelman_close', arg: 'tide-alerts · the ledger, and what changed' }] },
      { k: 'design', v: 'steelman', label: 'Steelman', text: 'Closure returned: ready.', more: 'every adopted finding is satisfied', slug: D.SLUG, go: 'closure-ready' },
      { k: 'reply', at: '15:02', md: ['Closure is ready. change-feed has nothing left to settle. office-alerts still has one decision, one added row and the step that cannot be undone.'] },
    ],
    accepted: [
      { k: 'design', v: 'accepted', text: 'You accepted change-feed v2.', more: 'its epic started', slug: 'change-feed', go: 'contract-accepted' },
      { k: 'epicevent', v: 'created', text: 'Created the epic from the accepted contract.', slug: 'change-feed', gauge: { done: 0, started: 0, total: 0, tone: 'live' }, go: 'design-epics-waiting' },
    ],
  };
  // talk gives the conversation up to and including a part, as its newest items.
  const ORDER = ['start', 'research', 'questions', 'answered', 'approach', 'chosen', 'draft', 'split', 'proposed', 'steelman', 'disposed', 'closure', 'accepted'];
  D.talk = (upTo, tail = 9) => ORDER.slice(0, ORDER.indexOf(upTo) + 1).flatMap((k) => D.TALK[k]).slice(-tail);

  D.DOCK = {
    working: (tool, what, clock) => ({ state: 'working', tool, what, clock, name: 'tidepool' }),
    waiting: { state: 'waiting', name: 'tidepool', placeholder: 'Answer here, or on the design' },
    done: (when = '14:41') => ({ state: 'done', what: `· ${when}`, name: 'tidepool', placeholder: 'Ask for a change, or ask why' }),
  };

  // ---------- the rail ----------

  // work gives what the conversation holds, for its rail and its band. grid: a dot per contract. asks: what the design
  // needs from you, one band line each.
  D.work = (o = {}) => ({
    goal: o.goal,
    designs: [{ slug: D.SLUG, cap: 'tide', grid: o.grid || [], asks: o.asks || [], live: o.live, state: o.state || 'being worked', go: o.go || 'design-overview' }],
    epics: o.epics || [], agents: o.agents || [], background: o.background || [],
  });
  D.EPICS = {
    feedBuilding: { slug: 'change-feed', state: 'building · 3 of 5 tasks done', gauge: { done: 3, started: 1, total: 5, tone: 'live' }, go: 'design-epics-waiting' },
    feedReleased: { slug: 'change-feed', state: 'released v0.47.0', gauge: { done: 5, total: 5, tone: 'ok', inner: 'check' }, go: 'design-epics-running' },
    officeWaiting: { slug: 'office-alerts', state: 'waits for change-feed to release', gauge: { done: 0, started: 0, total: 0, tone: '' }, go: 'design-epics-waiting' },
    officeBuilding: { slug: 'office-alerts', state: 'building · 1 of 6 tasks done', gauge: { done: 1, started: 2, total: 6, tone: 'live' }, go: 'design-epics-running' },
    pilotsBuilding: { slug: 'pilot-push', state: 'building · 0 of 4 tasks done', gauge: { done: 0, started: 2, total: 4, tone: 'live' }, go: 'design-epics-running' },
    historyWaiting: { slug: 'alert-history', state: 'waits for office-alerts and pilot-push', gauge: { done: 0, started: 0, total: 0, tone: '' }, go: 'design-epics-running' },
  };

  // ---------- the inbox and the project ----------

  // row gives the conversation's row in the inbox, with the design hanging under it and the design's contracts under
  // that. o: { state, l2, l2kind, design: { words, blocker, count, waits, kids, fold, live } }
  D.ROW_ID = 'rail-design';
  D.row = (o = {}) => ({
    id: D.ROW_ID, state: o.state || 'waiting', title: D.TITLE, age: o.age || '6m', l2kind: o.l2kind === undefined ? 'asks' : o.l2kind, l2: o.l2 || 'tide-alerts needs you: 3 contracts', unseen: o.unseen,
    epics: [{ design: true, id: 'design-overview', slug: D.SLUG, count: o.count || '4 contracts', words: 'design · the steelman is finished', blocker: '3 contracts need you', waits: 3, go: 'design-overview',
      kids: [
        { id: 'contract-ready', slug: 'change-feed', contract: true, count: 'v2', words: 'contract · ready to accept', blocker: 'Read it and accept it', go: 'contract-ready' },
        { id: 'contract-proposed', slug: 'office-alerts', contract: true, count: 'v2', words: 'contract · proposed · severe care', blocker: '1 decision · 1 added row · read “can’t be undone”', go: 'contract-proposed' },
        { id: 'contract-addition-whole', slug: 'alert-history', contract: true, count: 'v1', words: 'contract · proposed · limited care', blocker: '1 added row: keep or strike A2', go: 'contract-addition-whole' },
      ], fold: 'pilot-push · being revised, nothing for you yet', ...(o.design || {}) }],
  });
  // The inbox's directories, with this conversation in tidepool where round 6's contract conversation was.
  const baseDirs = W.dirs;
  W.attn = { waiting: 8, fresh: 2 };
  W.dirs = (o = {}) => baseDirs(o).map((d) => (d.name !== 'tidepool' ? d : { ...d, rows: d.rows.map((r) => (r.id === 'convo-contract' ? D.row(o.designRow || {}) : r)) }));
  const baseWaiting = W.waitingDirs;
  W.waitingDirs = (o = {}) => baseWaiting().map((d) => (d.name !== 'tidepool' ? d : { ...d, rows: d.rows.map((r) => (r.id === 'convo-contract' ? D.row(o.designRow || {}) : r)) }));
})();
