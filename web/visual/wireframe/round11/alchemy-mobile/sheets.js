// Round 11, "blueprint": what each design's blueprints show. W.BP[design] = { sheets, pins, caps, held, strayed,
// record }.
//   sheets  one artifact each. kind picks the drawing; live says a capture of this kind exists in the project, so
//           the sheet fills; side marks a side effect; restyled is the capture at which a part changed its style
//           files and left its outline as it was. A region is [key, …where, what, { by, at, was, gone, same,
//           wont, varies, drawn, merged, check }]: by is the part (or parts) that change it, at the capture at
//           which each first did. wont is why a thing won't be built, check how that is checked, unck that nothing
//           can check it.
//   pins    { n, sheet, at: [x, y], say, part, req, big, v: [[capture, verdict]] }.
//   caps    the series: the base, then each passed batch and each landing, in order. k is base, batch, land, gap
//           (no capture was kept) or recut (the capture command changed; earlier steps do not compare).
//   held    what must read the same after every part; off marks what no capture reaches.
// Real: the two Orrery designs, their parts, start order, tags and requirements; Hookshot's contract, its scene,
// its base figure and its band. Invented, marked † where drawn: batch counts and dates after Dec 3, verdicts,
// what strayed, the log line, the terminal screen, wire names in the request, the security contract, and every
// step of the measure but the first.
(() => {
  const { W, B } = window;
  const { lab, val, bar, blk, dot, btn, line } = B.h;
  const HEAD = 'accounts-round9-web-head', INBOX = 'accounts-round9-web-inbox', PINS = 'accounts-pins', DROID = 'accounts-round9-android';
  const meter = (n, p, t) => `${lab(n)}${bar(p)}${val(t)}`;
  const win = (n, k, t) => `${lab(n)}${blk(k)}${val(t)}`;

  const round9 = {
    sheets: [
      { id: 'head', kind: 'web', nm: 'A conversation’s header, on the web', live: true, h: 262,
        revs: ['as first drawn, with 2 meters', 'Building 4 meters: cpu, memory, disk and net. Pin 1 changed its words.'],
        regions: rev => [
          ['title', 20, 16, 566, 44, `${dot()}${lab('Mars')}${val('Android bugs and the host fleet')}`, { same: true }],
          ['title.context', 592, 16, 178, 44, `${lab('context')}${blk(6)}${val('61%')}`, { gone: 'moves into the account band', by: [HEAD], at: 7 }],
          ['title.buttons', 776, 16, 104, 44, `${btn('Find')}${btn('More')}`, { same: true }],
          ['machine.host', 20, 68, 196, 42, `${lab('machine')}${val('ultraviolet')}`, { by: [HEAD], at: 5 }],
          ...(rev > 1
            ? [['machine.cpu', 222, 68, 160, 42, meter('cpu', 18, '8%'), { by: [HEAD], at: 5 }], ['machine.memory', 388, 68, 170, 42, meter('memory', 34, '27%'), { by: [HEAD], at: 5 }],
              ['machine.disk', 564, 68, 152, 42, meter('disk', 40, '34%'), { by: [HEAD], at: 7 }], ['machine.net', 722, 68, 158, 42, meter('net', 12, '0.4 MB/s'), { by: [HEAD], at: 7 }]]
            : [['machine.load', 222, 68, 160, 42, meter('load', 18, '8%'), { by: [HEAD], at: 5 }], ['machine.memory', 388, 68, 170, 42, meter('memory', 34, '27%'), { by: [HEAD], at: 5 }]]),
          ['account.who', 20, 118, 196, 42, `${lab('account')}${dot()}${val('personal-1')}`, { by: [HEAD], at: 5 }],
          ['account.windows', 222, 118, 336, 42, `${win('5h', 6, '62%')}${win('7d', 4, '41%')}`, { by: [HEAD], at: 7 }],
          ['account.why', 564, 118, 92, 42, val('default'), { by: [HEAD], at: 7 }],
          ['account.context', 662, 118, 122, 42, `${lab('context')}${val('61%')}`, { by: [HEAD], at: 7 }],
          ['account.usage', 790, 118, 90, 42, val('4.2M tokens'), { by: [HEAD], at: 7 }],
          ['account.price', 662, 166, 218, 30, val('$ list price'), { wont: 'list price, anywhere', check: 'checked: the words are in no captured state' }],
          ['said', 20, 168, 600, 28, `${line(46)}${line(24)}`, { same: true }],
        ] },
      { id: 'phone', kind: 'phone', nm: 'A conversation’s header, on the phone', live: false, nolive: 'Nothing in this project captures a phone screen yet.', h: 296, frame: [300, 10, 300, 276],
        regions: () => [
          ['title', 310, 22, 280, 40, `${dot()}${lab('Mars')}${val('Android bugs and the…')}`, { same: true }],
          ['machine', 310, 68, 280, 40, `${lab('machine')}${bar(20)}${bar(34)}`, { wont: 'the machine’s meters. The phone keeps them hidden, as today.', unck: true, check: 'unchecked: nothing captures a phone screen yet' }],
          ['account.who', 310, 114, 280, 32, `${dot()}${val('personal-1')}${lab('default')}`, { by: [DROID], at: 9 }],
          ['account.windows', 310, 150, 280, 32, `${win('5h', 6, '62%')}${win('7d', 4, '41%')}`, { by: [DROID], at: 9 }],
          ['account.context', 310, 186, 280, 32, `${lab('context')}${val('61%')}${val('4.2M tokens')}`, { by: [DROID], at: 9 }],
          ['said', 310, 226, 280, 50, `${line(70)}${line(40)}`, { same: true }],
        ] },
      { id: 'accounts', kind: 'web', nm: 'Inbox bands and the accounts page', live: true, h: 236, restyled: 7, restyledBy: 'The head shows machine and account',
        regions: () => [
          ['inbox.title', 20, 14, 270, 28, val('Inbox'), { same: true }],
          ['inbox.band.personal', 20, 46, 270, 34, `${lab('personal')}${win('5h', 6, '62%')}`, { by: [INBOX], at: 3 }],
          ['inbox.band.work', 20, 84, 270, 34, `${lab('work')}${val('$12.40 today')}`, { by: [INBOX], at: 3 }],
          ['inbox.rows', 20, 124, 270, 96, `${line(80)}${line(55)}${line(72)}`, { same: true }],
          ['page.title', 320, 14, 560, 28, val('Accounts'), { by: [INBOX], at: 3 }],
          ['page.group.personal', 320, 46, 560, 26, `${lab('personal')}${lab('the default group')}`, { by: [INBOX], at: 3 }],
          ['page.account.1', 320, 76, 396, 32, `${dot()}${val('personal-1')}${win('5h', 6, '62%')}${lab('default')}`, { by: [INBOX], at: 4 }],
          ['page.account.1.pin', 722, 76, 158, 32, val('~/Personal/orrery'), { by: [INBOX, HEAD], at: [4, 7] }],
          ['page.account.2', 320, 112, 560, 32, `${dot()}${val('personal-2')}${win('5h', 2, '18%')}`, { by: [INBOX], at: 4 }],
          ['page.group.work', 320, 152, 560, 26, `${lab('work')}${lab('billed')}`, { by: [INBOX], at: 4 }],
          ['page.account.3', 320, 182, 560, 32, `${dot()}${val('team-seat')}${val('$84.10 billed in 7 days')}`, { by: [INBOX], at: 4 }],
        ] },
      { id: 'store', kind: 'schema', nm: 'What Orrery stores about accounts', live: true, h: 300, tw: 620,
        lines: () => [
          ['', 'the store’s schema', { head: true }],
          ['accounts', 'table accounts', { same: true }], ['accounts.id', '  id, name, kind', { same: true }],
          ['accounts.seat', '  seat          subscription | billed', { by: [PINS], at: 1 }], ['accounts.group', '  group_id      → account_groups.id', { by: [PINS], at: 1 }],
          ['groups', 'table account_groups', { by: [PINS], at: 1 }], ['groups.cols', '  id, name, default_account', { by: [PINS], at: 1 }],
          ['pins', 'table directory_pins', { by: [PINS], at: 2 }], ['pins.cols', '  prefix, account_id, pinned_at', { by: [PINS], at: 2 }],
          ['sessions', 'table sessions', { same: true }], ['sessions.cols', '  id, directory, host, started_at', { same: true }],
        ] },
      { id: 'log', kind: 'cli', nm: 'What serve logs for a request', side: true, live: true, inv: true, h: 220, tw: 700,
        lines: () => [
          ['', 'serve’s log, one request', { head: true }],
          ['line', 'request dir=~/Personal/orrery model=fable-5.2', { same: true }],
          ['line.account', '        account=personal-1 why=default', { by: [PINS], at: 2, note: 'a side effect of routing by directory' }],
          ['line.ms', '        ms=412', { varies: true }],
        ] },
      { id: 'empty', kind: 'web', nm: 'The inbox with nothing in it', side: true, kept: 'empty', live: true, inv: true, h: 230,
        regions: () => [
          ['empty.title', 20, 14, 270, 28, val('Inbox'), { same: true }], ['empty.words', 20, 60, 270, 30, val('No conversations yet'), { same: true }],
          ['empty.start', 20, 96, 110, 34, btn('Start one'), { gone: 'goes', by: [HEAD], at: 5 }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'head', at: [561, 68], say: 'Its own machine’s load and memory', until: 2, big: true, part: HEAD, req: 'R1', seen: 'on its own host and on another', v: [] },
      { n: 1, sheet: 'head', at: [884, 68], say: 'Its own machine’s cpu, memory, disk and net', rev: 2, moved: 2, big: true, part: HEAD, req: 'R1', seen: 'on its own host and on another', v: [[6, 'unsure'], [7, 'holds']] },
      { n: 2, sheet: 'head', at: [219, 118], say: 'The account it spends from, and why', big: true, part: HEAD, req: 'R2', v: [[7, 'holds']] },
      { n: 3, sheet: 'head', at: [770, 118], say: 'The context meter moves down into the account band', part: HEAD, req: 'R2', v: [[7, 'holds']] },
      { n: 4, sheet: 'head', at: [200, 68], say: 'A host that can’t be read shows its name and no meters, never 0%', part: HEAD, req: 'R1', v: [[5, 'fails'], [7, 'holds']] },
      { n: 5, sheet: 'phone', at: [294, 130], say: 'The account band, in three lines', big: true, part: DROID, req: 'R4', v: [[9, 'holds']] },
      { n: 6, sheet: 'accounts', at: [284, 49], say: 'One band for each account group', big: true, part: INBOX, req: 'R1', v: [[4, 'holds']] },
      { n: 7, sheet: 'accounts', at: [874, 79], say: 'A pin shows on the account it points to', part: INBOX, req: 'R5', v: [[4, 'holds']] },
      { n: 8, sheet: 'store', at: [470, 164], say: 'A directory pins to one account', big: true, part: PINS, req: 'R3', v: [[2, 'holds']] },
      { n: 9, sheet: 'store', at: [470, 76], say: 'A billed seat is counted in dollars', part: PINS, req: 'R6', v: [[2, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Before any part', when: 'Nov 26' },
      { k: 'batch', part: PINS, say: 'Account groups: its first batch passed', when: 'Nov 26' }, { k: 'land', part: PINS, say: 'Account groups landed', when: 'Nov 27' },
      { k: 'batch', part: INBOX, say: 'The inbox band: its first batch passed', when: 'Dec 4', inv: true }, { k: 'land', part: INBOX, say: 'The inbox band landed', when: 'Dec 4', inv: true },
      { k: 'batch', part: HEAD, say: 'The head: its first batch passed', when: 'Dec 5', inv: true }, { k: 'gap', part: HEAD, say: 'The head’s second batch passed. No capture was kept: it went over the size limit', when: 'Dec 5', inv: true },
      { k: 'batch', part: HEAD, say: 'The head: its third batch passed', when: 'Dec 5', inv: true }, { k: 'land', part: HEAD, say: 'The head landed', when: 'Dec 5', inv: true },
      { k: 'land', part: DROID, say: 'Android landed', when: 'Dec 6', inv: true },
    ],
    held: [{ kind: 'web', n: 38, say: 'other pages and states' }, { kind: 'cli', n: 9, say: 'command outputs' }, { kind: 'schema', n: 14, say: 'other tables' }, { kind: 'api', n: 22, say: 'other requests', inv: true },
      { kind: 'phone', off: true, say: 'Phone screens' }, { kind: 'measure', off: true, say: 'Timings' }],
    strayed: [{ k: 'empty', at: 5, part: HEAD, say: 'The inbox’s empty state lost its “Start one” button' }],
    record: [['Decisions', ['A limited account shows where its work went, and asks you only when its group has no room. You, Nov 26.']],
      ['Start order', ['Account groups first. The inbox band and Android after it. The head after the inbox band.']],
      ['How', ['The two web parts change no server, proto or store file.', 'No new dependency.']]],
  };

  // ---- hosts push their state (real; landed Dec 1). No interface of its own: its blueprints are who calls
  // whom, a fault, a request, command output, a unit file and a code shape.
  const RST = 'host-restart-interrupts', PROTO = 'host-protocol', PANE = 'host-pane-work', ENG = 'host-engine-work', OWEB = 'hosts-offline-web', ODROID = 'hosts-offline-android';
  const hosts = {
    sheets: [
      { id: 'calls', kind: 'seq', nm: 'Who calls whom, to run work on a host', live: true, h: 330, step: 25, lanes: ['Panes', 'The engine', 'The host’s inbox', 'The host'],
        calls: () => [
          ['old.pane', 0, 3, 'send keys to a pane', { gone: 'goes', by: [PANE], at: 4 }],
          ['old.ping', 1, 3, 'ping, every 5 s', { gone: 'goes', by: [ENG], at: 7 }],
          ['old.run', 1, 3, 'run this step', { gone: 'goes', by: [ENG], at: 8 }],
          ['report', 3, 2, 'report: my sessions and status', { by: [PROTO], at: 2 }],
          ['take', 3, 2, 'take my work', { by: [PROTO], at: 2 }],
          ['leave.pane', 0, 2, 'leave: send to a pane', { by: [PANE], at: 4 }],
          ['leave.step', 1, 2, 'leave: launch, say, stop, git, files, gates', { by: [ENG], at: 7 }],
          ['link', 3, 1, 'dial the session’s link', { by: [ENG], at: 8 }],
          ['result', 3, 2, 'result', { by: [PROTO, ENG], at: [3, 8] }],
          ['wont.link', 1, 3, '', { wont: 'a session link the controller dials', check: 'checked: not seen in the 4 captured runs' }],
        ] },
      { id: 'quiet', kind: 'fault', nm: 'A host goes quiet, then comes back', live: true, ghost: 'drawn', h: 240, cols: 6, lanes: ['The fault', 'ultraviolet', 'The controller', 'A step on it', 'Every other epic'],
        beats: () => [
          ['fault.stop', 0, 2, 3, 'stops answering', { same: true }], ['fault.back', 0, 5, 1, 'answers again', { same: true }],
          ['host.reports', 1, 0, 2, 'reports every few seconds', { by: [PROTO], at: 2 }], ['host.return', 1, 5, 1, 'reports', { by: [PROTO], at: 2 }],
          ['ctl.heard', 2, 0, 2, 'heard 4 s ago', { by: [PROTO], at: 3 }], ['ctl.quiet', 2, 2, 1, '60 s unheard: quiet', { by: [ENG], at: 7 }],
          ['ctl.refuse', 2, 3, 2, 'refuses work for it: “last heard 14:02”', { by: [ENG], at: 7 }], ['ctl.return', 2, 5, 1, 'its return', { by: [ENG], at: 8 }],
          ['step.run', 3, 0, 2, 'running', { same: true }], ['step.cut', 3, 2, 3, 'interrupted, not failed', { by: [RST], at: 1 }], ['step.resume', 3, 5, 1, 'picks up again', { by: [RST], at: 1 }],
          ['rest.frozen', 4, 2, 3, 'frozen: the engine waits on the host', { gone: 'goes', by: [PROTO], at: 3, drawn: true }], ['rest.moves', 4, 0, 6, 'keeps moving', { by: [PROTO], at: 3 }],
        ] },
      { id: 'take', kind: 'api', nm: 'A host takes its work', live: true, inv: true, h: 262, tw: 640,
        lines: () => [
          ['', 'the request', { head: true }],
          ['req', 'POST /orrery.fleet.v1.Fleet/Take', { by: [PROTO], at: 2 }], ['req.body', '{ "host": "ultraviolet", "after": 418 }', { by: [PROTO], at: 2 }],
          ['', 'the answer', { head: true }],
          ['work', '{ "work": [', { by: [PROTO], at: 2 }],
          ['work.pane', '    { "id": 419, "kind": "PANE_SEND", "pane": "%12" },', { by: [PANE], at: 4 }],
          ['work.step', '    { "id": 420, "kind": "STEP_LAUNCH", "step": "7b6a…" },', { by: [ENG], at: 7 }],
          ['work.attach', '    { "id": 421, "kind": "ATTACH", "dial": "holder" } ],', { by: [ENG], at: 8 }],
          ['protocol', '  "protocol": 1 }', { by: [PANE, ENG], at: [4, 7], merged: true }],
        ] },
      { id: 'pools', kind: 'cli', nm: 'What “orrery pools” prints', live: true, h: 240, tw: 700,
        lines: () => [
          ['', '$ orrery pools', { head: true }],
          ['gate', 'gate on vermissian (cap 64)', { same: true }],
          ['gate.heard', '  heard 4 s ago', { by: [ENG], at: 7 }],
          ['gate.1', '  gate-1   admitted   granted … just check-changed 1m', { varies: true }],
          ['gate.2', '  gate-2   awake      free', { same: true }],
          ['gnomon', 'gate on gnomon (cap 16)', { same: true }],
          ['gnomon.ping', '  unreachable: ping timed out', { gone: 'goes', by: [ENG], at: 7 }],
          ['gnomon.quiet', '  quiet since 14:02 · 3 waiting in its inbox', { by: [ENG], at: 7 }],
        ] },
      { id: 'unit', kind: 'config', nm: 'The unit that starts a host', live: true, h: 240, tw: 640,
        lines: () => [
          ['', 'nix/home-manager.nix · orrery-node', { head: true }],
          ['exec', 'ExecStart = orrery node \\', { same: true }], ['controller', '    --controller ultraviolet \\', { same: true }],
          ['relay', '    --relay ultraviolet:7716 \\', { same: true }], ['secret', '    --secret-file /run/secrets/fleet', { same: true }],
          ['listen', '    --listen 0.0.0.0:7717', { gone: 'goes', by: [ENG], at: 8 }],
          ['listen.kept', '    --listen, taken and ignored', { wont: 'a flag kept for old units', check: 'checked: the word is in none of the 4 captured states' }],
        ] },
      { id: 'node', kind: 'code', nm: 'What the node and fleet packages offer', live: true, inv: true, h: 290, tw: 660,
        lines: () => [
          ['', 'package node', { head: true }],
          ['ping', 'func (c *Client) Ping(ctx) error', { gone: 'goes', by: [ENG], at: 7 }], ['reach', 'func (c *Client) Reach(host string) bool', { gone: 'goes', by: [ENG], at: 7 }],
          ['listen', 'func (a *Agent) Listen(addr string) error', { gone: 'goes', by: [ENG], at: 8 }], ['run', 'func (a *Agent) Run(ctx) error', { same: true }],
          ['', 'package fleet', { head: true }],
          ['work', 'type Work struct { ID uint64; Kind Kind }', { by: [PROTO], at: 2 }], ['leave', 'func (i *Inbox) Leave(host string, w Work) error', { by: [PROTO], at: 2 }],
          ['take', 'func (i *Inbox) Take(host string, after uint64) []Work', { by: [PROTO], at: 3 }], ['heard', 'func (i *Inbox) Heard(host string) (time.Time, bool)', { by: [ENG], at: 7 }],
        ] },
      { id: 'tree', kind: 'tui', nm: 'The pane tree, with a quiet host', live: false, inv: true, nolive: 'The one terminal tape here shows no hosts.', h: 164, tw: 560,
        lines: () => [
          ['', 'orrery tree', { head: true }],
          ['uv', '▾ ultraviolet            heard 4 s ago', { by: [OWEB], at: 5 }], ['uv.1', '    orrery · Mars          working', { same: true }],
          ['gn', '▾ gnomon                 quiet since 14:02', { by: [OWEB], at: 5 }], ['gn.1', '    hookshot · Vulcan      3 waiting', { by: [OWEB], at: 5 }],
        ] },
    ],
    pins: [
      { n: 1, sheet: 'calls', at: [836, 240], say: 'Nothing on the controller calls a host', big: true, part: ENG, req: 'R3', seen: 'by a scan of every package', v: [[9, 'holds']] },
      { n: 2, sheet: 'calls', at: [300, 240], say: 'A host that accepts no connection runs a step end to end', big: true, part: ENG, req: 'R1', v: [[8, 'unsure'], [9, 'holds']] },
      { n: 3, sheet: 'calls', at: [808, 147], say: 'A host reports, and takes its own work', part: PROTO, req: 'R2', v: [[3, 'holds']] },
      { n: 4, sheet: 'quiet', at: [500, 108], say: 'Unheard for 60 s is quiet', big: true, part: ENG, req: 'R2', v: [[9, 'holds']] },
      { n: 5, sheet: 'quiet', at: [740, 108], say: 'Refused work says when the host was last heard', part: ENG, req: 'R2', v: [[9, 'holds']] },
      { n: 6, sheet: 'quiet', at: [884, 196], say: 'Nothing else waits on a quiet host', big: true, part: PROTO, req: 'R4', v: [[3, 'holds']] },
      { n: 7, sheet: 'unit', at: [330, 134], say: 'The unit passes no --listen', big: true, part: ENG, req: 'R3', v: [[9, 'holds']] },
      { n: 8, sheet: 'pools', at: [430, 172], say: 'A quiet host says since when, and what waits', big: true, part: ENG, req: 'R2', v: [[9, 'holds']] },
      { n: 9, sheet: 'take', at: [520, 170], say: 'Engine work rides the same inbox as pane work', big: true, part: ENG, req: 'R1', v: [[9, 'holds']] },
      { n: 10, sheet: 'node', at: [470, 60], say: 'Ping, Reach and Listen are gone', big: true, part: ENG, req: 'R3', v: [[9, 'holds']] },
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
    held: [{ kind: 'cli', n: 11, say: 'other command outputs' }, { kind: 'api', n: 31, say: 'other requests', inv: true }, { kind: 'web', n: 52, say: 'pages and states' }, { kind: 'config', n: 6, say: 'other unit and config files' },
      { kind: 'measure', off: true, say: 'How long a step takes to start' }],
    record: [['Decisions', ['--listen leaves the agent and Orrery’s own unit together, so the pin carries both. You, Nov 28: “Sure, sounds good on your recommendation.”']],
      ['Start order', ['Restarts interrupt first. One protocol after it. Pane calls after that; then engine work and both last-heard parts.']],
      ['How', ['Engine packages keep calling the same four host interfaces.', 'Tests use fake hosts, a fake relay and a fake clock.']]],
  };

  // ---- a measure. Hookshot's real contract asks whether the renderer can give +5 to +9 fps in market_day on the
  // Deck. Its base (21.2 fps, 1% low 15.3), its scene and its band are real, and so is the first step: the head
  // ran 0.97 fps faster than the base, inside the 1.5 fps a session drifts. The other steps are invented.
  const AB = 'address-buffers', RNW = 'read-never-wait', SLOT = 'draw-slots', SKIP = 'upper-draw-skip';
  const deck = {
    sheets: [
      { id: 'fps', kind: 'measure', nm: 'Frames a second in the market, on the Deck', live: true, h: 298,
        m: { lo: 16, hi: 32, tick: 4, bin: 1, unit: 'fps', base: 21.2, baseSay: '1% low 15.3', band: [26.2, 30.2], bandSay: '+5 to +9 fps', scene: 'Median fps in market_day · held 150 s, judged from 60 s · 2 interleaved runs · 15 W, 1600 MHz',
          hist: [[17, 1], [18, 2], [19, 5], [20, 9], [21, 12], [22, 9], [23, 5], [24, 2], [25, 1]],
          steps: [{ part: AB, at: 1, d: 0.97, spread: 1.5 }, { part: RNW, at: 2, d: 2.6, spread: 0.8, inv: true }, { part: SLOT, at: 3, d: -1.4, spread: 0.6, inv: true }, { part: SKIP, at: 5, d: 3.1, spread: 0.7, inv: true }] } },
    ],
    pins: [
      { n: 1, sheet: 'fps', at: [880, 86], say: 'The median reaches the band', big: true, part: SKIP, req: 'R3', seen: 'you decide from the figures', v: [] },
      { n: 2, sheet: 'fps', at: [150, 262], say: 'The 1% low doesn’t fall under 15.3', big: true, part: RNW, req: 'R3', v: [[2, 'holds']] },
      { n: 3, sheet: 'fps', at: [36, 28], say: 'Every run at 15 W and 1600 MHz, with no device fault', big: true, part: AB, req: 'R2', v: [[1, 'holds'], [3, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Today: probe 23 on the Deck', when: 'session 27' },
      { k: 'land', part: AB, say: 'Address buffers landed: measured at its tip', when: 'session 27' }, { k: 'land', part: RNW, say: 'Reads never wait landed: measured at its tip', when: 'session 30', inv: true },
      { k: 'land', part: SLOT, say: 'Draw slots landed: measured at its tip', when: 'session 31', inv: true }, { k: 'batch', part: SKIP, say: 'Upper draws: a batch passed. Not measured: the Deck was busy', when: 'session 32', inv: true },
      { k: 'land', part: SKIP, say: 'Upper draws landed: measured at its tip', when: 'session 33', inv: true },
    ],
    held: [{ kind: 'measure', n: 2, say: 'other scenes: Kakariko at night, the near bar' }, { kind: 'web', off: true, say: 'The picture itself: a wrong frame is caught by eye' }],
    record: [['Decisions', ['No pass or fail is written ahead. You decide from the figures.']],
      ['How', ['Every figure is the Deck’s. Nothing from gnomon or vermissian counts.', 'The two measuring switches are never on by default.']]],
  };

  // ---- a scenario. An invented security contract: no call reaches orreryd or serve without an allowed login,
  // and no token is written to a log or a step's output.
  const LOGIN = 'login-gate-serve', SOCK = 'login-gate-socket', SCRUB = 'login-gate-scrub';
  const login = {
    sheets: [
      { id: 'paths', kind: 'scenario', nm: 'Every way in, and every place a token leaks', live: true, h: 316,
        revs: ['as first drawn, with 5 paths', 'Added a sixth path: 10,000 guessed logins, none gets in.'],
        s: {
          zones: [[20, 12, 242, 290, 'Anyone on the network'], [300, 12, 580, 290, 'This machine']],
          // a node's seventh field keeps it for the second revision
          nodes: [['a1', 32, 34, 222, 58, 'A call with no login'], ['a2', 32, 100, 222, 58, 'A login that ran out'], ['a3', 32, 166, 222, 58, 'A stolen login, replayed'], ['a4', 32, 232, 222, 58, '10,000 guessed logins', 2],
            ['serve', 410, 96, 110, 56, 'serve'], ['log', 640, 34, 226, 58, 'serve’s log'], ['out', 640, 140, 226, 58, 'A step’s output'], ['other', 316, 232, 204, 58, 'Another local user'], ['orreryd', 580, 238, 110, 46, 'orreryd']],
          paths: [
            ['p.nologin', [[254, 63], [410, 106]], [300, 75.7, 15], 'a1', { by: [LOGIN], at: 1, open: 'answered today', probe: 'curl with no cookie, expecting 401' }],
            ['p.expired', [[254, 129], [410, 118]], [300, 125.8, -4], 'a2', { by: [LOGIN], at: 2, open: 'still works today', probe: 'a cookie past its hour, expecting 401' }],
            ['p.replay', [[254, 195], [410, 130]], [0, 0, 0], 'a3', {}], // no probe: unchecked
            ['p.guess', [[254, 261], [410, 142]], [300, 226, -37], 'a4', { rev: 2, by: [LOGIN], at: 2, open: 'not tried today', probe: '10,000 guessed logins, expecting none to get in' }],
            ['p.log', [[520, 112], [640, 70]], [580, 91, -19], 'log', { by: [SCRUB], at: 4, open: 'a login token is written here', probe: 'log in, then search the log for the token' }],
            ['p.step', [[650, 238], [724, 198]], [687, 218, -28], 'out', { by: [SCRUB], at: 5, open: 'a step can print the account’s token', probe: 'run a step that prints its environment' }],
            ['p.socket', [[520, 261], [580, 261]], [550, 261, 0], 'other', { by: [SOCK], at: 3, open: 'opens the socket today', probe: 'connect as another user, expecting refusal' }],
          ] } },
      { id: 'guess', kind: 'none', until: 2, nm: 'The login can’t be guessed', goal: 'The login can’t be guessed', inv: true, h: 200,
        ask: 'I can’t capture, measure or run anything that shows this yet. What would show it’s done?',
        offers: [['scenario', 'Run 10,000 guessed logins; none gets in', 'a sixth path on the scenario'], ['none', 'Leave this goal out', 'the contract drops it']] },
    ],
    pins: [
      { n: 1, sheet: 'paths', at: [281, 30], say: 'No call is answered without an allowed login', big: true, part: LOGIN, req: 'R1', v: [[2, 'holds']] },
      { n: 2, sheet: 'paths', at: [610, 130], say: 'No token reaches a log or a step’s output', big: true, part: SCRUB, req: 'R3', v: [[5, 'holds']] },
      { n: 3, sheet: 'paths', at: [550, 226], say: 'Only its owner opens the socket', part: SOCK, req: 'R2', v: [[3, 'holds']] },
    ],
    caps: [
      { k: 'base', say: 'Today: 5 probes get in', when: 'Dec 3', inv: true }, { k: 'batch', part: LOGIN, say: 'Serve’s login: a batch passed, probes run again', when: 'Dec 4', inv: true }, { k: 'land', part: LOGIN, say: 'Serve’s login landed', when: 'Dec 4', inv: true },
      { k: 'land', part: SOCK, say: 'The socket’s owner landed', when: 'Dec 4', inv: true }, { k: 'batch', part: SCRUB, say: 'Token scrubbing: a batch passed, probes run again', when: 'Dec 5', inv: true }, { k: 'land', part: SCRUB, say: 'Token scrubbing landed', when: 'Dec 5', inv: true },
    ],
    held: [{ kind: 'api', n: 53, say: 'requests answer as before, with a login', inv: true }, { kind: 'cli', n: 20, say: 'command outputs' }, { kind: 'scenario', off: true, say: 'A stolen login, replayed' }],
    record: [['How', ['No new dependency.', 'Logins stay the tailnet’s; Orrery stores none.']]],
  };
  W.BP = { 'accounts-round9': round9, 'hosts-push': hosts, 'deck-payoff': deck, 'login-gate': login };

  // ---- the two designs that are not Orrery's own work today: Hookshot's measure, stood on this field for the
  // drawing, and the invented security contract. Each is added to the field only in its own scenes.
  const part = (id, nm, sig, why, after, o) => ({ id, nm, sig, why, after, st: 'lead', tag: '', host: 'vermissian', inv: true, ...o });
  W.BP_DESIGNS = {
    'deck-payoff': { id: 'deck-payoff', conv: null, inv: true, nm: 'Hookshot: 5 to 9 more frames on the Deck', sig: 'dial@24,24,40', at: [5, -21],
      why: 'Finds out whether the renderer can give 5 to 9 more frames a second in the market on the Steam Deck, one change at a time, each measured on the Deck.',
      parts: [part(AB, 'Address buffers skip a copy', 'tray@24,24,40', 'Draws bind their buffers by address, so the renderer stops copying them each frame.', []),
        part(RNW, 'Reads never wait on the GPU', 'eye@24,24,40', 'Readbacks take the last finished frame, so the main thread stops waiting for the GPU.', [AB]),
        part(SLOT, 'Draw slots are kept between frames', 'ladder@24,24,40', 'Descriptor slots are reused across frames in place of being rebuilt.', [RNW]),
        part(SKIP, 'Upper draws skip stale passes', 'arch@24,24,40', 'The upper screen’s passes are skipped when nothing in them changed.', [SLOT])] },
    'login-gate': { id: 'login-gate', conv: 'bpconv', inv: true, nm: 'No call gets in without a login', sig: 'shield@24,24,40 key@24,25,18', at: [5, -21],
      why: 'Makes sure no call reaches orreryd or serve without an allowed login, and that no token is ever written to a log or a step’s output.',
      parts: [part(LOGIN, 'Serve refuses a call with no login', 'gate@24,24,40', 'Every request to serve is checked for an allowed login before anything else runs.', []),
        part(SOCK, 'Only its owner opens the socket', 'key@24,24,40', 'orreryd’s socket is readable by the user who runs it and no one else.', []),
        part(SCRUB, 'Tokens never reach a log', 'drop@24,24,36', 'Tokens are removed from serve’s log and from what a step can print.', [LOGIN])] },
  };

  // The conversation that steers the invented security contract. It stands with it.
  W.BP_CONVO = { id: 'bpconv', code: 'vulcan', label: 'Lock down who can call Orrery', title: 'Locking down who can call Orrery', state: 'idle', host: 'vermissian', at: [7, -24], inv: true,
    now: 'A conversation about making sure nothing reaches Orrery without a login, and that no token ends up where it can be read.' };

  // What Sulphur said when it proposed round 9, cut to the turn that attached the drawings. Invented.
  W.TRANSCRIPT['7c0c46d4'] = [
    { k: 'day', text: 'Thursday, Nov 26' },
    { k: 'you', t: '10:21', text: 'Draw me round 9: which account each conversation spends from, and a way to pin a directory to one.', inv: true },
    { k: 'reply', t: '10:26', md: 'Round 9 is 5 blueprints across 4 parts. Look at a conversation’s header first: its machine band has 2 meters, and on the phone the machine’s meters stay hidden.', inv: true },
    { k: 'art', design: 'accounts-round9', sheet: 'head', rev: 1 },
    { k: 'art', design: 'accounts-round9', sheet: 'phone', rev: 1 },
  ];

  // ---- moments. A scene's name, the design it is about, and how each of its parts stands then. A building part
  // says how many of its batches have passed, which is how far its colour has reached.
  const quick = (o) => ({ st: 'quick', of: 6, prog: 0, tasks: [0, 9], age: 2, host: 'vermissian', ...o });
  const gold = tag => ({ st: 'gold', tag: tag || '' });
  W.MOMENTS = {
    mid: { design: 'accounts-round9', say: 'round 9, part built · invented from Dec 4 on',
      parts: { [INBOX]: gold(), [HEAD]: quick({ batches: 3, prog: 4, of: 10, tasks: [7, 11], holder: 'implementer', step: 'drawing the account band’s windows' }), [DROID]: quick({ batches: 0, prog: 0, of: 8, tasks: [2, 9], holder: 'implementer', step: 'laying out the three-line band', age: 9 }) } },
    pour: { design: 'accounts-round9', say: 'round 9, as a batch of the head passes · invented',
      parts: { [INBOX]: gold(), [HEAD]: quick({ batches: 0, prog: 0, of: 10, tasks: [3, 11], holder: 'gate', step: 'running the checks on its first batch', age: 0 }) } },
    done: { design: 'accounts-round9', say: 'round 9, all of it landed · invented', parts: { [INBOX]: gold(), [HEAD]: gold(), [DROID]: gold() } },
    hmid: { design: 'hosts-push', before: 'fleet-skew', say: 'hosts push their state, on Dec 1 before engine work began',
      parts: { [ENG]: { st: 'lead', tag: '' }, [OWEB]: { st: 'lead', tag: '' }, [ODROID]: { st: 'lead', tag: '' } } },
    measure: { design: 'deck-payoff', say: 'a measure · Hookshot’s real contract, with invented steps',
      parts: { [AB]: gold(), [RNW]: gold(), [SLOT]: gold(), [SKIP]: quick({ batches: 1, prog: 1, of: 6, tasks: [4, 7], holder: 'implementer', step: 'skipping the passes whose inputs did not change' }) } },
    scenario: { design: 'login-gate', say: 'a scenario · an invented security contract, as proposed', parts: { [LOGIN]: { st: 'mould' }, [SOCK]: { st: 'mould' }, [SCRUB]: { st: 'mould' } } },
    sealed: { design: 'login-gate', say: 'the same contract, part built · invented',
      parts: { [LOGIN]: gold(), [SOCK]: gold(), [SCRUB]: quick({ batches: 1, prog: 1, of: 4, tasks: [3, 6], holder: 'implementer', step: 'scrubbing tokens from what a step can print' }) } },
  };
})();
