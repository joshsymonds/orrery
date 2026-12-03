// Round 11, concept "alchemy". What the drawing adds to the real records in real.js.
// Real: every conversation's id, label, state and host (Sessions/ListHeadless, 2026-12-01); every design, contract
// and epic id, title, start order, state, release tag and host (real.js); the contract stage's twelve contracts,
// their start order and release tags (start-order.md); fleet-skew-engine's five requirements, twelve tasks and three
// planner turns, and the 40 minutes of 1 Dec; the two round 9 regressions and the words on each side of them (the
// contracts, round 6 and round 8 D7, and the owner on 30 Nov); what three conversations say waits on him; each
// machine's load and memory (30 Nov); what happened on 1 Dec (the conversations' own summaries).
// Invented, marked inv here and with a dagger in the drawings: every code, sigil, title, description, place and
// cluster name; who holds a part and when it last moved; that anything was dismissed; the three brainstormed
// designs; that the engine raises web-head's difference as an Ask; the tarnish; the account figures; disk, net,
// queues and spend; when he last looked; what he types.
(() => {
  const W = (window.W = {});
  W.R = 26; // a cell's radius, in field units
  // Places are written as column and row from the centre; odd rows sit half a cell to the right.
  const at = (c, r) => [c - (r - (r & 1)) / 2, r];

  // ---- conversations. code and at are given once and kept. state is the server's; whether one waits on him is
  // worked out from WAITS. label is its real name, as it was given. title (five to seven words) and now (one or two
  // sentences: what it is for, then where it stands) stand in for what a model would write and keep current.
  W.CONVOS = [
    { id: 'd8cfd49a', code: 'mars', label: 'Android Bug Diagnosis Session', title: 'Android bugs and the host fleet', state: 'working', host: 'ultraviolet', at: at(9, -12),
      now: 'A conversation that began by diagnosing Android bugs and now steers the work on how hosts report to Orrery.' },
    { id: 'af02aac3', code: 'mercury', label: 'Orrery fleet and node communication change', title: 'An event-driven protocol for hosts', state: 'idle', host: 'ultraviolet', at: at(17, 8),
      now: 'A conversation designing an event protocol between hosts and the controller, so a dropped connection can’t leave them disagreeing.' },
    { id: '00e75975', code: 'jupiter', label: 'Orrery host-capacity contract stage', title: 'Host capacity and the stall fixes', state: 'idle', host: 'ultraviolet', at: at(11, -2),
      now: 'A conversation that shaped the host capacity contracts, so many epics can start at once without overloading a machine. It also landed three stall fixes on main.' },
    { id: '7c0c46d4', code: 'sulphur', label: 'Orrery Claude Code usage dashboard brainstorm', title: 'Claude Code usage dashboard and accounts', state: 'idle', host: 'vermissian', at: at(-14, -12),
      now: 'A conversation about seeing Claude usage per account. It designs a usage dashboard and steers round 9, which shows which account each conversation spends from.' },
    { id: '90a9dad7', code: 'saturn', label: 'Orrery CLAUDE.md Rules Audit', title: 'Auditing the engine against CLAUDE.md rules', state: 'idle', host: 'vermissian', at: at(-8, 7),
      now: 'A conversation that checks the engine against the principles in CLAUDE.md and turns each breach into an epic. All 6 epics of its second round are released.' },
    { id: '55642ea1', code: 'venus', label: 'Orrery Usability Tweaks', title: 'Usability tweaks and round 8 wrap-up', state: 'idle', host: 'vermissian', at: at(10, 11),
      now: 'A conversation for small usability fixes that also finished round 8’s server work. Still open: whether gate boxes run on spot machines.' },
    { id: '9690a70c', code: 'fire', label: 'Orrery inbox clarity and Vermissian CPU', title: 'Inbox clarity and Vermissian’s CPU load', state: 'idle', host: 'vermissian', at: at(6, 8),
      now: 'A conversation that made the inbox stop reordering itself and cut the CPU Orrery used on vermissian. Its one epic shipped.' },
    { id: 'd2d313db', code: 'ceres', label: 'Moving orrery server to ultraviolet', title: 'Moving the controller to ultraviolet', state: 'idle', host: 'vermissian', at: at(-14, 7),
      now: 'A conversation that moved Orrery’s controller to ultraviolet and made every machine a host in its own right. It is now shaping how every step’s output is kept.' },
    { id: '2b205aae', code: 'water', label: 'Host metrics on sessions: round 8 redesigns', title: 'Host meters and the round 11 redesign', state: 'working', host: 'vermissian', at: at(-1, 9),
      now: 'A conversation that found why host meters fail on conversation pages, and is now drawing the round 11 redesign of the interface.' },
    { id: '712d8a34', code: 'neptune', label: 'Dismissing non-actionable toast notifications', title: 'Dismissing toasts that need no action', state: 'failed', host: 'vermissian', at: at(6, 14),
      now: 'A conversation to remove notices that ask nothing of you: the move toasts and the quiet last-heard state. It couldn’t start because vermissian didn’t respond.' },
  ];
  // Conversations that have ended. Their history exists, so their codes are never given again. They stand in the
  // replay and at scale as if they had not ended.
  W.ENDED = [
    { id: '2519979f', code: 'salt', label: 'Bringing Gambit Modalities into Orrery', title: 'Bringing gambit’s contract stage into Orrery', state: 'working', host: 'vermissian', at: at(-8, 22), now: 'A conversation that moves the contract stage out of gambit and into Orrery, in 12 contracts, so gambit can be retired.' },
    { id: '19dafb0e', code: 'vulcan', label: 'Orrery session cleanup and auto-archiving', title: 'Session cleanup and automatic archiving', state: 'idle', host: 'vermissian', now: 'A conversation that made the inbox archive finished conversations on its own and show each conversation once.' },
    { id: '08600410', code: 'calcination', label: 'Orrery epic page and host load styling', title: 'Epic page and host load styling', state: 'idle', host: 'vermissian', now: 'A conversation that made epic pages and host meters readable, and gave each epic one evidence gatherer.' },
  ];
  // The other conversations drawn at scale (REAL_MORE.convos): a title and a sentence for each. Three have ended and
  // left no name; theirs are written from the work they steered (invented).
  W.CONV_WORDS = {
    '18edd792': ['Evaluating Pi as a Claude Code replacement', 'A conversation that weighed agy and ACP as ways to replace Claude Code. Nothing was built from it.'],
    '1c61d239': ['Watching the round 6 frontend epic', 'A short check on whether the round 6 frontend epic was moving. It had started.'],
    '2972ecd1': ['Fixing notifications broken by the session registry', 'A conversation that fixed notifications after the session registry broke them, then made the tests cleaner and faster.'],
    '7261b7b5': ['Session stop and interrupt bug fix', 'A conversation that fixed stop and interrupt on conversations. The fix was released as v0.86.148.'],
    '7356bf8e': ['Nothing waits on a step’s end', 'A conversation that fixed how steps are waited on, so a step’s end goes back to whoever started it.'],
    '87ead6aa': ['An epic parked on a red check', 'A conversation that explained why one epic was parked: its 7th requirement was red.'],
    '9301dfd1': ['Diagnosing and fixing the Android bugs', 'A conversation that triaged Android bugs and stopped to ask you for symptoms.'],
    cfe64ee3: ['Creating and shepherding the follow-up epics', 'A conversation that created the follow-up epics, steered them to release and cancelled a cron job.'],
    d9ae88d9: ['Round 6 yardstick parked at red', 'A conversation that triaged the round 6 yardstick epic, which was parked on a red 3rd requirement.'],
    e9842b09: ['Frontend polish and updating the hosts', 'A conversation that started the interface polish and updated Orrery on every host.'],
    cd606ad0: ['Planner, branches and the design stage', 'An ended conversation that led 10 early engine designs, among them the planner, task branches and the design stage.'],
    '24432957': ['Notices, questions and conversation controls', 'An ended conversation that drove the early client epics for notices, questions and conversation controls.'],
    '7a4e317b': ['Legible epics and the evidence gatherer', 'An ended conversation that led three released epics on legible epics and the evidence gatherer.'],
    '69e681da': ['Steering the LLM gateway cutover epic', 'A conversation that steered the LLM gateway cutover epic to release.'],
  };

  // ---- the machines. Load and memory were read on 30 Nov; disk and net are invented. hue is used by the lens only.
  W.HOSTS = {
    ultraviolet: { tab: 'U', hue: '#89dceb', m: [['cpu', 13, true], ['memory', 27], ['disk', 34, true], ['net', 6, true, '2.1 MB/s']] },
    vermissian: { tab: 'V', hue: '#f5c2e7', m: [['cpu', 96, true], ['memory', 48], ['disk', 71, true], ['net', 22, true, '9.4 MB/s']] },
    gnomon: { tab: 'G', hue: '#f2cdcd', m: [['cpu', 3, true], ['memory', 43], ['disk', 18, true], ['net', 2, true, '0.3 MB/s']] },
  };

  // ---- designs standing in the everyday field. nm is its title (five to seven words) and why its description (one
  // sentence); each part's nm is its title and why its sentence. All are the drawing's plain rewording of the real
  // titles in real.js (invented wording, real meaning), standing in for what a model would write. A part's place
  // comes from its start order. holder and age (minutes since it last moved) are what the engine would send; both
  // are invented here.
  W.DRAWN = {
    'hosts-push': { nm: 'Hosts push their state to Orrery', at: at(9, -9), sig: 'tower@24,30,34 arrowUp@24,7,14', why: 'Hosts report their conversations and status to Orrery on their own, so a silent host shows when it was last heard and nothing waits on it.', fresh: 'today',
      parts: {
        'host-restart-interrupts': { nm: 'A host restart interrupts, never fails', sig: 'ouroboros@24,24,42 bars2@24,24,15', why: 'When a host restarts or a process is lost, its conversation is marked interrupted and resumes on its own, where before it was marked failed.' },
        'host-protocol': { nm: 'Hosts and Orrery speak one protocol', sig: 'link@24,24,44', why: 'Defines the one protocol hosts and the controller use: a host reports its state and takes work from an inbox, so nothing waits on a host.' },
        'host-pane-work': { nm: 'Pane calls go through the host’s inbox', sig: 'tray@24,31,34 arrowDown@24,11,17', why: 'Routes calls to a remote pane through its host’s inbox, so a message to an offline host waits there and is delivered later.' },
        'host-engine-work': { nm: 'Engine work runs through the host’s inbox', sig: 'doorway@24,29,36 sealbar@24,29,36 arrowUp@24,11,20', why: 'Runs the engine’s work on a host through that host’s inbox, which removes the controller’s last direct calls into hosts.' },
        'hosts-offline-web': { nm: 'The web says when hosts were heard', sig: 'window@24,24,44 moon@24,28,15', why: 'The web app shows when each host was last heard from, marks it offline after 1 minute, and shows its inbox filling.' },
        'hosts-offline-android': { nm: 'Android says when hosts were heard', sig: 'phone@24,24,44 moon@24,25,13', why: 'The Android app shows when each host was last heard from, marks it offline after 1 minute, and shows its inbox filling.' },
      } },
    'gates-and-updates': { nm: 'Task gates and one-at-a-time host updates', at: at(4, -9), sig: 'gate@24,24,44', why: 'Two fixes: a task’s gate checks only what the task changed, and a host settles one Orrery update before taking the next.',
      parts: {
        'gate-task-base': { nm: 'A task’s gate checks its own change', sig: 'gate@24,29,34 delta@24,7,13', why: 'Runs a task’s gate against the commit the task started from, so the gate judges only that task’s change.' },
        'host-update-settle': { nm: 'Host updates settle one at a time', sig: 'towerO@24,25,42 arrowDown@24,28,17', why: 'Makes a host run one Orrery install at a time and finish each update it is given, so updates can’t collide.' },
      } },
    'fleet-skew': { nm: 'One stale host never freezes the engine', at: at(14, -9), sig: 'tower@9,21,19 tower@24,29,19 tower@39,21,19', why: 'After one stale host blocked every epic for 40 minutes on Dec 1, this stops any single host from holding up the engine.',
      parts: { 'fleet-skew-engine': { nm: 'No epic waits on another’s machine', sig: 'furnace@24,24,44', why: 'Moves the work an epic needs from a host off the engine’s main pass, so a host that doesn’t answer delays only that epic.', prog: 0, of: 5, tasks: [0, 12], holder: 'implementer', step: 'writing the host-call drive', age: 4 } } },
    'fleet-events': { nm: 'Hosts and Orrery talk by events', at: at(17, 11), sig: 'tower@8,28,17 spark@24,20,19 tower@40,28,17', why: 'A protocol in which hosts and the controller exchange events, so a lost connection delays delivery but never leaves the two disagreeing.', shaping: 'three approaches recorded' },
    'host-capacity': { nm: 'Many epics never crush a host', at: at(14, 1), sig: 'flask@24,24,44 wave@24,33,21', why: 'Lets many epics start at once without overloading a machine: evidence builds each commit once, and heavy work waits until the host has room.',
      parts: {
        'evidence-shared-captures': { nm: 'Evidence builds each commit only once', sig: 'lens@24,24,42 one@20.5,20.5,14', why: 'Builds each commit once for evidence and lets briefs share the capture, while each brief is still judged on its own tests.' },
        'host-admission': { nm: 'Heavy work starts when hosts have room', sig: 'doorway@24,27,38 balance@24,29,21', why: 'Starts heavy work only when a host has measured room for it, and records what each gate costs so the room it needs is known.' },
        'admission-queue-wake': { nm: 'A stuck queue wakes a model', sig: 'bell@24,19,32 dots3@24,43,17', why: 'When queued heavy work stops draining, a short-lived model reads the board and the engine carries out what it decides.' },
      } },
    'release-skew-and-gate-leaks': { nm: 'Releases survive skew; gates stop leaking', at: at(8, 1), sig: 'gate@24,21,34 drop@24,42,11', why: 'Fixes for two failures from Dec 1: a release that broke when the controller was newer than its hosts, and gate runs that left files behind.' },
    'accounts-round9': { nm: 'Round 9: account groups, pins and bands', at: at(-14, -9), sig: 'coins3@24,25,42', why: 'Shows which LLM account each conversation spends from, by group and with billed costs, and lets you pin a directory to an account.',
      parts: {
        'accounts-pins': { nm: 'Account groups, billed seats and pins', sig: 'coin@24,31,28 pin@24,13,24', why: 'The server side of round 9: Orrery stores account groups, billed seats, directory pins and a default account, and routes each request by directory.' },
        'accounts-round9-web-inbox': { nm: 'The inbox band and accounts page', sig: 'window@24,24,44 coin@17,28,11 coin@31,28,11', why: 'The web’s inbox gets a band for each account group with a popover, and a page listing accounts by group with their pins and billed seats.' },
        'accounts-round9-web-head': { nm: 'The head shows machine and account', sig: 'crown@24,13,26 marks4@24,35,24', why: 'The top of each conversation on the web shows its host’s meters and the account it spends from, and lets you pin its directory to another account.' },
        'accounts-round9-android': { nm: 'Account groups and bands on Android', sig: 'phone@24,24,44 coin@24,26,13', why: 'Brings account groups, pins, the default account and the account band to the Android app.' },
      } },
    'principles-round2': { nm: 'The CLAUDE.md audit, round two', at: at(-8, 10), sig: 'balance@24,24,44', why: 'The second round of fixes from auditing the engine against CLAUDE.md: the model now decides about failing tasks, parks, gaps and reviews.',
      parts: {
        'ladder-and-parks': { why: 'A failing task is judged again on every try: the orchestrator picks the next attempt, and only the planner can give up on it.', nm: 'A failing task is judged every try', sig: 'ladder@24,24,44' },
        'task-parks': { why: 'A parked task holds up only itself, the planner releases it by name, and a step’s faults are reported to whatever called it.', nm: 'One task’s park holds only it', sig: 'anchor@24,24,44' },
        'nothing-repo-specific': { why: 'Release steps become one generic command kind, so Orrery’s own pin, update and host switch live in its project config and not in the engine.', nm: 'Release steps name no one repository', sig: 'scrollO@24,24,44 cross@25,22,13' },
        'gaps-and-review': { why: 'A gap round reruns the reviews it holds, a judge decides what counts as green, and stopping one review no longer pauses the epic.', nm: 'Gap rounds rerun the reviews held', sig: 'ouroboros@24,24,44 eye@24,24,21' },
        'reviewers-no-repository': { why: 'The engine’s default reviewers stop naming any repository, and Orrery’s test-cost review becomes its own reviewer in its project config.', nm: 'Default reviewers name no one repository', sig: 'eye@24,24,44' },
      } },
    'keep-all-output': { nm: 'Every step’s and call’s output is kept', at: at(-14, 10), sig: 'urn@24,25,42', why: 'Keeps the output of every step and every LLM call, so any failure can be read after it happened.' },
  };
  // The brainstorm: three designs whose conversation let them go, waiting to be plucked. Invented.
  W.LOOSE = [
    { id: 'usage-dashboard', nm: 'A dashboard of Claude Code usage', at: at(-14, -2), sig: 'dial@24,26,44', why: 'A dashboard of Claude Code token use by project and by day, to show where a week’s budget went.', inv: true },
    { id: 'spend-per-epic', nm: 'What each finished epic cost', at: at(-9, -2), sig: 'flask@24,24,44 coin@24,32,14', why: 'Shows what each finished epic cost in tokens and dollars, so expensive kinds of work can be spotted.', inv: true },
    { id: 'limit-forecast', nm: 'When each account hits its limit', at: at(-4, -2), sig: 'hourglass@21,26,36 spark@39,9,14', why: 'Estimates when each account will reach its limit at the current rate, so a large batch isn’t started on an account that can’t finish it.', inv: true },
  ];
  // Titles for every other design and part of this project (the ones that stand only at scale, in the replay of the
  // contract stage, or in a list), and for the earlier epics. A design of one contract shares its title with its part.
  W.TITLES = {
    'engine-stalls': 'Epics never stall in silence', 'hosts-cutover': 'The controller runs on ultraviolet', 'orrery-node-agent': 'Any host runs an Orrery agent',
    'orrery-remote-host': 'Work runs on another machine’s agent', 'orrery-default-host': 'Work runs on my default host', 'controller-to-ultraviolet': 'Ultraviolet runs the controller; others, agents',
    'hosts-web': 'The web draws every host', 'hosts-android': 'The Android app draws every host', 'inbox-steady': 'The inbox holds its rows still',
    'release-recovery': 'A stopped release goes back to planning', 'wait-choices': 'A choice to wait is carried out', 'round8-server-gaps': 'The server sends what round 8 draws',
    'round8-design-records': 'A design records each moment', 'round8-question-threads': 'Question threads can be asked back', 'round8-steelman-records': 'Steelman findings are served whole',
    'round8-contract-fields': 'Contracts carry why they start after', 'round8-epics-notices-activity': 'Epics say the version they released', 'round8-server-rest': 'Three round 8 facts left out',
    'orrery-epic-base': 'An epic starts at confirmed main', 'orrery-escalation': 'Questions climb a chain of answerers', 'orrery-project-release': 'A project defines its release once',
    'orrery-round6-followups': 'Round 6’s loose ends are closed', 'orrery-task-branches': 'Each implementer works on its branch', 'orrery-planner-graph': 'The planner returns a graph of tasks',
    'orrery-planner-summary': 'The planner reads its epic’s summary', 'orrery-conversation-fields': 'Tool lines show what they changed', 'orrery-design-stage': 'An epic designs its interfaces first',
    'orrery-pane-transcript': 'Pane state comes from Claude’s transcript', 'inbox-tidies-itself': 'The inbox archives what is finished', 'inbox-closure-check': 'A closure check archives closed conversations',
    'orrery-readable-pages': 'Readable text, meters and epic pages', 'orrery-legible-epics': 'Epics say what they change', 'orrery-store-read-path': 'Phone and web stay quick during writes',
    'orrery-first-class-hosts': 'Sessions run on any machine', 'orrery-engine-host-seam': 'The engine reaches hosts by one interface', 'orrery-host-surfaces': 'Panes, notices and status know hosts',
    'orrery-host-relay': 'Any host’s CLI reaches the controller', 'orrery-host-ui': 'Drawings for where everything runs', 'inbox-conversation-states': 'Conversations have two final states',
    'inbox-places-web': 'The web inbox draws conversations once', 'inbox-places-android': 'Android’s inbox draws conversations once', 'llm-accounts': 'Orrery stores LLM accounts and routes',
    'llm-ledger': 'A ledger of every LLM request', 'orrery-evidence-gatherer': 'One gatherer collects every epic’s evidence', 'no-release-slots': 'Clean epics release without a slot',
    'steerer-amends': 'The steering conversation may amend conclusions', 'epic-base-at-start': 'An epic starts from newest main', 'sync-fail-replans': 'A failed sync wakes the planner',
    'llm-limits': 'Idle accounts are probed for limits', 'llm-accounts-ui': 'The accounts and routes page', 'llm-inbox-band': 'The inbox shows my accounts’ limits',
    'llm-gateway': 'Orrery’s gateway carries Claude traffic', 'llm-session-usage': 'Conversations and epics show their spend', 'llm-cutover': 'Claude Code talks to Orrery’s gateway',
    'orrery-engine-parity': 'Failing tasks routed as gambit did', 'orrery-design-record': 'A design holds contracts in order', 'orrery-stage-tools': 'The contract stage through Orrery’s tools',
    'orrery-stage-web-tree': 'Designs and contracts in the web tree', 'orrery-stage-android-tree': 'Designs and contracts in Android’s tree', 'orrery-stage-records': 'The server keeps round 8’s records',
    'retire-gambit-orrery': 'Orrery names nothing of gambit', 'orrery-stage-web-held': 'The web’s held card for work', 'orrery-stage-android-held': 'Android’s phone sheet for held work',
    'orrery-stage-web-pages': 'Design and contract pages on web', 'retire-gambit-nix': 'nix-config no longer installs gambit', 'orrery-stage-android-pages': 'Design and contract pages on Android',
    'orrery-rise-bolder': 'A held card rises bolder', 'steelman-gates': 'Accept past open steelman items',
    'orrery-answer-options': 'Answer a question by its options', 'orrery-call-status': 'A tool run’s dots show outcomes', 'orrery-chat-history': 'Conversations you can scroll back through',
    'orrery-client-facts': 'Notices that collect; answers by name', 'orrery-compose-newline': 'Line breaks in web reply boxes', 'orrery-contract-lint': 'Refuse contract wording that strands epics',
    'orrery-conversation-controls': 'Escape interrupts; queued messages come back', 'orrery-conversation-look': 'Conversations read with round 5’s hierarchy', 'orrery-conversation-model': 'A conversation shows what is happening',
    'orrery-decline': 'Decline a question, end the turn', 'orrery-design-language': 'One design language, web and Android', 'orrery-engine-fixes': 'Fixes for the engine’s day-one bugs',
    'orrery-epic-cards': 'An epic is a live card', 'orrery-epic-kick': 'Kick an idle epic awake', 'orrery-epic-reads': 'A director reads epics by part',
    'orrery-events-arrive': 'Events reach the model truthfully', 'orrery-evidence-judged': 'Agreement on how evidence is judged', 'orrery-flow-push': 'Nothing in Orrery runs on timers',
    'orrery-implementer-told': 'Implementers get the task and rules', 'orrery-inbox-strip': 'The inbox gets out of the way', 'orrery-judge-history': 'A judge sees the earlier evidence',
    'orrery-list-hygiene': 'Archive and age out list rows', 'orrery-loose-ends': 'Park retries rerun; nothing repeats', 'orrery-new-session': 'Start a session from the web',
    'orrery-no-sleeps': 'No Orrery test ever sleeps', 'orrery-no-stalls': 'No epic stalls on a gap', 'orrery-no-step-wait': 'Nothing waits on a step',
    'orrery-not-now-2': 'Put a question off, anywhere', 'orrery-notices-usable-2': 'Notifications that inform, not take over', 'orrery-one-steerer': 'Every epic has one steering conversation',
    'orrery-orchestrator-decides': 'Each orchestrator decides and moves on', 'orrery-outside-controls': 'Cancel crons and hold release slots', 'orrery-pane-archive': 'Pane conversations can be archived',
    'orrery-prompts-tightened': 'Tighter prompts for planner and reviewers',
  };
  // ---- clusters. Pieces that stand near each other form one: a tint and a border in the field, named by a small
  // model from what the pieces share. These are the names it gave (invented here): `of` is the conversations and
  // unattached designs gathered, and a gathering takes the name of the largest of these that it holds.
  W.CLUSTER_HUES = ['#6fb8ad', '#9d8fd6', '#6f9fd8', '#c58aa6', '#8fae6b', '#5fb0c9'];
  W.CLUSTERS = [
    { of: ['7c0c46d4', 'usage-dashboard', 'spend-per-epic', 'limit-forecast'], name: 'Accounts & spend', hue: '#8fae6b' },
    { of: ['7c0c46d4', 'spend-per-epic', 'limit-forecast'], name: 'Accounts & spend', hue: '#8fae6b' },
    { of: ['d8cfd49a', '00e75975'], name: 'Host fleet', hue: '#6f9fd8' },
    { of: ['90a9dad7', 'd2d313db'], name: 'Engine upkeep', hue: '#9d8fd6' },
    { of: ['9690a70c', '55642ea1'], name: 'Inbox & usability', hue: '#c58aa6' },
    { of: ['9690a70c', '55642ea1', '712d8a34'], name: 'Inbox & notices', hue: '#c58aa6' },
    { of: ['9690a70c', '55642ea1', '2b205aae'], name: 'Interface polish', hue: '#c58aa6' },
    { of: ['2b205aae', '712d8a34'], name: 'Sessions & notices', hue: '#5fb0c9' },
    { of: ['9690a70c', '55642ea1', '712d8a34', '2b205aae'], name: 'Interface polish', hue: '#c58aa6' },
  ];
  // What Reorganize proposes: pieces to move so that a concept stands together, each with one line of reason.
  // Nothing moves until he accepts it.
  W.REORG = [
    { id: 'fleet', name: 'Host fleet', why: 'The event protocol is host-side work, like hosts pushing their state and host capacity.', moves: { af02aac3: at(18, -2), 'fleet-events': at(18, 1) } },
    { id: 'polish', name: 'Interface polish', why: 'Round 11’s redesign affects the same pages as the inbox and usability work.', moves: { '2b205aae': at(2, 10) } },
  ];

  // ---- a replay: the contract stage as it stood on 23 Nov, after v0.86.176. Twelve contracts and their start
  // order are real (start-order.md). Which were reacting at that moment is worked out from the release order.
  // Each part's title is in W.TITLES.
  W.STAGE = {
    id: 'orrery-contract-stage', conv: '2519979f', nm: 'The contract stage runs in Orrery', at: at(-8, 25), sig: 'scroll@24,24,44', why: 'Moves the contract stage from gambit into Orrery as 12 contracts covering the server, the web and Android, so gambit can be retired.',
    parts: [
      { id: 'orrery-engine-parity', why: 'Routes a failing task the way gambit did: the orchestrator’s attempt writes, a task splits once, and a test runner runs.', after: [], st: 'gold', tag: 'v0.86.171', sig: 'furnace@24,26,38 balance@40,9,16' },
      { id: 'orrery-design-record', why: 'Adds the design as a record that holds its contracts and their start order, so an epic waits for the ones it starts after.', after: [], st: 'gold', tag: 'v0.86.173', sig: 'book@24,24,44' },
      { id: 'orrery-stage-tools', why: 'Lets any conversation run the contract stage with Orrery’s own tools, records and rules, without gambit.', after: ['orrery-engine-parity', 'orrery-design-record'], st: 'gold', tag: 'v0.86.176', sig: 'key@24,24,42' },
      { id: 'orrery-stage-web-tree', why: 'The web’s inbox tree shows designs with their contracts and epics, and a conversation’s title names its work.', after: ['orrery-design-record'], st: 'gold', tag: 'v0.86.174', sig: 'window@24,24,44 tree@24,29,20' },
      { id: 'orrery-stage-android-tree', why: 'The Android inbox tree shows designs with their contracts and epics, and a conversation’s title names its work.', after: ['orrery-design-record'], st: 'gold', tag: 'v0.86.175', sig: 'phone@24,24,44 tree@24,26,17' },
      { id: 'orrery-stage-records', why: 'The server stores every record that round 8’s drawings of the contract stage need.', after: ['orrery-stage-tools'], st: 'quick', prog: 3, of: 6, tasks: [5, 9], holder: 'implementer', step: 'writing the record of a dismissed question', age: 2, sig: 'scroll@24,24,44' },
      { id: 'retire-gambit-orrery', why: 'Removes every place Orrery reads or names gambit, so the two are no longer tied.', after: ['orrery-stage-tools'], st: 'quick', prog: 1, of: 4, tasks: [7, 7], holder: 'reviewer', step: 'reviewing the whole change, first round', age: 14, sig: 'helm@24,24,42 cross@24,30,13' },
      { id: 'orrery-stage-web-held', why: 'The web opens a design, contract or epic in round 8’s held layout, with its colour, fold-back and motion.', after: ['orrery-stage-web-tree'], st: 'quick', prog: 4, of: 5, tasks: [6, 6], holder: 'judge', step: 'judging requirement 5 against its capture', age: 0, sig: 'window@24,24,44 arrowUp@24,29,16' },
      { id: 'orrery-stage-android-held', why: 'The Android app opens a design, contract or epic as round 8’s phone sheet, with its bracket and motion.', after: ['orrery-stage-android-tree'], st: 'quick', prog: 2, of: 5, tasks: [4, 8], holder: '', step: '', age: 36, sig: 'phone@24,24,44 arrowUp@24,26,15' },
      { id: 'orrery-stage-web-pages', why: 'The web draws the design and contract pages, question threads and work by requirement as round 8 drew them.', after: ['orrery-stage-records', 'orrery-stage-web-held'], st: 'lead', queued: 2, sig: 'window@24,24,44 scrollO@24,29,17' },
      { id: 'retire-gambit-nix', why: 'Removes gambit from nix-config while every Orrery step keeps running.', after: ['retire-gambit-orrery'], st: 'lead', sig: 'helm@24,26,36 drop@40,9,13' },
      { id: 'orrery-stage-android-pages', why: 'The Android app draws the design and contract pages, question threads and work by requirement as round 8 drew them.', after: ['orrery-stage-records', 'orrery-stage-android-held'], st: 'lead', queued: 3, sig: 'phone@24,24,44 scrollO@24,26,15' },
    ],
  };

  // ---- a replay: round 9 as it was proposed on 26 Nov. Four contracts, proposed together and accepted 82 seconds
  // after the link. An ordinary proposal: accepting it starts all four, in start order. `card` gives each part the
  // few plain criteria its proposal card leads with, reworded from its real contract; `plate` names its picture.
  W.ACCEPT = {
    design: 'accounts-round9', when: 'Nov 26',
    card: {
      'accounts-pins': ['Accounts sit in groups, with one default', 'A directory can be pinned to one account', 'Billed seats are counted in dollars'],
      'accounts-round9-web-inbox': ['The inbox shows a band for each account group', 'The band opens a popover of that group’s accounts', 'An accounts page lists them by group, with pins'],
      'accounts-round9-web-head': ['2 host meters at the head: load and memory', 'The account it spends from, with its group', 'Click the account to pin the directory elsewhere'],
      'accounts-round9-android': ['Groups, pins and the default, as on the web', 'The account band at the top of the inbox', 'No host meters on the phone'],
    },
  };
  // A live check fails after release: one part of a finished design tarnishes. Invented.
  W.TARNISH = { part: 'evidence-shared-captures', holder: 'planner', step: 'reading the failed check to plan a fix', tasks: [0, 0], prog: 2, of: 3, age: 1, failed: 'A live check failed: one commit was built twice, for two briefs.' };

  // Where the conversations sit when the field is drawn at scale (the owner's gesture, invented): he has gathered
  // them by what they are about. `of` is the conversations of each gathering, `at` its middle, and `name` what a
  // model called the cluster that formed there. `seats` are the places within a gathering, in order.
  W.SCALE = {
    shelf: 1000, seats: [[0, -5], [-7, 0], [7, 0], [-4, 6], [5, 6], [0, 1], [-11, 6], [12, 6], [0, 11]],
    groups: [
      { name: 'Accounts & spend', at: [-40, -18], of: ['7c0c46d4', '69e681da', '18edd792', 'x1'] },
      { name: 'The contract stage', at: [0, -19], of: ['2519979f', '90a9dad7', '7a4e317b'] },
      { name: 'Host fleet', at: [40, -24], of: ['d8cfd49a', 'af02aac3', '00e75975', 'd2d313db', 'x0'] },
      { name: 'Engine upkeep', at: [-40, 18], of: ['7261b7b5', '24432957', '9301dfd1'] },
      { name: 'Inbox & interface', at: [0, 20], of: ['9690a70c', '55642ea1', '712d8a34', '2b205aae', '19dafb0e', '08600410', 'e9842b09', '2972ecd1', 'x2'] },
      { name: 'Planner & epics', at: [42, 20], of: ['cd606ad0', '7356bf8e', 'cfe64ee3', '1c61d239', '87ead6aa', 'd9ae88d9'] },
    ],
  };

  // ---- the projects, and the account this directory is pinned to. The account's name and figures are invented.
  // The projects: this one first. name is the directory's name; line is what it is in one line, for the closed
  // card; desc in a sentence or two. For the others, the descriptions, counts ([building, ready, needs you]) and
  // minimaps (blobs [x, y, rx, ry, hue] and dots [x, y, kind: b building, w needs you, c a conversation] on a 100 by
  // 66 sheet) are invented.
  W.PROJECTS = [
    { name: 'orrery', path: '~/Personal/orrery', line: 'Runs conversations and epics across machines', desc: 'Runs your conversations, contracts and epics across your machines, and shows where each one stands.' },
    { name: 'nix-config', path: '~/nix-config', desc: 'The NixOS configuration of every machine, including how Orrery is installed on each.', count: [0, 1, 0], map: [[30, 30, 22, 15, '#74c7ec'], [70, 40, 18, 13, '#f9e2af']], dots: [[28, 28, 'c'], [68, 42, 'c'], [38, 36, 'c']] },
    { name: 'gambit', path: '~/Personal/gambit', desc: 'The contract and epic skills that Orrery is taking over, kept until the last of them is retired.', count: [0, 0, 0], map: [[50, 33, 26, 16, '#cba6f7']], dots: [[46, 30, 'c'], [58, 38, 'c']] },
    { name: 'Hookshot', path: '~/Personal/Hookshot', desc: 'A project of its own, with two conversations and one epic building.', count: [1, 0, 0], map: [[36, 26, 20, 14, '#a6e3a1'], [66, 44, 16, 12, '#f5c2e7']], dots: [[34, 24, 'c'], [64, 46, 'c'], [44, 30, 'b']] },
    { name: 'mirror', path: '~/Personal/mirror', desc: 'A service that runs on gnomon. One part of it needs you.', count: [0, 0, 1], map: [[52, 34, 24, 15, '#f2cdcd']], dots: [[48, 30, 'c'], [60, 40, 'w']] },
  ];
  W.ACCOUNT = { name: 'personal-1', group: 'Personal', hue: '#cba6f7', g: [['5h', 62], ['7d', 41], ['Fable', 23]] };
  // ---- a conversation's own figures, for the account band at its head: why it has this account (default, or the
  // prefix a pin names), its context as tokens of its window, and what it has used. Invented. `doing` is what a
  // working conversation is doing now; `runs` what runs under it.
  W.HEADS = {
    d8cfd49a: { why: 'default', ctx: [612000, 1000000], usage: '4.2M tokens', doing: 'waiting on a sub-agent', runs: [{ who: 'fable-start-deadlock', what: 'Fable weighs orreryd start deadlock', clock: '1m 04s' }] },
    '2b205aae': { why: '~/Personal/orrery', ctx: [842000, 1000000], usage: '11.6M tokens' },
    '': { why: 'default', ctx: [152000, 1000000], usage: '0.9M tokens' },
  };
  // ---- a question a conversation asks in its own transcript. Venus's is real (whether gate boxes run spot or on
  // demand was open on Nov 24); the options' words are invented.
  W.ASKS = { '55642ea1': [{ k: 'day', text: 'Tuesday, Nov 24' }, { k: 'ask', t: '09:12', q: 'Gate boxes: spot, or on demand?', inv: true, options: [['Spot', 'Cheaper. A gate run can be cut off and has to start again.'], ['On demand', 'Never cut off. About three times the price.']] }] };

  // ---- the rare thing that needs him: an act that cannot be undone, which is his call and no one else's. In the
  // everyday field there is none. The scene #needs stands one up (invented, after what happened on Dec 1): the part
  // is built and proven, and its release needs a host switched by hand. `as` is how the part stands while it asks.
  W.NEEDS = { part: 'fleet-skew-engine', q: 'Switch vermissian by hand?', sub: 'The release can’t update it. Switching interrupts 3 conversations.',
    as: { prog: 5, of: 5, tasks: [12, 12], holder: 'release', age: 6 },
    // what each choice sets the part doing once he has picked
    then: [{ step: 'switching vermissian, then tagging the release' }, { step: 'waiting for vermissian’s 3 conversations to finish' }],
    // what its conversation says while it asks
    talk: [{ who: 'you', text: 'Where are we?', inv: true }, { who: 'it', text: '{fleet-skew-engine} is built and all 5 requirements are proven. Its release can’t update vermissian, which is 2 versions behind. Switching it by hand interrupts 3 conversations, so that one is your call.', inv: true }] };
  // ---- what changed since he last looked, oldest first. The events are real (1 Dec); when he last looked is not.
  W.SINCE = {
    when: 'yesterday, 21:40',
    events: [
      { id: 'hosts-push', say: '{hosts-push} is done: its last part landed as v0.86.276.' },
      { id: 'fleet-skew-engine', say: '{fleet-skew-engine} started. Its planner got stuck once and {d8cfd49a} restarted it.' },
      { id: '712d8a34', say: '{712d8a34} couldn’t start: vermissian didn’t respond.' },
      { id: 'fleet-events', say: '{af02aac3} wrote down three approaches for {fleet-events}.' },
    ],
  };

  // ---- an opened part. The four answers, then the contract's sentences, its picture and its proofs. {steers} is
  // the code of whichever conversation directs the design today.
  W.WORK = {
    // Sentences reword its real intent, less what its title and description already say; proofs are its real R1 to R5.
    'fleet-skew-engine': {
      next: 'T2 to T12, then the gates, a judge for each of R1 to R5, review, and release.',
      brings: 'A release that needs a manual host switch.', bringsInv: true,
      // real: its first three planner turns and the twelve tasks the third one planned
      turns: [[1, 'failed', 'the host vermissian went away during the turn'], [2, 'stopped', 'stopped by its conversation'], [3, 'planned', '12 tasks, starting with a design task']],
      tasks: ['Host-call drive seam', 'Carry a flow action’s host work as a drive', 'Read stranded tasks and start held epics off the pass', 'Read wait refs and drive amendments off the pass', 'Pass the builder as a drive', 'Keeper sends a behind host only its UpdateOrrery',
        'A host call waits on its host’s readiness with no timer', 'Release reads a controller step’s candidate on the controller and lands a protocol raise', 'Agent declines Work it cannot read and keeps its stream', 'Raise FleetProtocolVersion to 2 and tie it to the wire',
        'Guard every pass path against a host call, wired as orreryd runs', 'docs/contract.md: host drives, protocol skew and the protocol version'],
      says: [
        'A host that’s behind gets its update and nothing else. The release updates it, and no one switches it manually.',
        'A host that’s handed work it can’t read says so, and keeps listening.',
      ],
      why: 'On Dec 1, one stale host blocked every epic for 40 minutes, until you switched the hosts manually.',
      plate: 'behaviour',
      ask: {
        q: 'Switch vermissian by hand?',
        a: { when: 'What the release needs', what: 'vermissian on the new protocol' },
        b: { when: 'Why it can’t do it itself', what: 'vermissian is 2 versions behind' },
        choices: [
          { act: 'Switch it now', then: 'Its 3 conversations are interrupted and resume after. The release goes on.', done: 'Switching vermissian now. The release goes on once it’s back.' },
          { act: 'Switch when it’s idle', then: 'Nothing is interrupted. The release waits for its 3 conversations to finish.', done: 'The release waits for vermissian’s 3 conversations, then switches it.' },
        ],
        rec: ['Recommended: now.', 'The conversations resume on their own, and the fix has been waiting since Dec 1.'],
      },
      proofs: [
        { pic: 'three', say: '3 hosts fail; every other epic keeps moving' },
        { pic: 'update', say: 'A host that’s behind gets only its update' },
        { pic: 'decline', say: 'Work it can’t read is declined, and it keeps listening' },
        { pic: 'version', say: 'The protocol number changes when the wire does' },
        { pic: 'doc', say: 'It’s written in docs/contract.md' },
      ],
    },
    // web-head. Real: starts after web-inbox; R1 says "load and memory". Invented: the plain rewording.
    'accounts-round9-web-head': {
      next: 'It starts when the inbox band lands.',
      says: [
        'At the top of every conversation you see the machine it runs on and 2 of its meters: load and memory.',
        'Below that is the account it spends from: the group, how loaded it is, and why that account was picked.',
        'Click the account to pin the directory to another one. Undo puts it back.',
        'Usage is shown in tokens or billed dollars, never list price.',
      ],
      why: 'You see what a conversation runs on and spends from in the place you’re already looking, and move it with one click.',
      plate: 'head',
      proofs: [
        { pic: 'meters', say: 'Load and memory for its own machine' },
        { pic: 'acct', say: 'Account, group, load and why' },
        { pic: 'fallback', say: 'A limited account shows where its work went' },
        { pic: 'pinundo', say: 'Pin a directory; Undo puts it back' },
        { pic: 'noread', say: 'A host it can’t read shows its name, never 0%' },
        { pic: 'money', say: 'Tokens or billed dollars, never list price' },
      ],
    },
  };

  // ---- what he types when he creates something from empty field (invented), and what a model drafts from it: a
  // title and a description. Nothing is created without both. TYPED is a design asked of the nearest conversation;
  // TYPED_CONV is a new conversation.
  W.TYPED = { text: 'Host meters on every conversation', nm: 'Host meters on every conversation head', sig: 'towerO@20,27,38 marks4@40,12,15',
    why: 'Adds the host’s load and memory meters to the top of every conversation, so you can see when its machine is the reason it is slow.' };
  W.TYPED_CONV = { text: 'Why are gate runs slow on vermissian', title: 'Why gate runs are slow on vermissian',
    now: 'A conversation to find out why gate runs take longer on vermissian than on the other hosts, before more gates are moved there.' };
})();
