// Round 11, "blueprint": what each design's blueprints show. W.BP[design] = { sheets, pins, iface, caps, steps,
// unchecked, strayed, record }. Also here: W.SHORT, W.FIELDS and W.MOMENTS.
//   sheets  one artifact each. kind picks the drawing; live says a capture of this kind exists in the project, so
//           the sheet is built; side marks a side effect; how says what a measure measures; restyled is the
//           capture at which a part changed its style files and left its outline as it was. A region is [key,
//           …where, what, { by, at, gone, same, wont, varies, drawn, merged, check }]: by is the epic (or epics)
//           that change it, at which of that epic's own captures first shows the change (1 is its first). A
//           sheet's did gives, for each epic, one sentence of what it does there ('do|did the thing'). wont is why a thing won't be built, check how that is checked, unck that nothing
//           can check it.
//   pins    { n, sheet, at: [x, y], say, part, req, big, v: [[capture, verdict]] }.
//   iface   the interface epics: what they change is a skeleton, an outline for a later epic to fill.
//   caps    the series: the base, then each passed batch and each landing, in the order they happened. k is base, batch, land, gap
//           (no capture was kept) or recut (the capture command changed; earlier steps do not compare).
//   steps   for each epic, one sentence of what it will do and one of what it did. In the product a model writes
//           the second from the landing's diff.
//   unchecked  what no capture checks, for the record.
//   A sheet may carry check: what its drafter's own picture showed a judge, and what was changed.
// Real: the three Orrery designs, their parts, start order, tags and requirements; what a planet is in Common
// Frame's code and which figures its flight profile reports; how Savecraft links a machine. Invented, marked †
// where drawn: batch counts and dates after Dec 3, verdicts, what strayed, the log line, the terminal screen, wire
// names, the planet, every measured figure, and the flaw.
(() => {
  const { W, B } = window;
  const { lab, val, bar, blk, dot, btn, line } = B.h;
  const HEAD = 'accounts-round9-web-head', INBOX = 'accounts-round9-web-inbox', PINS = 'accounts-pins', DROID = 'accounts-round9-android';
  const meter = (n, p, t) => `${lab(n)}${bar(p)}${val(t)}`;
  const win = (n, k, t) => `${lab(n)}${blk(k)}${val(t)}`;

  const round9 = {
    sheets: [
      { id: 'head', did: { [HEAD]: 'add|added the 4 meters and the account band' }, kind: 'web', nm: 'A conversation’s header, on the web', live: true, h: 262,
        revs: ['as first drawn, with 2 meters', 'Building 4 meters: cpu, memory, disk and net. Pin 1 changed its words.'],
        regions: rev => [
          ['title', 20, 16, 566, 44, `${dot()}${lab('Mars')}${val('Android bugs and the host fleet')}`, { same: true }],
          ['title.context', 592, 16, 178, 44, `${lab('context')}${blk(6)}${val('61%')}`, { gone: 'moves into the account band', by: [HEAD], at: 3 }],
          ['title.buttons', 776, 16, 104, 44, `${btn('Find')}${btn('More')}`, { same: true }],
          ['machine.host', 20, 68, 196, 42, `${lab('machine')}${val('ultraviolet')}`, { by: [HEAD], at: 1 }],
          ...(rev > 1
            ? [['machine.cpu', 222, 68, 160, 42, meter('cpu', 18, '8%'), { by: [HEAD], at: 1 }], ['machine.memory', 388, 68, 170, 42, meter('memory', 34, '27%'), { by: [HEAD], at: 1 }],
              ['machine.disk', 564, 68, 152, 42, meter('disk', 40, '34%'), { by: [HEAD], at: 3 }], ['machine.net', 722, 68, 158, 42, meter('net', 12, '0.4 MB/s'), { by: [HEAD], at: 3 }]]
            : [['machine.load', 222, 68, 160, 42, meter('load', 18, '8%'), { by: [HEAD], at: 1 }], ['machine.memory', 388, 68, 170, 42, meter('memory', 34, '27%'), { by: [HEAD], at: 1 }]]),
          ['account.who', 20, 118, 196, 42, `${lab('account')}${dot()}${val('personal-1')}`, { by: [HEAD], at: 1 }],
          ['account.windows', 222, 118, 336, 42, `${win('5h', 6, '62%')}${win('7d', 4, '41%')}`, { by: [HEAD], at: 3 }],
          ['account.why', 564, 118, 92, 42, val('default'), { by: [HEAD], at: 3 }],
          ['account.context', 662, 118, 122, 42, `${lab('context')}${val('61%')}`, { by: [HEAD], at: 3 }],
          ['account.usage', 790, 118, 90, 42, val('4.2M tokens'), { by: [HEAD], at: 3 }],
          ['account.price', 662, 166, 218, 30, val('$ list price'), { wont: 'list price, anywhere', check: 'checked: the words are in no captured state' }],
          ['said', 20, 168, 600, 28, `${line(46)}${line(24)}`, { same: true }],
        ] },
      { id: 'phone', did: { [DROID]: 'bring|brought the account band to the phone' }, kind: 'phone', nm: 'A conversation’s header, on the phone', live: false, h: 296, frame: [300, 10, 300, 276],
        regions: () => [
          ['title', 310, 22, 280, 40, `${dot()}${lab('Mars')}${val('Android bugs and the…')}`, { same: true }],
          ['machine', 310, 68, 280, 40, `${lab('machine')}${bar(20)}${bar(34)}`, { wont: 'the machine’s meters. The phone keeps them hidden, as today.', unck: true, check: 'unchecked: nothing captures a phone screen yet' }],
          ['account.who', 310, 114, 280, 32, `${dot()}${val('personal-1')}${lab('default')}`, { by: [DROID], at: 1 }],
          ['account.windows', 310, 150, 280, 32, `${win('5h', 6, '62%')}${win('7d', 4, '41%')}`, { by: [DROID], at: 1 }],
          ['account.context', 310, 186, 280, 32, `${lab('context')}${val('61%')}${val('4.2M tokens')}`, { by: [DROID], at: 1 }],
          ['said', 310, 226, 280, 50, `${line(70)}${line(40)}`, { same: true }],
        ] },
      { id: 'accounts', did: { [INBOX]: 'add|added a band for each group, and the page', [HEAD]: 'show|showed the directory’s pin on its account' }, kind: 'web', nm: 'Inbox bands and the accounts page', live: true, h: 236, restyled: { part: HEAD, at: 3 },
        regions: () => [
          ['inbox.title', 20, 14, 270, 28, val('Inbox'), { same: true }],
          ['inbox.band.personal', 20, 46, 270, 34, `${lab('personal')}${win('5h', 6, '62%')}`, { by: [INBOX], at: 1 }],
          ['inbox.band.work', 20, 84, 270, 34, `${lab('work')}${val('$12.40 today')}`, { by: [INBOX], at: 1 }],
          ['inbox.rows', 20, 124, 270, 96, `${line(80)}${line(55)}${line(72)}`, { same: true }],
          ['page.title', 320, 14, 560, 28, val('Accounts'), { by: [INBOX], at: 1 }],
          ['page.group.personal', 320, 46, 560, 26, `${lab('personal')}${lab('the default group')}`, { by: [INBOX], at: 1 }],
          ['page.account.1', 320, 76, 396, 32, `${dot()}${val('personal-1')}${win('5h', 6, '62%')}${lab('default')}`, { by: [INBOX], at: 2 }],
          ['page.account.1.pin', 722, 76, 158, 32, val('~/Personal/orrery'), { by: [INBOX, HEAD], at: [2, 3] }],
          ['page.account.2', 320, 112, 560, 32, `${dot()}${val('personal-2')}${win('5h', 2, '18%')}`, { by: [INBOX], at: 2 }],
          ['page.group.work', 320, 152, 560, 26, `${lab('work')}${lab('billed')}`, { by: [INBOX], at: 2 }],
          ['page.account.3', 320, 182, 560, 32, `${dot()}${val('team-seat')}${val('$84.10 billed in 7 days')}`, { by: [INBOX], at: 2 }],
        ] },
      { id: 'store', did: { [PINS]: 'add|added groups, seats and directory pins' }, kind: 'schema', nm: 'What Orrery stores about accounts', live: true, h: 300, tw: 620,
        lines: () => [
          ['', 'the store’s schema', { head: true }],
          ['accounts', 'table accounts', { same: true }], ['accounts.id', '  id, name, kind', { same: true }],
          ['accounts.seat', '  seat          subscription | billed', { by: [PINS], at: 1 }], ['accounts.group', '  group_id      → account_groups.id', { by: [PINS], at: 1 }],
          ['groups', 'table account_groups', { by: [PINS], at: 1 }], ['groups.cols', '  id, name, default_account', { by: [PINS], at: 1 }],
          ['pins', 'table directory_pins', { by: [PINS], at: 2 }], ['pins.cols', '  prefix, account_id, pinned_at', { by: [PINS], at: 2 }],
          ['sessions', 'table sessions', { same: true }], ['sessions.cols', '  id, directory, host, started_at', { same: true }],
        ] },
      { id: 'log', did: { [PINS]: 'add|added the account, and why, to each line' }, kind: 'cli', nm: 'What serve logs for a request', side: true, live: true, inv: true, h: 220, tw: 700,
        lines: () => [
          ['', 'serve’s log, one request', { head: true }],
          ['line', 'request dir=~/Personal/orrery model=fable-5.2', { same: true }],
          ['line.account', '        account=personal-1 why=default', { by: [PINS], at: 2, note: 'a side effect of routing by directory' }],
          ['line.ms', '        ms=412', { varies: true }],
        ] },
      { id: 'empty', did: { [HEAD]: 'remove|removed the “Start one” button' }, kind: 'web', nm: 'The inbox with nothing in it', side: true, kept: 'empty', live: true, inv: true, h: 230,
        regions: () => [
          ['empty.title', 20, 14, 270, 28, val('Inbox'), { same: true }], ['empty.words', 20, 60, 270, 30, val('No conversations yet'), { same: true }],
          ['empty.start', 20, 96, 110, 34, btn('Start one'), { gone: 'goes', by: [HEAD], at: 1 }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'head', at: [561, 68], say: 'Its own machine’s load and memory', until: 2, big: true, part: HEAD, req: 'R1', seen: 'on its own host and on another', v: [] },
      { n: 1, sheet: 'head', at: [884, 68], say: 'Its own machine’s cpu, memory, disk and net', rev: 2, moved: 2, big: true, part: HEAD, req: 'R1', seen: 'on its own host and on another', v: [[2, 'unsure'], [3, 'holds']] },
      { n: 2, sheet: 'head', at: [219, 118], say: 'The account it spends from, and why', big: true, part: HEAD, req: 'R2', v: [[3, 'holds']] },
      { n: 3, sheet: 'head', at: [770, 118], say: 'The context meter moves down into the account band', part: HEAD, req: 'R2', v: [[3, 'holds']] },
      { n: 4, sheet: 'head', at: [200, 68], say: 'A host that can’t be read shows its name and no meters, never 0%', part: HEAD, req: 'R1', v: [[1, 'fails'], [3, 'holds']] },
      { n: 5, sheet: 'phone', at: [294, 130], say: 'The account band, in three lines', big: true, part: DROID, req: 'R4', v: [[1, 'holds']] },
      { n: 6, sheet: 'accounts', at: [284, 49], say: 'One band for each account group', big: true, part: INBOX, req: 'R1', v: [[2, 'holds']] },
      { n: 7, sheet: 'accounts', at: [874, 79], say: 'A pin shows on the account it points to', part: INBOX, req: 'R5', v: [[2, 'holds']] },
      { n: 8, sheet: 'store', at: [470, 164], say: 'A directory pins to one account', big: true, part: PINS, req: 'R3', v: [[2, 'holds']] },
      { n: 9, sheet: 'store', at: [470, 76], say: 'A billed seat is counted in dollars', part: PINS, req: 'R6', v: [[2, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Before any part', when: 'Nov 26' },
      { k: 'batch', part: PINS, say: 'Account groups: its first batch passed', when: 'Nov 26' }, { k: 'land', part: PINS, say: 'Account groups landed', when: 'Nov 27' },
      { k: 'land', part: DROID, say: 'Android landed, before the inbox band', when: 'Dec 3', inv: true },
      { k: 'batch', part: INBOX, say: 'The inbox band: its first batch passed', when: 'Dec 4', inv: true }, { k: 'land', part: INBOX, say: 'The inbox band landed', when: 'Dec 4', inv: true },
      { k: 'batch', part: HEAD, say: 'The head: its first batch passed', when: 'Dec 5', inv: true }, { k: 'gap', part: HEAD, say: 'The head’s second batch passed. No capture was kept: it went over the size limit', when: 'Dec 5', inv: true },
      { k: 'batch', part: HEAD, say: 'The head: its third batch passed', when: 'Dec 5', inv: true }, { k: 'land', part: HEAD, say: 'The head landed', when: 'Dec 5', inv: true },
    ],
    steps: {
      [PINS]: ['will add 2 tables and a seat kind to the store', 'added 2 tables and a seat kind to the store'],
      [INBOX]: ['will put a band for each group over the inbox', 'banded the inbox by group; pins and seats on a new page'],
      [HEAD]: ['will add the machine’s 4 meters and the account band', 'added the machine’s 4 meters and the account band'],
      [DROID]: ['will show the account band on the phone', 'first to show the account band, on the phone'],
    },
    unchecked: ['Phone screens', 'Timings'],
    strayed: [{ k: 'empty', at: 1, part: HEAD, say: 'The inbox’s empty state lost its “Start one” button' }],
    record: [['Decisions', ['A limited account shows where its work went, and asks you only when its group has no room. You, Nov 26.']],
      ['Start order', ['Account groups first. The inbox band and Android after it. The head after the inbox band.']],
      ['How', ['The two web parts change no server, proto or store file.', 'No new dependency.']]],
  };

  // ---- hosts push their state (real; landed Dec 1). No interface of its own: its blueprints are who calls
  // whom, a fault, a request, command output, a unit file and a code shape.
  const RST = 'host-restart-interrupts', PROTO = 'host-protocol', PANE = 'host-pane-work', ENG = 'host-engine-work', OWEB = 'hosts-offline-web', ODROID = 'hosts-offline-android';
  const hosts = {
    sheets: [
      { id: 'calls', did: { [PROTO]: 'add|added report and take, from the host', [PANE]: 'move|moved pane keys into the inbox', [ENG]: 'move|moved engine work in; pings and direct runs went' }, kind: 'seq', nm: 'Who calls whom, to run work on a host', live: true, h: 348, step: 25, lanes: ['Panes', 'The engine', 'The host’s inbox', 'The host'],
        calls: () => [
          ['old.pane', 0, 3, 'send keys to a pane', { gone: 'goes', by: [PANE], at: 1 }],
          ['old.ping', 1, 3, 'ping, every 5 s', { gone: 'goes', by: [ENG], at: 1 }],
          ['old.run', 1, 3, 'run this step', { gone: 'goes', by: [ENG], at: 2 }],
          ['report', 3, 2, 'report: my sessions and status', { by: [PROTO], at: 1 }],
          ['take', 3, 2, 'take my work', { by: [PROTO], at: 1 }],
          ['leave.pane', 0, 2, 'leave: send to a pane', { by: [PANE], at: 1 }],
          ['leave.step', 1, 2, 'leave: launch, say, stop, git, files, gates', { by: [ENG], at: 1 }],
          ['link', 3, 1, 'dial the session’s link', { by: [ENG], at: 2 }],
          ['result', 3, 2, 'result', { by: [PROTO, ENG], at: [2, 2] }],
          ['wont.link', 1, 3, '', { wont: 'a session link the controller dials', check: 'checked: not seen in the 4 captured runs' }],
        ] },
      { id: 'quiet', did: { [RST]: 'make|made a cut step pick up again', [PROTO]: 'keep|kept every other epic moving', [ENG]: 'mark|marked a host quiet after 60 s unheard' }, kind: 'fault', nm: 'A host goes quiet, then comes back', live: true, ghost: 'drawn', h: 240, cols: 6, lanes: ['The fault', 'ultraviolet', 'The controller', 'A step on it', 'Every other epic'],
        beats: () => [
          ['fault.stop', 0, 2, 3, 'stops answering', { same: true }], ['fault.back', 0, 5, 1, 'answers again', { same: true }],
          ['host.reports', 1, 0, 2, 'reports every few seconds', { by: [PROTO], at: 1 }], ['host.return', 1, 5, 1, 'reports', { by: [PROTO], at: 1 }],
          ['ctl.heard', 2, 0, 2, 'heard 4 s ago', { by: [PROTO], at: 2 }], ['ctl.quiet', 2, 2, 1, '60 s unheard: quiet', { by: [ENG], at: 1 }],
          ['ctl.refuse', 2, 3, 2, 'refuses work for it: “last heard 14:02”', { by: [ENG], at: 1 }], ['ctl.return', 2, 5, 1, 'its return', { by: [ENG], at: 2 }],
          ['step.run', 3, 0, 2, 'running', { same: true }], ['step.cut', 3, 2, 3, 'interrupted, not failed', { by: [RST], at: 1 }], ['step.resume', 3, 5, 1, 'picks up again', { by: [RST], at: 1 }],
          ['rest.frozen', 4, 2, 3, 'frozen: the engine waits on the host', { gone: 'goes', by: [PROTO], at: 2, drawn: true }], ['rest.moves', 4, 0, 6, 'keeps moving', { by: [PROTO], at: 2 }],
        ] },
      { id: 'take', did: { [PROTO]: 'add|added the call a host takes work with', [PANE]: 'add|added pane work to the answer', [ENG]: 'add|added step and attach work' }, kind: 'api', nm: 'A host takes its work', live: true, inv: true, h: 262, tw: 640,
        lines: () => [
          ['', 'the request', { head: true }],
          ['req', 'POST /orrery.fleet.v1.Fleet/Take', { by: [PROTO], at: 1 }], ['req.body', '{ "host": "ultraviolet", "after": 418 }', { by: [PROTO], at: 1 }],
          ['', 'the answer', { head: true }],
          ['work', '{ "work": [', { by: [PROTO], at: 1 }],
          ['work.pane', '    { "id": 419, "kind": "PANE_SEND", "pane": "%12" },', { by: [PANE], at: 1 }],
          ['work.step', '    { "id": 420, "kind": "STEP_LAUNCH", "step": "7b6a…" },', { by: [ENG], at: 1 }],
          ['work.attach', '    { "id": 421, "kind": "ATTACH", "dial": "holder" } ],', { by: [ENG], at: 2 }],
          ['protocol', '  "protocol": 1 }', { by: [PANE, ENG], at: [1, 1], merged: true }],
        ] },
      { id: 'pools', did: { [ENG]: 'say|said when a host was heard, and what waits' }, kind: 'cli', nm: 'What “orrery pools” prints', live: true, h: 240, tw: 700,
        lines: () => [
          ['', '$ orrery pools', { head: true }],
          ['gate', 'gate on vermissian (cap 64)', { same: true }],
          ['gate.heard', '  heard 4 s ago', { by: [ENG], at: 1 }],
          ['gate.1', '  gate-1   admitted   granted … just check-changed 1m', { varies: true }],
          ['gate.2', '  gate-2   awake      free', { same: true }],
          ['gnomon', 'gate on gnomon (cap 16)', { same: true }],
          ['gnomon.ping', '  unreachable: ping timed out', { gone: 'goes', by: [ENG], at: 1 }],
          ['gnomon.quiet', '  quiet since 14:02 · 3 waiting in its inbox', { by: [ENG], at: 1 }],
        ] },
      { id: 'unit', did: { [ENG]: 'drop|dropped --listen from the unit' }, kind: 'config', nm: 'The unit that starts a host', live: true, h: 240, tw: 640,
        lines: () => [
          ['', 'nix/home-manager.nix · orrery-node', { head: true }],
          ['exec', 'ExecStart = orrery node \\', { same: true }], ['controller', '    --controller ultraviolet \\', { same: true }],
          ['relay', '    --relay ultraviolet:7716 \\', { same: true }], ['secret', '    --secret-file /run/secrets/fleet', { same: true }],
          ['listen', '    --listen 0.0.0.0:7717', { gone: 'goes', by: [ENG], at: 2 }],
          ['listen.kept', '    --listen, taken and ignored', { wont: 'a flag kept for old units', check: 'checked: the word is in none of the 4 captured states' }],
        ] },
      { id: 'node', did: { [PROTO]: 'add|added the inbox’s Work, Leave and Take', [ENG]: 'remove|removed Ping, Reach and Listen; added Heard' }, kind: 'code', nm: 'What the node and fleet packages offer', live: true, inv: true, h: 290, tw: 660,
        lines: () => [
          ['', 'package node', { head: true }],
          ['ping', 'func (c *Client) Ping(ctx) error', { gone: 'goes', by: [ENG], at: 1 }], ['reach', 'func (c *Client) Reach(host string) bool', { gone: 'goes', by: [ENG], at: 1 }],
          ['listen', 'func (a *Agent) Listen(addr string) error', { gone: 'goes', by: [ENG], at: 2 }], ['run', 'func (a *Agent) Run(ctx) error', { same: true }],
          ['', 'package fleet', { head: true }],
          ['work', 'type Work struct { ID uint64; Kind Kind }', { by: [PROTO], at: 1 }], ['leave', 'func (i *Inbox) Leave(host string, w Work) error', { by: [PROTO], at: 1 }],
          ['take', 'func (i *Inbox) Take(host string, after uint64) []Work', { by: [PROTO], at: 2 }], ['heard', 'func (i *Inbox) Heard(host string) (time.Time, bool)', { by: [ENG], at: 1 }],
        ] },
      { id: 'hostsphone', did: { [ODROID]: 'say|said when each host was heard, on the phone' }, kind: 'phone', nm: 'Hosts, on the phone', live: false, inv: true, h: 300, frame: [300, 10, 300, 276],
        regions: () => [
          ['title', 310, 22, 280, 40, val('Hosts'), { same: true }],
          ['uv', 310, 68, 280, 40, `${dot()}${val('ultraviolet')}${lab('3 conversations')}`, { same: true }],
          ['uv.heard', 310, 112, 280, 30, val('heard 4 s ago'), { by: [ODROID], at: 1 }],
          ['gn', 310, 150, 280, 40, `${dot()}${val('gnomon')}${lab('1 conversation')}`, { same: true }],
          ['gn.down', 310, 194, 280, 30, val('unreachable'), { gone: 'goes', by: [ODROID], at: 1 }],
          ['gn.quiet', 310, 228, 280, 30, val('quiet since 14:02 · 3 waiting'), { by: [ODROID], at: 1 }],
        ] },
      { id: 'tree', did: { [OWEB]: 'say|said when each host was heard, in the tree' }, kind: 'tui', nm: 'The pane tree, with a quiet host', live: false, inv: true, h: 164, tw: 560,
        lines: () => [
          ['', 'orrery tree', { head: true }],
          ['uv', '▾ ultraviolet            heard 4 s ago', { by: [OWEB], at: 1 }], ['uv.1', '    orrery · Mars          working', { same: true }],
          ['gn', '▾ gnomon                 quiet since 14:02', { by: [OWEB], at: 1 }], ['gn.1', '    hookshot · Vulcan      3 waiting', { by: [OWEB], at: 1 }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'calls', at: [848, 306], say: 'Nothing on the controller calls a host', big: true, part: ENG, req: 'R3', seen: 'by a scan of every package', v: [[3, 'holds']] },
      { n: 2, sheet: 'calls', at: [848, 247], say: 'A host that accepts no connection runs a step end to end', big: true, part: ENG, req: 'R1', v: [[2, 'unsure'], [3, 'holds']] },
      { n: 3, sheet: 'calls', at: [848, 160], say: 'A host reports, and takes its own work', part: PROTO, req: 'R2', v: [[2, 'holds']] },
      { n: 4, sheet: 'quiet', at: [500, 108], say: 'Unheard for 60 s is quiet', big: true, part: ENG, req: 'R2', v: [[3, 'holds']] },
      { n: 5, sheet: 'quiet', at: [740, 108], say: 'Refused work says when the host was last heard', part: ENG, req: 'R2', v: [[3, 'holds']] },
      { n: 6, sheet: 'quiet', at: [884, 196], say: 'Nothing else waits on a quiet host', big: true, part: PROTO, req: 'R4', v: [[2, 'holds']] },
      { n: 7, sheet: 'unit', at: [372, 146], say: 'The unit passes no --listen', big: true, part: ENG, req: 'R3', v: [[3, 'holds']] },
      { n: 8, sheet: 'pools', at: [430, 172], say: 'A quiet host says since when, and what waits', big: true, part: ENG, req: 'R2', v: [[3, 'holds']] },
      { n: 9, sheet: 'take', at: [520, 170], say: 'Engine work rides the same inbox as pane work', big: true, part: ENG, req: 'R1', v: [[3, 'holds']] },
      { n: 11, sheet: 'hostsphone', at: [590, 228], say: 'A quiet host says since when, on the phone', big: true, part: ODROID, req: 'R2', v: [] },
      { n: 10, sheet: 'node', at: [470, 60], say: 'Ping, Reach and Listen are gone', big: true, part: ENG, req: 'R3', v: [[3, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Before any part', when: 'Nov 28' },
      { k: 'land', part: RST, say: 'Restarts interrupt, landed as v0.86.253', when: 'Nov 29' },
      { k: 'batch', part: PROTO, say: 'One protocol: a batch passed', when: 'Nov 30', inv: true }, { k: 'land', part: PROTO, say: 'One protocol landed as v0.86.262', when: 'Nov 30' },
      { k: 'land', part: PANE, say: 'Pane calls landed as v0.86.271', when: 'Dec 1' }, { k: 'land', part: OWEB, say: 'The web’s last-heard landed as v0.86.272', when: 'Dec 1' },
      { k: 'land', part: ODROID, say: 'Android’s last-heard landed as v0.86.274', when: 'Dec 1' },
      { k: 'batch', part: ENG, say: 'Engine work: its first batch passed', when: 'Dec 1', inv: true }, { k: 'recut', part: ENG, say: 'Engine work: recaptured with a new command. Earlier steps don’t compare', when: 'Dec 1', inv: true },
      { k: 'land', part: ENG, say: 'Engine work landed as v0.86.276', when: 'Dec 1' },
    ],
    steps: {
      [RST]: ['will make a restarted host interrupt its steps', 'made a restarted host interrupt its steps, not fail them'],
      [PROTO]: ['will have hosts report, and take their own work', 'had hosts report, and take their own work'],
      [PANE]: ['will send pane keys through the host’s inbox', 'sent pane keys through the host’s inbox'],
      [OWEB]: ['will say on the web when each host was heard', 'said on the web when each host was heard'],
      [ODROID]: ['will say on the phone when each host was heard', 'said on the phone when each host was heard'],
      [ENG]: ['will move engine work to the inbox; pings and --listen go', 'moved engine work to the inbox; pings and --listen went'],
    },
    unchecked: ['How long a step takes to start'],
    record: [['Decisions', ['--listen leaves the agent and Orrery’s own unit together, so the pin carries both. You, Nov 28: “Sure, sounds good on your recommendation.”']],
      ['Start order', ['Restarts interrupt first. One protocol after it. Pane calls after that; then engine work and both last-heard parts.']],
      ['How', ['Engine packages keep calling the same four host interfaces.', 'Tests use fake hosts, a fake relay and a fake clock.']]],
  };

  // ---- Common Frame: a new planet. Creative and content work in another project (~/Personal/commonframe). What
  // a planet is there is real: a row in World.cs's list of Epsilon Eridani's planets (a name, a gravitational
  // parameter, an Orbit and a BodyAppearance of kind, radius and seed); surface features of four kinds (mountain
  // belt, low region, drainage basin, valley) with a latitude, a longitude and relations; what Bosun's bodies and
  // features tools read; and scripted Bosun turns under gameplay/. The planet itself is invented: Epsilon Eridani f,
  // 8.1 AU out on a stretched orbit that carries it past the star's ring, where the aether works.
  const PIFACE = 'cf-planet-shapes', PORB = 'cf-planet-orbit', PSUR = 'cf-planet-surface', PBOS = 'cf-planet-bosun', PLOOK = 'cf-planet-look';
  const lead = d => `<path class="wlead" d="${d}"/>`;
  const planet = {
    sheets: [
      { id: 'world', did: { [PORB]: 'add|added the planet and its stretched orbit', [PSUR]: 'give|gave it a belt, a scar, a basin and a valley', [PLOOK]: 'light|lit it from one side, with a haze' }, kind: 'world', nm: 'Epsilon Eridani f, as surveyed', live: true, inv: true, h: 336,
        revs: ['as first drawn, with a low plain', 'The low plain is an old impact scar now, with a broken rim. The basin drains into it.'],
        today: '<circle class="star" cx="150" cy="165" r="5"/><circle cx="150" cy="165" r="8"/><circle cx="150" cy="165" r="45.5"/><text x="199" y="162">b</text><circle class="ring" cx="150" cy="165" r="117.8"/><text x="34" y="312">the ring, 9.1 AU: past it the aether works</text><path d="M270 288h24M288 283l6 5-6 5"/><text x="270" y="278">e, 19 AU</text>',
        check: { drafts: 2, notes: [['Readability', 'Left of the disc two labels lie on each other: “Outside the ring” and “A thin haze at the limb”.'], ['Contrast', 'The haze is drawn on the disc’s own edge, so it can’t be told from it.']], fixed: 'The haze’s label moved below the others, and the haze is drawn a little outside the disc.' },
        shapes: (rev, draft) => [
          ['orbit', '<ellipse class="nofill" cx="171.1" cy="165" rx="105.3" ry="103.2"/>', [30, 20, 'start'], ['Its orbit', '8.1 AU, 25.5 years, a little stretched'], { by: [PORB], at: 1 }],
          ['crossing', '<path class="thick" d="M233.4 81.8A105.3 103.2 0 0 1 233.4 248.2"/>', [298, 148, 'start'], ['Outside the ring', 'about 9 years of every 25'], { by: [PORB], at: 2 }],
          ['disc', '<circle cx="630" cy="170" r="100"/>', [630, 294, 'middle'], ['Rocky, 5,900 km', 'no air to speak of, no rings'], { by: [PORB], at: 1 }],
          ['belt', `<path class="thick" d="M562 122Q606 92 672 104"/>${lead('M748 56L676 102')}`, [754, 54, 'start'], ['A mountain belt', '42° N, between 2 plates'], { by: [PSUR], at: 1 }],
          ['valley', `<path d="M682 114L666 146"/>${lead('M748 110L680 126')}`, [754, 108, 'start'], ['One valley', '310 km, down its flank'], { by: [PSUR], at: 2 }],
          ...(rev > 1
            ? [['low', `<ellipse cx="610" cy="190" rx="52" ry="32"/><path d="M562 178A52 32 0 0 1 630 160M656 204A52 32 0 0 1 594 220"/>${lead('M748 166L664 186')}`, [754, 164, 'start'], ['An old impact scar', '2,100 km, a broken rim'], { by: [PSUR], at: 1 }]]
            : [['low', `<ellipse cx="610" cy="190" rx="52" ry="32"/>${lead('M748 166L664 186')}`, [754, 164, 'start'], ['A low plain', '2,100 km across, 11° S'], { by: [PSUR], at: 1 }]]),
          ['basin', `<path d="M556 218Q584 244 630 236Q676 228 692 198"/><path d="M596 236l8-12M640 232l-4-14"/>${lead('M748 224L692 210')}`, [754, 222, 'start'], ['One basin', rev > 1 ? 'drains into the scar' : 'drains into the plain'], { by: [PSUR], at: 2 }],
          ['night', '<path class="fill" d="M630 70A100 100 0 0 0 630 270A48 100 0 0 1 630 70"/>', [512, 82, 'end'], ['Lit from one side', 'noon is as dim as dusk'], { by: [PLOOK], at: 1 }],
          ['haze', `<circle class="nofill" cx="630" cy="170" r="${draft ? 100 : 107}"/>`, draft ? [316, 150, 'start'] : [512, 258, 'end'], ['A thin haze at the limb', 'seen only from orbit'], { by: [PLOOK], at: 1 }],
          ['life', '<ellipse cx="590" cy="148" rx="22" ry="12"/>', [512, 190, 'end'], ['', ''], { wont: 'a biosphere. Life stays rare.', check: 'checked: no such feature in its list' }],
          ['moon', '<circle cx="528" cy="300" r="8"/>', [512, 296, 'end'], ['', ''], { wont: 'moons', unck: true, check: 'unchecked: the sim lists no moons' }],
        ] },
      { id: 'row', did: { [PIFACE]: 'fix|fixed the shape of a planet’s row', [PORB]: 'fill|filled in its mass, orbit and size', [PSUR]: 'set|set its surface’s seed' }, kind: 'code', nm: 'Its row in the sim', live: true, inv: true, h: 232, tw: 720,
        lines: () => [
          ['', 'src/CommonFrame.Sim/World.cs · EpsilonEridaniPlanets', { head: true }],
          ['d', '("Epsilon Eridani d", …, new BodyAppearance(BodyKind.Rocky, 9_000_000, …)),', { same: true }],
          ['b', '("Epsilon Eridani b", …, new BodyAppearance(BodyKind.Giant, 71_000_000, …)),', { same: true }],
          ['f', '("Epsilon Eridani f",', { by: [PIFACE, PORB], at: [1, 1] }],
          ['f.mu', '    UInt128.Parse("282000000000000"),', { by: [PIFACE, PORB], at: [1, 1] }],
          ['f.orbit', '    new Orbit(RanGravitationalParameter, 1_211_742_752_670, …),', { by: [PIFACE, PORB], at: [1, 1], note: '8.1 AU, stretched by 0.2' }],
          ['f.look', '    new BodyAppearance(BodyKind.Rocky, 5_900_000, 0x7C3A19E2D04B66F1UL)),', { by: [PIFACE, PORB, PSUR], at: [1, 1, 1] }],
          ['e', '("Epsilon Eridani e", …, new BodyAppearance(BodyKind.Giant, 24_600_000, …)),', { same: true }],
        ] },
      { id: 'reads', did: { [PIFACE]: 'fix|fixed what the two tools return', [PBOS]: 'make|made the tools answer for it', [PSUR]: 'add|added its belt and its basin' }, kind: 'api', nm: 'What Bosun reads about it', live: true, inv: true, h: 290, tw: 700,
        lines: () => [
          ['', 'the bodies tool', { head: true }],
          ['body', '{ "name": "Epsilon Eridani f", "kind": "Rocky", "radiusKm": 5900,', { by: [PIFACE, PBOS], at: [1, 1] }],
          ['body.orbit', '  "orbitAu": 8.1, "orbitalPeriodDays": 9314, "hillRadiusKm": 1210000 }', { by: [PIFACE, PBOS], at: [1, 1] }],
          ['', 'the features tool, once a drone has surveyed it', { head: true }],
          ['belt', '{ "id": "f-belt-1", "kind": "MountainBelt", "latitudeDegrees": 42.0,', { by: [PIFACE, PSUR, PBOS], at: [1, 1, 2] }],
          ['belt.rel', '  "relations": { "betweenPlates": ["f-plate-2", "f-plate-5"] } }', { by: [PIFACE, PSUR, PBOS], at: [1, 1, 2] }],
          ['basin', '{ "id": "f-basin-1", "kind": "DrainageBasin", "latitudeDegrees": -19.5,', { by: [PIFACE, PSUR, PBOS], at: [1, 2, 2] }],
          ['basin.rel', '  "relations": { "drainsInto": ["f-low-1"] } }', { by: [PIFACE, PSUR, PBOS], at: [1, 2, 2] }],
        ] },
      { id: 'ask', did: { [PBOS]: 'teach|taught Bosun to name it and say why it matters' }, kind: 'talk', nm: 'Asking Bosun about it', live: true, inv: true, h: 424, tw: 720, me: 'Captain',
        says: () => [
          ['q1', 'Captain', 'What’s the farthest solid ground still inside the ring?', { same: true }],
          ['old', 'Bosun', 'Nothing past Epsilon Eridani b, Captain, 3.5 AU out. Beyond it there’s only e, and e is outside the ring.', { gone: 'goes', by: [PBOS], at: 2 }],
          ['t1', 'reads', 'bodies', { by: [PBOS], at: 2 }],
          ['a1', 'Bosun', 'Epsilon Eridani f, Captain. A cold rocky world 8.1 AU out, about 5,900 km in radius. I have its orbit and nothing of its surface yet.', { by: [PBOS], at: 2 }],
          ['q2', 'Captain', 'Why would I go there?', { same: true }],
          ['a2', 'Bosun', 'Its orbit is stretched. For about nine years in every twenty-five it swings out past the ring, so anything we build there is carried into the aether and back without a burn. I’m inferring that from the orbit alone. A drone flyby would settle it.', { by: [PBOS], at: 2 }],
          ['w1', 'Bosun', 'I’ve been calling it Threshold.', { wont: 'Bosun naming it. Names are the Captain’s to give.', check: 'checked: the script expects no name but Epsilon Eridani f' }],
        ] },
      { id: 'hash', did: { [PORB]: 'change|changed the system’s fingerprint' }, kind: 'cli', nm: 'The system’s fingerprint changes', side: true, live: true, inv: true, h: 150, tw: 620,
        lines: () => [
          ['', 'gameplay/golden-advance.script', { head: true }],
          ['adv', '{"advance":{"years":10000}}', { same: true }],
          ['old', '{"expect":{"planets_hash":"9c41e07a"}}', { gone: 'goes', by: [PORB], at: 2 }],
          ['new', '{"expect":{"planets_hash":"e07a55d3"}}', { by: [PORB], at: 2 }],
        ] },
      { id: 'lonely', kind: 'none', until: 2, to: 'ask', nm: 'It should feel lonely out there', goal: 'It should feel lonely out there', inv: true, h: 200,
        ask: 'I can’t capture, measure or run a feeling. What would show it’s done?',
        offers: [['talk', 'Bosun’s first words name nothing else within 4 AU', 'a pin on the conversation'], ['none', 'Leave this goal out', 'the contract drops it']] },
    ],
    iface: [PIFACE],
    pins: [
      { n: 1, sheet: 'world', at: [278, 196], say: 'It leaves the ring for part of every orbit', big: true, part: PORB, req: 'R2', seen: 'about 9 years of each 25', v: [[2, 'holds']] },
      { n: 2, sheet: 'world', at: [84, 84], say: 'Its orbit holds for 10,000 years beside b and e', big: true, part: PORB, req: 'R1', seen: 'by the sim’s stability check', v: [[2, 'holds']] },
      { n: 3, sheet: 'world', at: [600, 240], say: 'The basin drains into the plain', until: 2, big: true, part: PSUR, req: 'R4', v: [] },
      { n: 3, sheet: 'world', at: [600, 240], say: 'The basin drains into the scar', rev: 2, moved: 2, big: true, part: PSUR, req: 'R4', v: [] },
      { n: 4, sheet: 'world', at: [612, 100], say: 'The belt lies between two plates', part: PSUR, req: 'R3', v: [[1, 'unsure']] },
      { n: 5, sheet: 'row', at: [640, 92], say: 'It is named Epsilon Eridani f, by the convention', big: true, part: PORB, req: 'R1', v: [[2, 'holds']] },
      { n: 6, sheet: 'reads', at: [640, 62], say: 'Before a survey Bosun reads an orbit and no surface', big: true, part: PBOS, req: 'R5', v: [] },
      { n: 7, sheet: 'ask', at: [744, 252], say: 'Bosun says how sure it is, and what would settle it', big: true, part: PBOS, req: 'R6', v: [] },
      { n: 8, sheet: 'ask', at: [744, 142], say: 'It says Captain, and Epsilon Eridani, never Ran', part: PBOS, req: 'R6', v: [] },
      { n: 9, sheet: 'ask', at: [744, 170], say: 'Its first words name nothing else within 4 AU', rev: 2, offer: true, part: PBOS, req: 'R7', v: [] },
    ],
    caps: [
      { k: 'base', say: 'Before any part', when: 'Dec 3', inv: true },
      { k: 'land', part: PIFACE, say: 'The shapes landed: the row and the tools’ answers are fixed', when: 'Dec 3', inv: true },
      { k: 'batch', part: PORB, say: 'The orbit and record: a batch passed', when: 'Dec 4', inv: true }, { k: 'land', part: PORB, say: 'The orbit and record landed', when: 'Dec 4', inv: true },
      { k: 'batch', part: PSUR, say: 'The surface: its first batch passed', when: 'Dec 5', inv: true }, { k: 'land', part: PSUR, say: 'The surface landed', when: 'Dec 5', inv: true },
      { k: 'batch', part: PBOS, say: 'What Bosun knows: its tools answer for the planet', when: 'Dec 5', inv: true }, { k: 'land', part: PBOS, say: 'What Bosun knows landed', when: 'Dec 5', inv: true }, { k: 'land', part: PLOOK, say: 'How it looks landed', when: 'Dec 6', inv: true },
    ],
    steps: {
      [PIFACE]: ['will fix the shape of its row and of the tools’ answers', 'fixed the shape of its row and of the tools’ answers'],
      [PORB]: ['will add the planet, on an orbit that leaves the ring', 'added the planet, on an orbit that leaves the ring'],
      [PSUR]: ['will give it a belt, a scar, a basin and a valley', 'gave it a belt, a scar, a basin and a valley'],
      [PBOS]: ['will teach Bosun to read it and say why it matters', 'taught Bosun to read it and say why it matters'],
      [PLOOK]: ['will light it from one side, with a haze', 'lit it from one side, with a haze'],
    },
    unchecked: ['How any world looks: stills are for your eye'],
    record: [['Decisions', ['It takes the most conventional name, Epsilon Eridani f, as D21 rules. The Captain may name it in play.']],
      ['Start order', ['The orbit and record first. The surface and what Bosun knows after it. How it looks after the surface.']],
      ['How', ['Its geography is the sim’s, in fixed point; the picture follows it (D20).', 'Nothing is decided by a model at runtime (D14).']]],
  };

  // ---- Common Frame: flight stays at 60 frames a second. A measure. Real: the backdrop showcase's profile flies
  // the play session's legs and reports frame_ms_p99_flight and pair_mean_abs_diff, on gnomon. Every figure here is
  // invented.
  const FCLIP = 'cf-flight-clipmap', FSTAR = 'cf-flight-stars', FDUST = 'cf-flight-dust', FBAKE = 'cf-flight-bakes';
  const flight = {
    sheets: [
      { id: 'ms', did: { [FCLIP]: ['will spread the map’s update over frames', 'spread the map’s update: 4.1 ms faster'], [FSTAR]: ['will draw the near stars in one call', 'batched the near stars: 0.9 ms slower'], [FDUST]: ['will march the dust at half size', 'halved the dust: nothing measurable'], [FBAKE]: 'hold|held bakes while flying' }, kind: 'measure', nm: 'Frame time while flying, on gnomon', live: true, inv: true, h: 304,
        how: 'The slowest 1 frame in 100, in milliseconds, on the Orion to Carina leg · gnomon · 5 flights each',
        m: { lo: 12, hi: 28, tick: 4, bin: 1, unit: 'ms', dp: 1, lower: true, base: 24.8, baseSay: 'median 15.1', band: [12, 16.7], bandSay: '16.7 ms or under: 60 frames a second',
          hist: [[22, 1], [23, 3], [24, 8], [25, 10], [26, 6], [27, 2]],
          steps: [{ part: FCLIP, at: 1, d: -4.1, spread: 0.6, inv: true }, { part: FSTAR, at: 1, d: 0.9, spread: 0.5, inv: true }, { part: FDUST, at: 1, d: -0.3, spread: 0.6, inv: true }, { part: FBAKE, at: 1, d: -5.2, spread: 0.7, inv: true }] } },
      { id: 'drift', did: { [FCLIP]: 'leave|left the picture as it was', [FSTAR]: 'leave|left the picture as it was', [FDUST]: ['will move the picture a little', 'moved the picture by 0.31%'], [FBAKE]: 'leave|left the picture as it was' }, kind: 'measure', nm: 'How far the picture moves from today’s', live: true, inv: true, h: 304,
        how: 'Mean difference from today’s frames on the same leg, in percent · gnomon',
        m: { lo: 0, hi: 1, tick: 0.25, bin: 0.1, unit: '%', dp: 2, lower: true, base: 0, band: [0, 0.5], bandSay: '0.5% or under: the same picture to the eye',
          hist: [],
          steps: [{ part: FCLIP, at: 1, d: 0.02, spread: 0.05, inv: true }, { part: FSTAR, at: 1, d: 0.01, spread: 0.05, inv: true }, { part: FDUST, at: 1, d: 0.31, spread: 0.04, inv: true }, { part: FBAKE, at: 1, d: 0.0, spread: 0.05, inv: true }] } },
      { id: 'quality', did: { [FDUST]: 'add|added a setting for the dust’s size' }, kind: 'config', nm: 'A new quality setting', side: true, live: true, inv: true, h: 176, tw: 640,
        lines: () => [
          ['', 'the backdrop’s settings', { head: true }],
          ['voxels', 'ClipmapBudgetVoxels = 2_097_152', { same: true }],
          ['dust', 'DustMarchScale = 0.5', { by: [FDUST], at: 1, note: 'a side effect of marching dust at half size' }],
          ['dust.q', 'DustMarchScale = 0.25', { wont: 'quarter-size dust. It shows as blocks at Carina.', check: 'checked: the value is in no captured settings' }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'ms', at: [880, 196], say: 'The slowest frame in 100 takes 16.7 ms or less', big: true, part: FBAKE, req: 'R1', seen: 'you decide from the figures', v: [] },
      { n: 2, sheet: 'ms', at: [150, 92], say: 'The median doesn’t rise above 15.1 ms', big: true, part: FCLIP, req: 'R2', v: [[1, 'holds'], [1, 'holds']] },
      { n: 3, sheet: 'ms', at: [36, 280], say: 'Every flight on gnomon, with nothing else running', part: FCLIP, req: 'R3', v: [[1, 'holds']] },
      { n: 4, sheet: 'drift', at: [880, 145], say: 'The picture stays within 0.5% of today’s', big: true, part: FDUST, req: 'R4', v: [[1, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Today: main at c55af049, on gnomon', when: 'Dec 3', inv: true },
      { k: 'land', part: FCLIP, say: 'The galaxy map in slices landed: measured at its tip', when: 'Dec 4', inv: true }, { k: 'land', part: FSTAR, say: 'Stars in one batch landed: measured at its tip', when: 'Dec 4', inv: true },
      { k: 'batch', part: FDUST, say: 'Half-size dust: a batch passed, measured at its tip', when: 'Dec 5', inv: true }, { k: 'land', part: FDUST, say: 'Half-size dust landed', when: 'Dec 5', inv: true },
      { k: 'land', part: FBAKE, say: 'Bakes wait while flying landed: measured at its tip', when: 'Dec 6', inv: true },
    ],
    steps: {
      [FCLIP]: ['will spread the galaxy map’s update over frames', 'spread the galaxy map’s update: 4.1 ms faster'],
      [FSTAR]: ['will draw the near stars in one call', 'drew the near stars in one call: 0.9 ms slower'],
      [FDUST]: ['will march the dust at half size', 'marched the dust at half size: nothing measurable'],
      [FBAKE]: ['will hold planet bakes until a flight arrives', 'held planet bakes until a flight arrives'],
    },
    unchecked: ['How it looks to your eye'],
    record: [['How', ['Every figure is gnomon’s.', 'No look still in lookdev is pinned by a test.']]],
  };

  // ---- Savecraft: a guessed link code takes nothing. A scenario. The flaw is invented; the code it is drawn on is
  // real (~/Personal/savecraft.gg/worker/src). There a new daemon registers with no login and gets a six-digit link
  // code good for 20 minutes; any signed-in account that posts the code to /api/v1/source/link becomes the source's
  // owner at once, and the saves it pushed before linking are handed to that account. Invented: that nothing limits
  // the tries, and every probe.
  const SLIM = 'sc-link-limit', SDEV = 'sc-link-confirm', SORP = 'sc-link-orphans';
  const savecraft = {
    sheets: [
      { id: 'paths', did: { [SLIM]: 'seal|sealed guessing, and old codes', [SDEV]: 'seal|sealed linking with no one at the machine', [SORP]: 'seal|sealed the hand-over of earlier saves' }, kind: 'scenario', nm: 'Every way a stranger takes a player’s saves', live: true, inv: true, h: 316,
        revs: ['as first drawn, with 5 paths', 'Added a sixth path: a code read off a stream links nothing until the machine says yes.'],
        s: {
          zones: [[20, 12, 250, 292, 'Anyone signed in'], [296, 12, 330, 292, 'Savecraft’s worker'], [652, 12, 228, 292, 'The player’s machine']],
          nodes: [['a1', 32, 34, 226, 58, '2,000 guessed codes a minute'], ['a2', 32, 100, 226, 58, 'A code 19 minutes old'], ['a3', 32, 166, 226, 58, 'A stolen source token'], ['a4', 32, 232, 226, 58, 'A code read off a stream', 2],
            ['link', 330, 62, 150, 56, 'the link call'], ['orph', 330, 216, 262, 58, 'Saves pushed before linking'], ['dev', 664, 60, 204, 58, 'The daemon, waiting']],
          paths: [
            ['p.guess', [[258, 63], [330, 78]], [294, 70.5, 12], 'a1', { by: [SLIM], at: 1, open: 'no limit on tries today', probe: '2,000 link calls from one login in a minute, expecting 429 after 5' }],
            ['p.old', [[258, 129], [330, 100]], [294, 114.5, -22], 'a2', { by: [SLIM], at: 2, open: 'still links today', probe: 'a code 6 minutes old, expecting 404' }],
            ['p.token', [[258, 195], [330, 112]], [0, 0, 0], 'a3', {}], // no probe: unchecked
            ['p.stream', [[258, 261], [344, 118]], [301, 189.5, -59], 'a4', { rev: 2, by: [SDEV], at: 2, open: 'links with no one at the machine', probe: 'the right code and no yes on the machine, expecting 202 pending' }],
            ['p.silent', [[480, 90], [664, 89]], [572, 89.5, 0], 'dev', { by: [SDEV], at: 1, open: 'linked without a word today', probe: 'link a waiting daemon, expecting it to ask first' }],
            ['p.orph', [[405, 118], [405, 216]], [405, 167, 90], 'orph', { by: [SORP], at: 1, open: 'handed over with the link today', probe: 'link a source that pushed 3 saves, expecting none to move before the yes' }],
          ] } },
      { id: 'link', did: { [SLIM]: 'count|counted tries; a code lasts 5 minutes', [SDEV]: 'ask|asked the machine before linking', [SORP]: 'hand|handed saves over only after the yes' }, kind: 'seq', nm: 'Who calls whom, to link a machine', live: true, inv: true, h: 372, step: 26, lanes: ['The browser', 'The worker', 'The store', 'The daemon'],
        calls: () => [
          ['reg', 3, 1, 'register: I’m new here', { same: true }],
          ['code', 1, 3, 'your code is 482 913, good for 20 minutes', { gone: 'becomes 5 minutes', by: [SLIM], at: 2 }],
          ['code5', 1, 3, 'your code is 482 913, good for 5 minutes', { by: [SLIM], at: 2 }],
          ['post', 0, 1, 'link this code to me', { same: true }],
          ['count', 1, 2, 'count the try; after 5 the code is dead', { by: [SLIM], at: 1 }],
          ['set', 1, 2, 'make them the owner, at once', { gone: 'goes', by: [SDEV], at: 2 }],
          ['ask', 1, 3, '“josh” wants to link this machine. Yes?', { by: [SDEV], at: 1 }],
          ['yes', 3, 1, 'yes', { by: [SDEV], at: 1 }],
          ['set2', 1, 2, 'make them the owner, after the yes', { by: [SDEV], at: 2 }],
          ['adopt', 1, 2, 'hand over its earlier saves, after the yes', { by: [SORP], at: 1 }],
          ['mail', 1, 0, '', { wont: 'a confirmation by email', check: 'checked: not seen in the captured runs' }],
        ] },
      { id: 'answer', did: { [SLIM]: 'add|added “too many tries”', [SDEV]: 'answer|answered pending, not linked' }, kind: 'api', nm: 'What the link call answers', side: true, live: true, inv: true, h: 232, tw: 640,
        lines: () => [
          ['', 'the request', { head: true }],
          ['req', 'POST /api/v1/source/link   { "code": "482913" }', { same: true }],
          ['', 'the answers', { head: true }],
          ['ok', '200 { "source_uuid": "…" }', { gone: 'goes', by: [SDEV], at: 2 }],
          ['pending', '202 { "pending": "waiting for the machine" }', { by: [SDEV], at: 2 }],
          ['404', '404 { "error": "Invalid or expired code" }', { same: true }],
          ['429', '429 { "error": "Too many tries" }', { by: [SLIM], at: 1 }],
        ] },
      { id: 'store', did: { [SLIM]: 'add|added a count of tries', [SDEV]: 'add|added who is waiting for a yes' }, kind: 'schema', nm: 'What the store keeps for a link', side: true, live: true, inv: true, h: 204, tw: 640,
        lines: () => [
          ['', 'table sources', { head: true }],
          ['ids', '  source_uuid, token_hash, user_uuid', { same: true }],
          ['code', '  link_code, link_code_expires_at', { same: true }],
          ['tries', '  link_tries          0 to 5', { by: [SLIM], at: 1 }],
          ['pending', '  link_pending_user   the account waiting for a yes', { by: [SDEV], at: 1 }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'paths', at: [639, 150], say: 'No one links a machine they aren’t sitting at', big: true, part: SDEV, req: 'R2', v: [] },
      { n: 2, sheet: 'paths', at: [283, 290], say: 'Five wrong tries end a code', big: true, part: SLIM, req: 'R1', v: [[2, 'holds']] },
      { n: 3, sheet: 'paths', at: [612, 244], say: 'Saves change hands only after the yes', part: SORP, req: 'R3', v: [] },
      { n: 4, sheet: 'link', at: [850, 228], say: 'The machine shows who is asking before anything changes', big: true, part: SDEV, req: 'R2', v: [] },
      { n: 5, sheet: 'answer', at: [520, 140], say: 'A right code alone answers pending, not linked', big: true, part: SDEV, req: 'R2', v: [] },
    ],
    caps: [
      { k: 'base', say: 'Today: 4 probes get in', when: 'Dec 3', inv: true },
      { k: 'batch', part: SLIM, say: 'Tries are counted: a batch passed, probes run again', when: 'Dec 4', inv: true }, { k: 'land', part: SLIM, say: 'Tries are counted landed', when: 'Dec 4', inv: true },
      { k: 'batch', part: SDEV, say: 'The machine confirms: a batch passed, probes run again', when: 'Dec 5', inv: true }, { k: 'land', part: SDEV, say: 'The machine confirms landed', when: 'Dec 5', inv: true },
      { k: 'land', part: SORP, say: 'Saves wait for the yes landed', when: 'Dec 5', inv: true },
    ],
    steps: {
      [SLIM]: ['will count link tries and end a code after 5', 'counted link tries; 5 end a code, good for 5 minutes'],
      [SDEV]: ['will make the machine say yes before it is linked', 'made the machine say yes before it is linked'],
      [SORP]: ['will hold earlier saves until that yes', 'held earlier saves until that yes'],
    },
    unchecked: ['A stolen source token'],
    record: [['Decisions', ['The flaw is invented for this drawing. The code it is drawn on is Savecraft’s own.']], ['How', ['No new dependency.', 'Signing in stays Clerk’s. Savecraft stores no password.']]],
  };

  // ---- host capacity: a change with no interface at all (real; landed by Dec 1). Its blueprints are who decides
  // when a gate starts, a burst step by step, what "orrery pools" prints, what the store keeps, the slice gates
  // run in and what the Pools service answers. Every pin restates a requirement of host-admission (R1 to R5) or of
  // its two neighbours, and each thing that won't be built is a line of R3: no fixed headroom, no refusal, no
  // count of tries. Invented: batch counts, the queue's rows, wire names, and the shared_by column.
  const EVI = 'evidence-shared-captures', ADM = 'host-admission', WAKE = 'admission-queue-wake';
  const capacity = {
    sheets: [
      { id: 'grant', did: { [EVI]: 'make|made one capture serve a commit’s briefs', [ADM]: 'ask|asked for a grant, and started what fits', [WAKE]: 'wake|woke a model when nothing starts' }, kind: 'seq', nm: 'Who decides when a gate starts', live: true, h: 348, step: 25, lanes: ['The engine', 'The broker', 'The store', 'The host', 'The holder'],
        calls: () => [
          ['old.each', 0, 1, 'a capture for every brief of a commit', { gone: 'goes', by: [EVI], at: 2 }],
          ['one', 0, 1, 'one capture for a commit; its briefs share it', { by: [EVI], at: 1 }],
          ['ask', 0, 1, 'ask for a grant: command, project, kind', { by: [ADM], at: 1 }],
          ['cost', 1, 2, 'what did this command cost last time?', { by: [ADM], at: 1 }],
          ['read', 1, 3, 'every 5 s: pressure, free memory, each run’s memory', { by: [ADM], at: 2 }],
          ['old.cap', 1, 4, 'a seat is free: start it', { gone: 'goes', by: [ADM], at: 2 }],
          ['admit', 1, 4, 'it fits: start it', { by: [ADM], at: 2 }],
          ['exit', 4, 2, 'on exit: CPU-seconds and peak memory', { by: [ADM], at: 1 }],
          ['wake', 1, 0, 'nothing started for a while: wake a model with the board', { by: [WAKE], at: 1 }],
          ['refuse', 1, 0, '', { wont: 'a request refused, or a count of tries', check: 'checked: not seen in the captured runs' }],
        ] },
      { id: 'burst', did: { [ADM]: 'start|started a few at a time, as memory shows', [WAKE]: 'have|had a model read a stalled board' }, kind: 'fault', nm: '28 gates ask at once on an idle host', live: true, ghost: 'drawn', h: 290, cols: 6, lanes: ['The fault', 'Without this', 'Asking', 'Started', 'The host’s memory', 'A model'],
        beats: () => [
          ['f.burst', 0, 0, 2, '28 gates ask together', { same: true }],
          ['old.all', 1, 0, 3, 'all 28 start at once', { gone: 'goes', by: [ADM], at: 2, drawn: true }], ['old.oom', 1, 3, 3, 'memory runs out; gates die', { gone: 'goes', by: [ADM], at: 2, drawn: true }],
          ['ask.wait', 2, 0, 5, 'each waits its turn, and says why', { by: [ADM], at: 1 }],
          ['adm.1', 3, 0, 1, '4 start', { by: [ADM], at: 2 }], ['adm.2', 3, 1, 2, 'more, as their memory shows', { by: [ADM], at: 2 }], ['adm.3', 3, 3, 2, 'a few at a time', { by: [ADM], at: 2 }], ['adm.4', 3, 5, 1, 'all 28 done', { by: [ADM], at: 3 }],
          ['mem.rise', 4, 0, 4, 'rises with each run that starts', { by: [ADM], at: 2 }], ['mem.flat', 4, 4, 2, 'never past what is free', { by: [ADM], at: 3 }],
          ['wake', 5, 2, 3, 'no start for a while: it reads the board', { by: [WAKE], at: 1 }],
        ] },
      { id: 'pools', did: { [ADM]: 'list|listed what waits, what it expects and why' }, kind: 'cli', nm: 'What “orrery pools” prints, with a queue', live: true, h: 296, tw: 740,
        lines: () => [
          ['', '$ orrery pools', { head: true }],
          ['gate', 'gate on vermissian (cap 64)', { same: true }],
          ['host', '  host: pressure 0.0 · 41.2 GB free · gates use 12% cpu, 6.3 GB', { by: [ADM], at: 3 }],
          ['gate.1', '  gate-1   admitted   granted … just check-changed 1m', { varies: true }],
          ['gate.2', '  gate-2   awake      free', { same: true }],
          ['wait', '  waiting 2', { by: [ADM], at: 3 }],
          ['wait.1', '    go test ./internal/grants   expects 2.1 GB, 41 s   12 s   memory', { by: [ADM], at: 3 }],
          ['wait.2', '    just web-check              not measured yet       3 s    settling', { by: [ADM], at: 3 }],
          ['refused', '    refused: over the limit', { wont: 'a refusal. A request only waits.', check: 'checked: the word is in no captured output' }],
        ] },
      { id: 'cost', did: { [EVI]: 'record|recorded which briefs share a capture', [ADM]: 'keep|kept each gate’s CPU and peak memory' }, kind: 'schema', nm: 'What the store keeps for each gate', live: true, h: 266, tw: 660,
        lines: () => [
          ['', 'the store’s schema', { head: true }],
          ['cap', 'table evidence_captures', { same: true }], ['cap.cols', '  id, epic, commit, argv, exit', { same: true }],
          ['cap.share', '  shared_by        the briefs this capture answers', { by: [EVI], at: 1 }],
          ['cap.cost', '  cpu_seconds, peak_bytes', { by: [ADM], at: 1, note: 'a row from before reads as not measured' }],
          ['node', 'table epic_node_checks', { same: true }], ['node.cost', '  cpu_seconds, peak_bytes', { by: [ADM], at: 1 }],
          ['step', 'table step_checks', { same: true }], ['step.cost', '  cpu_seconds, peak_bytes', { by: [ADM], at: 1 }],
        ] },
      { id: 'slice', did: { [ADM]: 'put|put every gate in one light slice' }, kind: 'config', nm: 'The slice gates run in', live: true, h: 270, tw: 660,
        lines: () => [
          ['', 'systemd, on every host that runs gates', { head: true }],
          ['app', 'app.slice', { same: true }], ['app.conv', '  each conversation’s scope', { same: true }],
          ['gates', '  app-orrerygates.slice', { by: [ADM], at: 2 }], ['gates.w', '    CPUWeight=20', { by: [ADM], at: 2 }],
          ['cap', '    MemoryMax=48G', { wont: 'a fixed cap or headroom. Memory is read, not reserved.', check: 'checked: the word is in no captured unit' }],
          ['', 'how the holder starts a gate', { head: true }],
          ['run', 'systemd-run --user --scope \\', { same: true }], ['run.slice', '    --slice app-orrerygates.slice \\', { by: [ADM], at: 2 }],
        ] },
      { id: 'list', did: { [ADM]: 'add|added the host’s state and the queue' }, kind: 'api', nm: 'What the Pools service answers', live: true, inv: true, h: 232, tw: 720,
        lines: () => [
          ['', 'the request', { head: true }],
          ['req', 'POST /orrery.engine.v1.Pools/List', { same: true }],
          ['', 'the answer', { head: true }],
          ['pool', '{ "pools": [ { "name": "gate", "host": "vermissian", "cap": 64,', { same: true }],
          ['state', '    "host_state": { "pressure": 0.0, "mem_available": 44237, "gate_cpu": 0.12 },', { by: [ADM], at: 3 }],
          ['waiting', '    "waiting": [ { "argv": ["go", "test", "./internal/grants"],', { by: [ADM], at: 3 }],
          ['waiting.why', '      "expected_peak": 2254857830, "waited": "12s", "why": "MEMORY" } ] } ] }', { by: [ADM], at: 3 }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'grant', at: [452, 307], say: 'A request waits its turn and is never refused', big: true, part: ADM, req: 'R3', v: [[3, 'holds']] },
      { n: 2, sheet: 'grant', at: [848, 222], say: 'A gate starts when its host’s memory holds it', big: true, part: ADM, req: 'R3', seen: 'on a fake host, with a fake clock', v: [[2, 'unsure'], [3, 'holds']] },
      { n: 3, sheet: 'grant', at: [38, 97], say: 'A commit is built once for evidence', part: EVI, req: 'R1', v: [[2, 'holds']] },
      { n: 4, sheet: 'burst', at: [640, 143], say: 'Never all at once: a few, then more as memory shows', big: true, part: ADM, req: 'R3', v: [[3, 'holds']] },
      { n: 5, sheet: 'burst', at: [760, 253], say: 'A stall wakes a model, not a rule', big: true, part: WAKE, req: 'R1', v: [[1, 'holds']] },
      { n: 6, sheet: 'pools', at: [690, 176], say: 'Each waiting request says what it expects and why it waits', big: true, part: ADM, req: 'R4', v: [[3, 'holds']] },
      { n: 7, sheet: 'cost', at: [560, 126], say: 'Every gate’s cost is kept', big: true, part: ADM, req: 'R1', v: [[3, 'holds']] },
      { n: 8, sheet: 'slice', at: [640, 126], say: 'All gates together weigh less than one conversation', big: true, part: ADM, req: 'R5', v: [[3, 'holds']] },
      { n: 9, sheet: 'list', at: [700, 160], say: 'The service says the same as the command', big: true, part: ADM, req: 'R4', v: [[3, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Before any part', when: 'Nov 29' },
      { k: 'batch', part: EVI, say: 'Evidence builds once: a batch passed', when: 'Nov 29', inv: true }, { k: 'land', part: EVI, say: 'Evidence builds once landed as v0.86.251', when: 'Nov 30' },
      { k: 'batch', part: ADM, say: 'Admission: its first batch passed', when: 'Nov 30', inv: true }, { k: 'batch', part: ADM, say: 'Admission: its second batch passed', when: 'Nov 30', inv: true }, { k: 'land', part: ADM, say: 'Admission landed as v0.86.254', when: 'Nov 30' },
      { k: 'land', part: WAKE, say: 'The wake landed as v0.86.258', when: 'Dec 1' },
    ],
    steps: {
      [EVI]: ['will build a commit once and share the capture', 'built each commit once; its briefs share the capture'],
      [ADM]: ['will start a gate only when its host’s memory holds it', 'started gates as memory allows, and kept each one’s cost'],
      [WAKE]: ['will wake a model when the queue stops draining', 'woke a model when the queue stops draining'],
    },
    unchecked: ['How long a gate waits'],
    record: [['Decisions', ['None were left open.']],
      ['Start order', ['Evidence builds once first. Admission after it. The wake after admission.']],
      ['How', ['Plan stays a pure function.', 'No fixed headroom, no CPU bound and no count of tries.', 'Tests use a fake clock and fake host reads.']]],
  };

  // ---- Common Frame: three moons for Epsilon Eridani b. A design with twenty epics and ten blueprints, to show
  // how many steps and many sheets stay readable. All of it is invented, on what is real in the repository: the
  // gas giant b with its rings, the sim's rows, Bosun's two tools and scripted turns under gameplay/.
  const MO = Object.fromEntries(['shapes', 'rows', 'orbits', 'gap', 'tides', 'ice', 'plumes', 'craters', 'bodies', 'outer', 'features', 'landing', 'map', 'shadows', 'advice', 'looks', 'eclipse', 'base', 'longrun', 'start'].map(k => [k, 'cf-moons-' + k]));
  const moons = {
    sheets: [
      { id: 'system', did: { [MO.orbits]: 'put|put the three on orbits locked in step', [MO.gap]: 'clear|cleared a gap in the rings', [MO.tides]: 'warm|warmed the inner moon from inside', [MO.outer]: 'make|made the outer moon a dark captured rock' }, kind: 'world', nm: 'Epsilon Eridani b and its three moons', live: true, inv: true, h: 350,
        today: '<path d="M104 80H872"/><circle cx="70" cy="80" r="30"/><text x="70" y="128" text-anchor="middle">b</text><path class="ring" d="M112 80H204"/><text x="150" y="98" text-anchor="middle">its rings</text><text x="872" y="70" text-anchor="end">farther from b</text>',
        shapes: () => [
          ['shadow', '<ellipse class="fill" cx="60" cy="74" rx="7" ry="4"/>', [30, 26, 'start'], ['Shadows cross b', 'one for each moon'], { by: [MO.shadows], at: 1 }],
          ['gap', '<path class="thick" d="M190 70V90M202 70V90"/>', [196, 26, 'start'], ['A gap in the rings', 'kept clear by I'], { by: [MO.gap], at: 1 }],
          ['at.i', '<circle cx="290" cy="80" r="6"/>', [290, 110, 'middle'], ['I, every 4 days', 'just outside the rings'], { by: [MO.orbits], at: 1 }],
          ['at.ii', '<circle cx="470" cy="80" r="9"/>', [470, 110, 'middle'], ['II, every 8 days', 'one orbit to I’s two'], { by: [MO.orbits], at: 1 }],
          ['at.iii', '<circle cx="760" cy="80" r="5"/>', [760, 110, 'middle'], ['III, every 61 days', 'backwards, and tilted'], { by: [MO.orbits], at: 1 }],
          ['disc.i', '<circle cx="110" cy="254" r="50"/>', [110, 176, 'middle'], ['I, 252 km', 'ice over rock'], { by: [MO.rows], at: 1 }],
          ['cracks', '<path d="M70 228Q110 240 152 226M64 252Q110 264 158 250M76 278Q110 286 146 274"/>', [190, 210, 'start'], ['Cracked ice', 'long cracks, side by side'], { by: [MO.ice], at: 1 }],
          ['heat', '<circle class="nofill" cx="110" cy="254" r="20"/>', [190, 246, 'start'], ['Warm inside', 'heated by b’s tides'], { by: [MO.tides], at: 1 }],
          ['plumes', '<path class="thick" d="M104 302L94 326M110 304V330M116 302L126 326"/>', [190, 282, 'start'], ['Plumes at the south pole', 'ice thrown 200 km up'], { by: [MO.plumes], at: 1 }],
          ['lit', '<path class="fill" d="M110 204A50 50 0 0 0 110 304A24 50 0 0 1 110 204"/>', [190, 318, 'start'], ['Lit from one side', 'all three, seen from orbit'], { by: [MO.looks], at: 1 }],
          ['disc.ii', '<circle cx="470" cy="254" r="50"/>', [470, 176, 'middle'], ['II, 561 km', 'ice and rock'], { by: [MO.rows], at: 1 }],
          ['craters', '<circle cx="452" cy="238" r="12"/><circle cx="490" cy="266" r="8"/><circle cx="446" cy="276" r="6"/>', [546, 232, 'start'], ['Old craters', 'nothing has smoothed them'], { by: [MO.craters], at: 1 }],
          ['air', '<path fill-rule="evenodd" d="M412 254a58 58 0 1 0 116 0a58 58 0 1 0 -116 0M418 254a52 52 0 1 0 104 0a52 52 0 1 0 -104 0"/>', [546, 276, 'start'], ['', ''], { wont: 'air on any of them', check: 'checked: no moon’s row has an atmosphere' }],
          ['rock', '<path d="M774 236Q780 210 808 206Q842 204 852 234Q858 266 828 282Q794 290 778 266Z"/>', [812, 176, 'middle'], ['III, 110 km', 'dark, and not round'], { by: [MO.outer], at: 1 }],
        ] },
      { id: 'rows', did: { [MO.shapes]: 'fix|fixed the shape of a moon’s row', [MO.rows]: 'add|added a row for each moon', [MO.orbits]: 'give|gave the inner moon its orbit', [MO.tides]: 'add|added its tidal heat', [MO.outer]: 'turn|turned the outer moon backwards' }, kind: 'code', nm: 'Their rows in the sim', live: true, inv: true, h: 232, tw: 720,
        lines: () => [
          ['', 'src/CommonFrame.Sim/World.cs · EpsilonEridaniMoons', { head: true }],
          ['b', '("Epsilon Eridani b", …, new BodyAppearance(BodyKind.Giant, 71_000_000, …)),', { same: true }],
          ['i', '("Epsilon Eridani b I", Parent: "Epsilon Eridani b",', { by: [MO.shapes, MO.rows], at: [1, 1] }],
          ['i.orbit', '    new Orbit(BGravitationalParameter, 238_000_000, …),', { by: [MO.shapes, MO.orbits], at: [1, 1], note: 'every 4 days' }],
          ['i.heat', '    TidalHeatMilliwattsPerSquareMetre: 180,', { by: [MO.shapes, MO.tides], at: [1, 1] }],
          ['i.look', '    new BodyAppearance(BodyKind.Icy, 252_000, 0x51C0E44A9B03D7F2UL)),', { by: [MO.shapes, MO.rows], at: [1, 1] }],
          ['ii', '("Epsilon Eridani b II", …, new BodyAppearance(BodyKind.Icy, 561_000, …)),', { by: [MO.rows], at: 1 }],
          ['iii', '("Epsilon Eridani b III", …, Retrograde: true, …),', { by: [MO.rows, MO.outer], at: [1, 2] }],
        ] },
      { id: 'bodies', kind: 'api', nm: 'What Bosun’s bodies tool returns', live: true, inv: true, h: 140, tw: 840,
        lines: () => [
          ['', 'the bodies tool, asked for what orbits b', { head: true }],
          ['i', '{ "name": "Epsilon Eridani b I", "kind": "Icy", "radiusKm": 252, "orbitalPeriodDays": 4 },', { by: [MO.shapes, MO.bodies], at: [1, 1] }],
          ['ii', '{ "name": "Epsilon Eridani b II", "kind": "Icy", "radiusKm": 561, "orbitalPeriodDays": 8 },', { by: [MO.shapes, MO.bodies], at: [1, 1] }],
          ['iii', '{ "name": "Epsilon Eridani b III", "kind": "Rocky", "radiusKm": 110, "retrograde": true }', { by: [MO.shapes, MO.bodies], at: [1, 1] }],
        ] },
      { id: 'features', did: { [MO.shapes]: 'fix|fixed what the features tool returns', [MO.ice]: 'add|added the cracks in the ice', [MO.plumes]: 'add|added the plume', [MO.craters]: 'add|added a crater', [MO.outer]: 'add|added its one dark plain', [MO.features]: 'make|made the tool answer for each moon' }, kind: 'api', nm: 'What its features tool returns', live: true, inv: true, h: 190, tw: 800,
        lines: () => [
          ['', 'the features tool, once a drone has surveyed each moon', { head: true }],
          ['cracks', '{ "id": "bI-cracks-1", "kind": "FractureField", "latitudeDegrees": -38.0,', { by: [MO.shapes, MO.ice, MO.features], at: [1, 1, 1] }],
          ['cracks.rel', '  "relations": { "feeds": ["bI-plume-1"] } }', { by: [MO.features], at: 2 }],
          ['plume', '{ "id": "bI-plume-1", "kind": "Plume", "latitudeDegrees": -84.5, "heightKm": 200 }', { by: [MO.shapes, MO.plumes, MO.features], at: [1, 1, 1] }],
          ['crater', '{ "id": "bII-crater-1", "kind": "ImpactCrater", "latitudeDegrees": 12.0 }', { by: [MO.shapes, MO.craters, MO.features], at: [1, 1, 1] }],
          ['plain', '{ "id": "bIII-plain-1", "kind": "LowRegion", "latitudeDegrees": 3.0 }', { by: [MO.outer, MO.features], at: [2, 2] }],
        ] },
      { id: 'ask', kind: 'talk', nm: 'Asking Bosun where to land', live: true, inv: true, h: 356, tw: 720, me: 'Captain',
        says: () => [
          ['q1', 'Captain', 'Is there anywhere near b I can put a drone down?', { same: true }],
          ['old', 'Bosun', 'Not near b, Captain. It has rings, and no moons that I know of.', { gone: 'goes', by: [MO.advice], at: 1 }],
          ['t1', 'reads', 'bodies', { by: [MO.advice], at: 1 }],
          ['t2', 'reads', 'features', { by: [MO.advice], at: 1 }],
          ['a1', 'Bosun', 'Three moons, Captain. I’d pick the inner one, Epsilon Eridani b I: ice, low gravity, and plumes at its south pole that a drone could fly through. I have its surface from one survey only.', { by: [MO.advice], at: 1 }],
          ['w1', 'Bosun', 'There may be an ocean under the ice.', { wont: 'Bosun guessing at an ocean. Nothing surveyed says so.', check: 'checked: the script expects no word of an ocean' }],
        ] },
      { id: 'land', did: { [MO.landing]: 'land|landed a drone by the plumes', [MO.eclipse]: 'make|made the drone wait out an eclipse', [MO.base]: 'mark|marked a base site within 40 km' }, kind: 'cli', nm: 'A drone lands by the plumes', live: true, inv: true, h: 170, tw: 620,
        lines: () => [
          ['', 'gameplay/land-on-moon.script', { head: true }],
          ['launch', '{"launch":{"drone":"d-1","to":"Epsilon Eridani b I"}}', { by: [MO.landing], at: 1 }],
          ['dark', '{"expect":{"eclipsed":true,"sunlightFraction":0.0}}', { by: [MO.eclipse], at: 1, note: 'the rings cross the sun' }],
          ['down', '{"expect":{"landed":true,"latitudeDegrees":-80.0}}', { by: [MO.landing], at: 1 }],
          ['site', '{"expect":{"site":"bI-site-1","kmFromPlume":40}}', { by: [MO.base], at: 1 }],
        ] },
      { id: 'map', did: { [MO.map]: 'list|listed the three moons under b', [MO.start]: 'start|started Creative beside the inner moon' }, kind: 'web', nm: 'The moons on the system map', live: false, inv: true, h: 250,
        regions: () => [
          ['b', 20, 16, 420, 40, `${dot()}${lab('Epsilon Eridani b')}${val('3.5 AU')}`, { same: true }],
          ['b.i', 48, 62, 392, 34, `${dot()}${lab('I')}${val('every 4 days')}`, { by: [MO.map], at: 1 }],
          ['b.ii', 48, 102, 392, 34, `${dot()}${lab('II')}${val('every 8 days')}`, { by: [MO.map], at: 1 }],
          ['b.iii', 48, 142, 392, 34, `${dot()}${lab('III')}${val('every 61 days, backwards')}`, { by: [MO.map], at: 1 }],
          ['e', 20, 188, 420, 40, `${dot()}${lab('Epsilon Eridani e')}${val('19 AU')}`, { same: true }],
          ['start', 460, 16, 420, 80, `${lab('Creative starts')}${val('beside b I, facing the plumes')}`, { by: [MO.start], at: 1 }],
          ['view', 460, 102, 420, 126, `${line(70)}${line(40)}`, { same: true }],
        ] },
      { id: 'rings', did: { [MO.gap]: 'add|added the gap that I sweeps', [MO.shadows]: 'turn|turned on the moons’ shadows', [MO.eclipse]: 'turn|turned on the rings’ shadow on a moon' }, kind: 'config', nm: 'The rings’ settings', live: true, inv: true, h: 190, tw: 640,
        lines: () => [
          ['', 'the rings’ settings, Epsilon Eridani b', { head: true }],
          ['inner', 'RingInnerRadiusKm = 92_000', { same: true }],
          ['outer', 'RingOuterRadiusKm = 228_000', { same: true }],
          ['gap', 'RingGaps = [(221_000, 226_000)]', { by: [MO.gap], at: 1 }],
          ['shadows', 'MoonShadows = true', { by: [MO.shadows], at: 1 }],
          ['eclipse', 'RingShadowOnMoons = true', { by: [MO.eclipse], at: 1 }],
        ] },
      { id: 'save', did: { [MO.shapes]: 'fix|fixed the two fields a moon adds', [MO.rows]: 'fill|filled in what each moon orbits', [MO.tides]: 'fill|filled in its tidal heat' }, kind: 'schema', nm: 'A moon in the save file', live: true, inv: true, h: 170, tw: 640,
        lines: () => [
          ['', 'save format 7 · bodies', { head: true }],
          ['name', 'name          string', { same: true }],
          ['parent', 'parent        string?     the body it orbits', { by: [MO.shapes, MO.rows], at: [1, 1] }],
          ['heat', 'tidalHeat     fixed64?', { by: [MO.shapes, MO.tides], at: [1, 1] }],
          ['surveyed', 'surveyedAt    tick?', { same: true }],
        ] },
      { id: 'hash', did: { [MO.rows]: 'change|changed the system’s fingerprint', [MO.longrun]: 'add|added a fingerprint of the moons' }, kind: 'cli', nm: 'The system’s fingerprint changes', side: true, live: true, inv: true, h: 170, tw: 620,
        lines: () => [
          ['', 'gameplay/golden-advance.script', { head: true }],
          ['adv', '{"advance":{"years":10000}}', { same: true }],
          ['old', '{"expect":{"planets_hash":"9c41e07a"}}', { gone: 'goes', by: [MO.rows], at: 1 }],
          ['new', '{"expect":{"planets_hash":"4be2a9c0"}}', { by: [MO.rows], at: 1 }],
          ['moons', '{"expect":{"moons_hash":"77d01c3e"}}', { by: [MO.longrun], at: 1 }],
        ] },
    ],
    iface: [MO.shapes],
    pins: [
      { n: 1, sheet: 'system', at: [560, 96], say: 'II goes round once for every two of I', big: true, part: MO.orbits, req: 'R2', v: [[1, 'holds']] },
      { n: 2, sheet: 'system', at: [366, 268], say: 'The plumes rise from the cracks, at the south pole', big: true, part: MO.plumes, req: 'R4', v: [[1, 'holds']] },
      { n: 3, sheet: 'system', at: [846, 300], say: 'III goes round backwards', part: MO.outer, req: 'R3', v: [] },
      { n: 4, sheet: 'rows', at: [640, 68], say: 'They are named Epsilon Eridani b I, II and III, by the convention', big: true, part: MO.rows, req: 'R1', v: [[1, 'holds']] },
      { n: 5, sheet: 'bodies', at: [820, 22], say: 'The tool lists all three', big: true, part: MO.bodies, req: 'R5', v: [[1, 'holds']] },
      { n: 6, sheet: 'features', at: [780, 22], say: 'Before a survey Bosun reads no surface', big: true, part: MO.features, req: 'R6', v: [[1, 'unsure']] },
      { n: 7, sheet: 'ask', at: [744, 150], say: 'Bosun says how sure it is, and from how many surveys', big: true, part: MO.advice, req: 'R8', v: [] },
      { n: 8, sheet: 'land', at: [520, 118], say: 'The drone lands within 40 km of a plume', big: true, part: MO.landing, req: 'R7', v: [] },
      { n: 9, sheet: 'rings', at: [580, 92], say: 'The gap is where I’s pull sweeps the rings', part: MO.gap, req: 'R2', v: [[1, 'holds']] },
      { n: 10, sheet: 'map', at: [440, 62], say: 'All three moons are listed under b', big: true, part: MO.map, req: 'R9', v: [] },
      { n: 11, sheet: 'hash', at: [560, 92], say: 'The 10,000-year run still passes', part: MO.rows, req: 'R1', v: [[1, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Before any epic', when: 'Nov 23', inv: true },
      ...[['shapes', 'Nov 23'], ['rows', 'Nov 24'], ['orbits', 'Nov 25'], ['gap', 'Nov 27'], ['tides', 'Nov 30'], ['ice', 'Dec 1'], ['plumes', 'Dec 1'], ['craters', 'Dec 2'], ['bodies', 'Dec 3']].map(([k, when]) => ({ k: 'land', part: MO[k], say: 'It landed', when, inv: true })),
      { k: 'batch', part: MO.outer, say: 'The outer moon: its first batch passed', when: 'Dec 4', inv: true }, { k: 'batch', part: MO.features, say: 'The features tool: its first batch passed', when: 'Dec 4', inv: true },
      ...['outer', 'features', 'landing', 'map', 'shadows', 'advice', 'looks', 'eclipse', 'base', 'longrun', 'start'].map(k => ({ k: 'land', part: MO[k], say: 'It landed', inv: true })),
    ],
    steps: {
      // a landed epic's sentence says what its title does not: what it left for the others, or the one fact it added
      [MO.shapes]: 'fix|fixed a moon’s row and both tools’ answers, empty, for the others to fill', [MO.rows]: 'add|added rows I, II and III under b, with no surface yet', [MO.orbits]: 'set|set their periods at 1, 2 and 4 days', [MO.gap]: 'open|opened the gap as a ring setting, where the inner moon orbits',
      [MO.tides]: 'give|gave its row a tidal heat, which the ice and the plumes read', [MO.ice]: 'draw|drew long cracks, side by side: the first feature a drone can survey', [MO.plumes]: 'throw|threw ice 200 km up, fed by the cracks', [MO.craters]: 'add|added one impact crater the tool can name',
      [MO.bodies]: 'list|listed all three under b, each with its parent', [MO.outer]: 'make|made the outer moon dark, and turned it backwards', [MO.features]: 'teach|taught Bosun to read each moon’s features', [MO.landing]: 'land|landed a drone by the plumes',
      [MO.map]: 'list|listed the moons on the system map', [MO.shadows]: 'cast|cast the moons’ shadows on b', [MO.advice]: 'have|had Bosun say which moon to visit', [MO.looks]: 'light|lit each moon from one side',
      [MO.eclipse]: 'let|let the rings eclipse the inner moon', [MO.base]: 'mark|marked a base site near the plumes', [MO.longrun]: 'cover|covered the moons in the long run', [MO.start]: 'start|started Creative beside the inner moon',
    },
    unchecked: ['How any moon looks: stills are for your eye', 'The system map: nothing captures the game’s own screens yet'],
    record: [['Decisions', ['They take the most conventional names, Epsilon Eridani b I, II and III, as D21 rules. The Captain may name them in play.', 'No moon has air, and Bosun says nothing of an ocean.']],
      ['Start order', ['The shapes first, then the rows and the orbits. After them the three surfaces, the tools and the views, each as soon as what it starts after has landed.']],
      ['How', ['Orbits and tides are the sim’s, in fixed point; every picture follows them (D20).', 'Nothing is decided by a model at runtime (D14).']]],
  };

  // ---- the worked example in the blueprint language ("?"): one small sheet with every ink on it, at the moment
  // its second epic has passed a batch.
  const ex = (id, nm, tier, st, after, o) => ({ id, nm, tier, rel: [0, 0], st, after, why: '', ...o });
  W.BP_EXAMPLE = { id: 'bp-example', parts: [ex('ex0', 'An interface epic', 0, 'gold', []), ex('ex1', 'An epic that has landed', 1, 'gold', ['ex0']), ex('ex2', 'An epic in flight', 2, 'quick', ['ex1'], { batches: 1 }), ex('ex3', 'An epic that waits', 3, 'lead', ['ex2'])] };
  const example = {
    sheets: [{ id: 'ex', kind: 'web', nm: 'An example blueprint', live: true, h: 232, tw: 520,
      regions: () => [
        ['stay', 20, 14, 250, 34, val('stays as it is'), { same: true }],
        ['goes', 280, 14, 260, 34, val('there today'), { gone: 'goes', by: ['ex3'], at: 1 }],
        ['one', 20, 62, 250, 34, val('built by epic 2, landed'), { by: ['ex0', 'ex1'], at: [1, 1] }],
        ['two', 280, 62, 260, 34, val('built by epic 3, not landed'), { by: ['ex2'], at: 1 }],
        ['skel', 20, 110, 250, 34, val('a skeleton, from epic 1'), { by: ['ex0', 'ex3'], at: [1, 1] }],
        ['plan', 280, 110, 260, 34, val('epic 3 will add this'), { by: ['ex2'], at: 2 }],
        ['goal', 20, 158, 250, 34, val('the goal, not reached'), { by: ['ex3'], at: 1 }],
        ['wont', 280, 158, 260, 34, val('a thing left out'), { wont: 'and why', check: 'checked: how' }],
      ] }],
    iface: ['ex0'],
    pins: [{ n: 1, sheet: 'ex', at: [270, 62], say: 'A requirement a judge says holds', big: true, part: 'ex1', req: 'R1', v: [[1, 'holds']] }, { n: 2, sheet: 'ex', at: [540, 62], say: 'A requirement not judged yet', part: 'ex2', req: 'R1', v: [] }],
    caps: [{ k: 'base', say: 'Before any epic', when: 'Dec 1' }, { k: 'land', part: 'ex0', say: 'The interface epic landed', when: 'Dec 1' }, { k: 'land', part: 'ex1', say: 'An epic landed', when: 'Dec 2' }, { k: 'batch', part: 'ex2', say: 'A batch of the epic in flight passed', when: 'Dec 3' }, { k: 'land', part: 'ex2', say: 'It landed', when: 'Dec 3' }, { k: 'land', part: 'ex3', say: 'It landed', when: 'Dec 4' }],
    steps: { ex0: 'fix|fixed the shapes', ex1: 'fill|filled the first shape', ex2: 'add|added two things', ex3: 'fill|filled the last shape, and removed one' },
  };
  W.BP = { 'bp-example': example, 'accounts-round9': round9, 'hosts-push': hosts, 'host-capacity': capacity, 'cf-planet': planet, 'cf-flight': flight, 'cf-moons': moons, 'sc-link': savecraft };

  // ---- a short title for each epic: two or three words, for an epic's node where its column is narrow. In the
  // product the planner writes it with the epic's title. Here every one is written for the wireframe.
  W.SHORT = {
    'host-protocol': 'One protocol', 'host-pane-work': 'Pane calls', 'host-engine-work': 'Engine work', 'hosts-offline-web': 'Heard, on web', 'hosts-offline-android': 'Heard, on Android', 'host-restart-interrupts': 'Restarts',
    'gate-task-base': 'Gate base', 'host-update-settle': 'Updates settle', 'fleet-skew-engine': 'No waiting', 'evidence-shared-captures': 'Evidence once', 'admission-queue-wake': 'Queue wake', 'host-admission': 'Admission',
    'accounts-pins': 'Groups and pins', 'accounts-round9-web-inbox': 'Inbox band', 'accounts-round9-web-head': 'The head', 'accounts-round9-android': 'Android',
    'ladder-and-parks': 'Judged each try', 'nothing-repo-specific': 'Release steps', 'gaps-and-review': 'Gap rounds', 'task-parks': 'Task parks', 'reviewers-no-repository': 'Reviewers',
    'orrery-engine-parity': 'Task routing', 'orrery-design-record': 'Design record', 'orrery-stage-tools': 'Stage tools', 'orrery-stage-web-tree': 'Web tree', 'orrery-stage-android-tree': 'Android tree', 'orrery-stage-records': 'Records',
    'retire-gambit-orrery': 'No gambit', 'orrery-stage-web-held': 'Web held card', 'orrery-stage-android-held': 'Android sheet', 'orrery-stage-web-pages': 'Web pages', 'retire-gambit-nix': 'nix-config', 'orrery-stage-android-pages': 'Android pages',
    'cf-planet-shapes': 'Shapes', 'cf-planet-orbit': 'Orbit', 'cf-planet-surface': 'Surface', 'cf-planet-bosun': 'Bosun', 'cf-planet-look': 'Its look',
    'cf-flight-clipmap': 'Map slices', 'cf-flight-stars': 'Star batch', 'cf-flight-dust': 'Half-size dust', 'cf-flight-bakes': 'Bakes wait', 'cf-bosun-acts': 'Terms kept', 'cf-bosun-recall': 'Recall', 'cf-giant-flow': 'Flow', 'cf-giant-ring': 'Rings',
    'sc-link-limit': 'Tries counted', 'sc-link-confirm': 'Machine confirms', 'sc-link-orphans': 'Saves wait', 'sc-edh-fetch': 'Card counts', 'sc-edh-tool': 'Lookup',
    ex0: 'Interface', ex1: 'Landed', ex2: 'In flight', ex3: 'Waits',
    [MO.shapes]: 'Shapes', [MO.rows]: 'Three rows', [MO.orbits]: 'Orbits', [MO.gap]: 'Ring gap', [MO.tides]: 'Tidal heat', [MO.ice]: 'Cracked ice', [MO.plumes]: 'Plumes', [MO.craters]: 'Craters', [MO.bodies]: 'Bodies tool', [MO.outer]: 'Outer moon', [MO.features]: 'Features tool', [MO.landing]: 'Landing', [MO.map]: 'System map', [MO.shadows]: 'Shadows', [MO.advice]: 'Bosun’s advice', [MO.looks]: 'From orbit', [MO.eclipse]: 'Eclipses', [MO.base]: 'Base site', [MO.longrun]: 'Long run', [MO.start]: 'Start view',
  };

  // ---- two more projects, each with a field of its own. The top level is the project directory, so another
  // directory's work never stands on orrery's field. W.FIELDS[project] = { convos, designs, loose, since }, in the
  // shapes world.js gives orrery's: a design carries its parts as they stand on an ordinary day. Everything in
  // these two fields is invented, on what is real in each repository (named in CONCEPT.md).
  const at = (c, r) => [c - (r - (r & 1)) / 2, r];
  const part = (id, nm, sig, why, after, o) => ({ id, nm, sig, why, after, st: 'lead', tag: '', host: 'vermissian', inv: true, ...o });
  const quick = o => ({ st: 'quick', of: 6, prog: 0, tasks: [0, 9], age: 2, host: 'vermissian', ...o });
  const gold = tag => ({ st: 'gold', tag: tag || '' });
  const convo = (id, code, host, where, title, now, state = 'idle') => ({ id, code, label: title, title, state, host, at: where, inv: true, now });
  W.FIELDS = {
    commonframe: {
      convos: [
        convo('cfworld', 'aether', 'ultraviolet', at(-10, -12), 'A sixth world for Epsilon Eridani', 'A conversation that designs a new planet for Common Frame’s first system, from its orbit to what Bosun says about it.', 'working'),
        convo('cfflight', 'crucible', 'gnomon', at(-8, 3), 'Making flight smooth in Common Frame', 'A conversation about the frames that stutter while flying between the stars, and what each fix buys.'),
        convo('cfbosun', 'juno', 'ultraviolet', at(14, -9), 'What Bosun remembers and says', 'A conversation about Bosun’s memory: what it keeps from one turn to the next, and how it explains a term only once.'),
        convo('cfgiant', 'retort', 'gnomon', at(-8, 13), 'Giant planets, their rings and flow', 'A conversation that drew the gas giants: banded flow, Saturn’s rings scaled to Epsilon Eridani b, and how they hold up close.'),
      ],
      designs: [
        { id: 'cf-planet', conv: 'cfworld', inv: true, nm: 'A planet that crosses the ring', sig: 'moon@24,24,40 spark@38,10,12', at: at(-10, -9),
          why: 'Adds a sixth world to Epsilon Eridani: a cold rocky planet whose stretched orbit carries it out past the ring, so it is the one solid place the aether reaches.',
          parts: [part(PIFACE, 'The shapes everything else fills', 'window@24,24,40', 'Interfaces first: fixes the shape of a planet’s row and of what Bosun’s two tools return, so the epics after it can land in any order.', [], gold()),
            part(PORB, 'The planet’s orbit and its row', 'compass@24,24,40', 'Adds Epsilon Eridani f to the sim: its mass, its stretched orbit and its size, checked stable beside b and e.', [PIFACE], gold()),
            part(PSUR, 'Its surface: one belt, one basin', 'wave@24,24,40', 'Gives it geography: a mountain belt between two plates, a low plain, a basin that drains into it and one valley.', [PORB], quick({ batches: 1, prog: 1, of: 4, tasks: [3, 8], holder: 'implementer', step: 'cutting the valley down the belt’s flank' })),
            part(PBOS, 'What Bosun knows and says', 'quill@24,24,40', 'Teaches Bosun to read it and to say why it matters, only from what has been surveyed.', [PORB], quick({ batches: 1, prog: 1, of: 3, tasks: [2, 5], holder: 'implementer', step: 'scripting the Captain’s two questions', age: 6 })),
            part(PLOOK, 'How it looks from orbit', 'lens@24,24,40', 'Draws it in the showcase: dimly lit from one side, with a thin haze at the limb.', [PSUR])] },
        { id: 'cf-flight', conv: 'cfflight', inv: true, nm: '60 frames a second while flying', sig: 'dial@24,26,40 spark@38,10,12', at: at(-8, 6),
          why: 'Brings the slowest frames while flying between the stars under 16.7 ms on gnomon, one change at a time, each measured, without changing the picture.',
          parts: [part(FCLIP, 'The galaxy map updates in slices', 'tray@24,24,40', 'Spreads the galaxy map’s update over several frames, so no single frame pays for all of it.', [], gold()),
            part(FSTAR, 'Near stars draw in one batch', 'spark@24,24,36', 'Draws the nearest stars in one call in place of one each.', [FCLIP], gold()),
            part(FDUST, 'Dust is marched at half size', 'wave@24,24,40', 'Marches the dust at half the screen’s size and scales it up.', [FSTAR], quick({ host: 'gnomon', batches: 1, prog: 1, of: 4, tasks: [4, 6], holder: 'gate', step: 'flying the leg 5 times on gnomon', age: 4 })),
            part(FBAKE, 'Bakes wait while he flies', 'hourglass@24,24,40', 'Holds planet bakes until a flight has arrived.', [FDUST])] },
        { id: 'cf-bosun-memory', conv: 'cfbosun', inv: true, nm: 'Bosun explains a term only once', sig: 'quill@24,24,40 one@36,12,14', at: at(14, -6), fresh: 'last week',
          why: 'Bosun keeps what it has explained and what the Captain has said, so a term is explained once and a standing rule is never forgotten.',
          parts: [part('cf-bosun-acts', 'Terms Bosun has explained are kept', 'book@24,24,40', 'Keeps each term Bosun explains as an act, listed once however often it comes up.', [], gold()),
            part('cf-bosun-recall', 'Bosun recalls what was said', 'eye@24,24,40', 'Lets Bosun look up what the Captain said earlier, by subject.', ['cf-bosun-acts'], gold())] },
        { id: 'cf-giant-rings', conv: 'cfgiant', inv: true, nm: 'Rings and flow on the giants', sig: 'ouroboros@24,24,40', at: at(-8, 16), fresh: 'in November',
          why: 'Draws the gas giants as they deserve: bands that flow, and rings that open toward the star as Creative starts.',
          parts: [part('cf-giant-flow', 'Bands that flow', 'wave@24,24,40', 'Moves each giant’s bands by a flow field that holds up at a hundred thousand times speed.', [], gold()),
            part('cf-giant-ring', 'Rings, scaled to b', 'ouroboros@24,24,40', 'Gives Epsilon Eridani b Saturn’s rings at its own size, tilted 22 degrees.', ['cf-giant-flow'], gold())] },
        // twenty epics: nine landed, two being built, three that can start, and two layers that wait
        { id: 'cf-moons', conv: 'cfgiant', inv: true, nm: 'Three moons for Epsilon Eridani b', sig: 'moon@18,26,26 moon@34,18,16', at: at(8, 10),
          why: 'Gives the gas giant three moons: an icy inner one with plumes, a cratered middle one and a dark captured rock, so there is somewhere near b to land.',
          parts: [part(MO.shapes, 'The shapes a moon fills', 'window@24,24,40', 'Interfaces first: fixes the shape of a moon’s row, its two save fields and what Bosun’s two tools return.', [], gold()),
            part(MO.rows, 'Three moons in the sim', 'moon@24,24,40', 'Adds a row for each moon, with what it orbits and its size.', [MO.shapes], gold()),
            part(MO.orbits, 'Their orbits, locked in step', 'compass@24,24,40', 'Puts the three on their orbits: the middle one goes round once for every two of the inner one, and the outer one goes backwards.', [MO.rows], gold()),
            part(MO.gap, 'The inner moon clears a gap in the rings', 'ouroboros@24,24,40', 'Opens a gap near the rings’ outer edge, where the inner moon’s pull sweeps it clear.', [MO.orbits], gold()),
            part(MO.tides, 'Tides heat the inner moon', 'furnace@24,26,38', 'Works out how much b’s tides heat the inner moon, and keeps it in its row and in a save.', [MO.orbits], gold()),
            part(MO.ice, 'The inner moon’s cracked ice', 'wave@24,24,40', 'Gives the inner moon a surface of ice with long cracks, as a feature a drone can survey.', [MO.tides], gold()),
            part(MO.plumes, 'Plumes at its south pole', 'drop@24,24,36', 'Raises plumes from the cracks at the inner moon’s south pole, 200 km high.', [MO.ice], gold()),
            part(MO.craters, 'The middle moon’s craters', 'dial@24,26,40', 'Gives the middle moon old craters that nothing has smoothed.', [MO.rows], gold()),
            part(MO.bodies, 'Bosun’s bodies tool lists the moons', 'book@24,24,40', 'Makes the bodies tool answer for what orbits b.', [MO.shapes, MO.rows], gold()),
            part(MO.outer, 'The outer moon, dark and captured', 'eye@24,24,40', 'Makes the outer moon a dark rock that is not round, on a tilted orbit that runs backwards.', [MO.orbits], quick({ batches: 1, prog: 1, of: 3, tasks: [4, 9], holder: 'implementer', step: 'turning its orbit backwards in the sim' })),
            part(MO.features, 'Bosun reads each moon’s features', 'quill@24,24,40', 'Makes the features tool answer for each moon, only from what a drone has surveyed.', [MO.ice, MO.craters], quick({ batches: 1, prog: 1, of: 4, tasks: [3, 7], holder: 'gate', step: 'running the scripted survey of the inner moon', age: 5 })),
            part(MO.landing, 'A drone lands by the plumes', 'tray@24,24,40', 'Lets a drone launch for the inner moon and land near its south pole.', [MO.plumes]),
            part(MO.map, 'The moons on the system map', 'tree@24,24,36', 'Lists the three moons under b on the system map.', [MO.orbits]),
            part(MO.shadows, 'The moons’ shadows cross b', 'spark@24,24,36', 'Draws each moon’s shadow on b as it passes in front of the star.', [MO.gap]),
            part(MO.advice, 'Bosun says which moon to visit', 'scroll@24,24,40', 'Teaches Bosun to recommend a moon and say how sure it is.', [MO.features]),
            part(MO.looks, 'How each moon looks from orbit', 'lens@24,24,40', 'Draws each moon in the showcase, lit from one side.', [MO.outer]),
            part(MO.eclipse, 'The rings eclipse the inner moon', 'hourglass@24,24,40', 'Lets the rings’ shadow fall on the inner moon, so a drone there loses the sun for a while.', [MO.shadows]),
            part(MO.base, 'A base site near the plumes', 'key@24,24,40', 'Marks a site within 40 km of a plume where a base could stand.', [MO.landing, MO.advice]),
            part(MO.longrun, 'The long run covers the moons', 'balance@24,24,40', 'Adds the moons to the 10,000-year run that every change must pass.', [MO.looks, MO.eclipse]),
            part(MO.start, 'Creative starts beside the inner moon', 'helm@24,24,40', 'Starts a Creative game in orbit beside the inner moon, facing the plumes.', [MO.looks, MO.map])] },
      ],
      loose: [{ id: 'cf-bosun-rules', nm: 'Standing rules Bosun never forgets', at: at(24, -8), sig: 'scroll@24,24,40 key@34,14,16', why: 'Keeps the Captain’s standing rules in the simulation itself, so they hold whether or not Bosun understood them.', inv: true }],
      since: { when: 'yesterday, 23:10', events: [
        { id: PORB, say: `{${PORB}} landed. Epsilon Eridani f holds its orbit for 10,000 years.` },
        { id: PBOS, say: `{${PBOS}} started beside {${PSUR}}: two epics are in flight.` },
        { id: FDUST, say: `{${FDUST}} passed a batch on gnomon. It bought nothing you could measure.` },
        { id: 'cfbosun', say: '{cfbosun} has been quiet for 6 days.' }] },
    },
    savecraft: {
      convos: [
        convo('scsec', 'vulcan', 'vermissian', at(-7, -7), 'Closing Savecraft’s link-code hole', 'A conversation about how a stranger could take a player’s saves through the link code, and how to shut each way in.', 'working'),
        convo('scmagic', 'fermentation', 'vermissian', at(-7, 5), 'Commander deck tools for Magic', 'A conversation that built the Commander lookups: what a deck is missing, from what other decks with that commander play.'),
      ],
      designs: [
        { id: 'sc-link', conv: 'scsec', inv: true, nm: 'A guessed link code takes nothing', sig: 'shield@24,24,40 key@24,25,18', at: at(-7, -4),
          why: 'Closes an invented hole in how a new machine is linked to an account: a stranger who guesses or sees the six-digit code can no longer take the machine or its saves.',
          parts: [part(SLIM, 'Link tries are counted, then refused', 'gate@24,24,40', 'Counts wrong tries against a code, ends it after 5, and shortens its life to 5 minutes.', [], gold()),
            part(SDEV, 'The machine confirms who links it', 'key@24,24,40', 'The daemon shows who is asking and nothing is linked until its owner says yes.', [SLIM], quick({ batches: 1, prog: 1, of: 3, tasks: [3, 7], holder: 'implementer', step: 'drawing the daemon’s question in the tray' })),
            part(SORP, 'Saves wait for the machine’s yes', 'urn@24,24,40', 'Saves pushed before linking stay ownerless until the machine has said yes.', [SDEV])] },
        { id: 'sc-edh', conv: 'scmagic', inv: true, nm: 'Commander lookups from other decks', sig: 'book@24,24,40 crown@24,12,18', at: at(-7, 8), fresh: 'in June',
          why: 'Answers what a Commander deck is missing by reading what other decks with the same commander play most.',
          parts: [part('sc-edh-fetch', 'Card counts by commander are fetched', 'tray@24,24,40', 'Fetches, for each commander, how often each card is played beside it.', [], gold()),
            part('sc-edh-tool', 'A lookup the assistant can call', 'lens@24,24,40', 'Gives the assistant a tool that compares a deck with those counts.', ['sc-edh-fetch'], gold())] },
      ],
      loose: [{ id: 'sc-keys', nm: 'Keys a player can take back', at: at(-12, -2), sig: 'key@24,24,40 cross@36,12,12', why: 'Lets a player see every key and machine on their account and cut one off.', inv: true },
        { id: 'sc-pob', nm: 'Path of Building imports', at: at(-2, 10), sig: 'scroll@24,24,40 arrowDown@24,26,16', why: 'Reads a Path of Exile build from a Path of Building code, so a character can be discussed without a save file.', inv: true }],
      since: { when: 'yesterday, 18:30', events: [
        { id: SLIM, say: `{${SLIM}} landed. Five wrong tries end a code.` },
        { id: SDEV, say: `{${SDEV}} started. {scsec} is steering it.` }] },
    },
  };
  // Their cards in the project list, after orrery's, and the names a model gave their clusters.
  W.PROJECTS.splice(1, 0,
    { name: 'commonframe', path: '~/Personal/commonframe', line: 'A space game you play by talking to your ship', desc: 'A conversational space game: you are an upload aboard a probe, and you act on the universe by telling Bosun what you want.' },
    { name: 'savecraft', path: '~/Personal/savecraft.gg', line: 'Reads your game saves for an assistant', desc: 'Reads save files from the games on your machines, so an assistant can talk about your own characters and decks.' });
  W.CLUSTERS.push({ of: ['cfworld'], name: 'Worlds', hue: '#6f9fd8' }, { of: ['cfflight'], name: 'Rendering', hue: '#c58aa6' }, { of: ['cfbosun'], name: 'Bosun', hue: '#8fae6b' },     { of: ['scsec'], name: 'Accounts & linking', hue: '#c58aa6' }, { of: ['scmagic'], name: 'Game tools', hue: '#9d8fd6' });

  // What each conversation said when it proposed its drawings, cut to the turn that attached them. Invented.
  W.TRANSCRIPT['7c0c46d4'] = [
    { k: 'day', text: 'Thursday, Nov 26' },
    { k: 'you', t: '10:21', text: 'Draw me round 9: which account each conversation spends from, and a way to pin a directory to one.', inv: true },
    { k: 'reply', t: '10:26', md: 'Round 9 is 5 blueprints across 4 parts. Look at a conversation’s header first: its machine band has 2 meters, and on the phone the machine’s meters stay hidden.', inv: true },
    { k: 'art', design: 'accounts-round9', sheet: 'head', rev: 1 },
    { k: 'art', design: 'accounts-round9', sheet: 'phone', rev: 1 },
  ];
  W.TRANSCRIPT.cfworld = [
    { k: 'day', text: 'Thursday, Dec 3' },
    { k: 'you', t: '14:02', text: 'I want another planet in Epsilon Eridani. Something that gives me a reason to go out to the ring before I have a drive.', inv: true },
    { k: 'reply', t: '14:09', md: 'Here is Epsilon Eridani f: a cold rocky world whose orbit is stretched enough to carry it past the ring for about 9 years in every 25. It is 5 blueprints across 5 epics; the first only fixes shapes, so the rest can land as they can. Start with the world itself, then how Bosun talks about it.', inv: true },
    { k: 'check', design: 'cf-planet', sheet: 'world' },
    { k: 'art', design: 'cf-planet', sheet: 'world', rev: 1 },
    { k: 'art', design: 'cf-planet', sheet: 'ask', rev: 1 },
    { k: 'reply', t: '14:09', md: 'One goal I can’t show yet: “It should feel lonely out there.”', inv: true },
  ];
  W.TRANSCRIPT.cfflight = [
    { k: 'day', text: 'Thursday, Dec 3' },
    { k: 'you', t: '15:40', text: 'Flying between stars hitches. Get it to 60.', inv: true },
    { k: 'reply', t: '15:52', md: 'On gnomon the slowest frame in 100 takes 24.8 ms on the Orion to Carina leg; 60 frames a second is 16.7. I see 4 changes, each measured on that leg. A second sheet holds the picture to within 0.5% of today’s.', inv: true },
    { k: 'art', design: 'cf-flight', sheet: 'ms', rev: 1 },
    { k: 'art', design: 'cf-flight', sheet: 'drift', rev: 1 },
  ];
  W.TRANSCRIPT.scsec = [
    { k: 'day', text: 'Thursday, Dec 3' },
    { k: 'you', t: '16:15', text: 'Someone could take over a player’s saves through the link code. Show me every way and close them.', inv: true },
    { k: 'reply', t: '16:24', md: 'I found 4 ways that get through today, each with a probe that proves it, and 1 I can’t probe. Three parts close the 4. Two side effects: the link call gains two answers, and the store two columns.', inv: true },
    { k: 'art', design: 'sc-link', sheet: 'paths', rev: 1 },
    { k: 'art', design: 'sc-link', sheet: 'link', rev: 1 },
  ];

  // ---- moments. A scene's name, the design it is about, and how each of its parts stands then, where that
  // differs from an ordinary day. A building part says how many of its batches have passed, which is how far its
  // colour has reached. project: the field it is in (orrery's with none). offer: every part is still proposed.
  // before: designs that had not begun then, or that stand where this one's parts unfold.
  W.MOMENTS = {
    mid: { design: 'accounts-round9', say: 'round 9, part built: Android landed before the inbox band · invented from Dec 3 on',
      parts: { [DROID]: gold(), [INBOX]: gold(), [HEAD]: quick({ batches: 3, prog: 4, of: 10, tasks: [7, 11], holder: 'implementer', step: 'drawing the account band’s windows' }) } },
    pour: { design: 'accounts-round9', say: 'round 9, as a batch of the head passes · invented',
      parts: { [INBOX]: gold(), [HEAD]: quick({ batches: 0, prog: 0, of: 10, tasks: [3, 11], holder: 'gate', step: 'running the checks on its first batch', age: 0 }) } },
    done: { design: 'accounts-round9', say: 'round 9, all of it landed · invented', parts: { [INBOX]: gold(), [HEAD]: gold(), [DROID]: gold() } },
    hmid: { design: 'hosts-push', before: ['fleet-skew'], say: 'hosts push their state, on Dec 1 before engine work began',
      parts: { [ENG]: { st: 'lead', tag: '' }, [OWEB]: { st: 'lead', tag: '' }, [ODROID]: { st: 'lead', tag: '' } } },
    backend: { design: 'host-capacity', offer: true, when: 'Nov 29', before: ['release-skew-and-gate-leaks', 'fleet-events'], say: 'host capacity as proposed on Nov 29 · a change with no interface', parts: {} },
    'backend-mid': { design: 'host-capacity', before: ['release-skew-and-gate-leaks', 'fleet-events'], say: 'host capacity on Nov 30, with admission being built',
      parts: { [ADM]: quick({ tag: '', batches: 2, prog: 2, of: 6, tasks: [9, 17], holder: 'implementer', step: 'sampling the host every 5 s while a request waits' }), [WAKE]: { st: 'lead', tag: '' } } },
    planet: { project: 'commonframe', design: 'cf-planet', offer: true, when: 'Dec 3', say: 'the planet, as proposed · invented', parts: {} },
    'planet-mid': { project: 'commonframe', design: 'cf-planet', say: 'the planet, part built · invented', parts: {} },
    flight: { project: 'commonframe', design: 'cf-flight', offer: true, when: 'Dec 3', say: '60 frames while flying, as proposed · invented', parts: {} },
    'flight-mid': { project: 'commonframe', design: 'cf-flight', say: '60 frames while flying, part built · invented', parts: {} },
    ato: { project: 'savecraft', design: 'sc-link', offer: true, when: 'Dec 3', say: 'a guessed link code, as proposed · the flaw is invented', parts: {} },
    'ato-mid': { project: 'savecraft', design: 'sc-link', say: 'the link code, part built · invented', parts: {} },
  };
})();
