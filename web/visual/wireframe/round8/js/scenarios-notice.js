// Round 8 wireframe: notices and attention. What tells you a design or a contract needs you: a decision, an open
// finding, a contract ready to accept; at the desk and on the phone.
(() => {
  'use strict';
  const { W, esc } = O;
  const D = W.D;
  const notice = D.reg('Notices and attention');

  const N = {
    asks: { tone: 'attention', icon: 'question', dir: 'tidepool', title: 'tide-alerts asks: who should hear about a change?', body: 'Q1 of 2 · it recommends the office and the pilots on shift', when: 'now', act: 'Answer' },
    steel: { tone: 'attention', icon: 'steel', dir: 'tidepool', title: 'tide-alerts: the steelman returned', body: 'needs your decision · 6 findings to decide · 1 waits on a choice', when: '2m', act: 'Decide' },
    ready: { tone: 'attention', icon: 'doc', dir: 'tidepool', title: 'change-feed is ready to accept', body: 'tide-alerts · serious care · nothing left to settle', when: '1m', act: 'Read' },
    left: { tone: 'attention', icon: 'doc', dir: 'tidepool', title: 'office-alerts waits for you', body: 'severe care · 1 decision · 1 added row · a step that cannot be undone', when: '1m', act: 'Read and decide' },
    started: { tone: 'ok', gauge: { done: 5, total: 5, tone: 'ok', inner: 'check' }, dir: 'tidepool', title: 'change-feed released v0.47.0', body: 'office-alerts and pilot-push have started', when: '15:58', act: 'Open' },
    stuck: { tone: 'attention', icon: 'warn', dir: 'tidepool', title: 'alert-history cannot start', body: 'it starts after pilot-push, which ended with gaps', when: 'Sat', act: 'Choose' },
    goal: { tone: '', icon: 'agent', dir: 'tidepool', title: 'A goal-file run finished: tide-alerts', body: '3 contracts accepted, 1 set aside · 21 decisions were made for you', when: '03:03', act: 'Read what it decided' },
    blocked: { tone: 'bad', icon: 'steel', dir: 'tidepool', title: 'tide-alerts: the steelman came back blocked', body: 'pilot-push has no release steps · the pass is still left', when: '14:11', act: 'Open' },
  };
  notice('notice-design', 'Notices from a design', 'A design sends a notice for exactly the things that wait on you: a question, a returned steelman with findings to decide, a contract with something left to settle, a contract ready to accept. Each is two lines led by what it is about, in attention, and its action names what you will do there. A release that starts the next epics, and a finished goal-file run, are told quietly.', () => ({
    desk: () => O.desk({ open: 'convo-working', pages: [O.lampPage({ page: { notices: { list: [N.ready, N.steel, N.asks], more: 2 } } })] }),
  }), { phone: null });

  const DAYS = [['Today', [{ ...N.ready, unread: true }, { ...N.left, unread: true }, N.steel, N.asks, N.blocked]], ['Earlier', [{ ...N.goal, unread: true }, N.stuck, N.started]]];
  notice('notice-centre-design', 'A design’s notices in the centre', 'Every notice collects in the centre by day, read and unread. A design’s notices land where their thing is: a question at its Ask, findings at the ledger, a contract at its page, a finished goal-file run at “Decided without you”.', () => ({
    desk: () => O.desk({ open: 'convo-working', pages: [O.lampPage({ page: { over: O.noticeCentre(DAYS) } })] }),
    phone: () => O.page({ label: 'notices', title: O.titleRow({ back: 'inbox-design', here: 'Notices', one: true, touchCmds: false }), body: `<div class="spage"><div class="nlist">${O.noticeList(DAYS)}</div></div>` }),
  }));

  const push = (o) => `<div class="${O.cls('push', o.quiet && 'quiet')}"><div class="app-line">${O.mark()}<span>Orrery · ${esc(o.when)}</span></div><span class="t">${esc(o.title)}</span><span>${esc(o.text)}</span>${o.acts ? `<div class="acts">${o.acts.map((a) => `<span>${esc(a)}</span>`).join('')}</div>` : ''}</div>`;
  notice('android-design-notifications', 'A design’s notifications in the shade', 'A push’s title is the directory and what is asked. A question carries its options by name, so it can be answered from the shade; findings and a contract carry one action that opens them, because neither is decided unread. Accept is never an action on a notification. Questions and things that cannot start sound; a release and a finished run are silent.', () => ({
    phone: () => `<div class="shade">`
      + push({ when: 'now', title: 'tidepool asks: who should hear about a change?', text: 'tide-alerts · question 1 of 2', acts: ['The harbour office only', 'The office and the pilots on shift', 'Open'] })
      + push({ when: '2m', title: 'tide-alerts: the steelman returned', text: 'needs your decision · 6 findings to decide', acts: ['Open'] })
      + push({ when: '4m', title: 'change-feed is ready to accept', text: 'tide-alerts · serious care · nothing left to settle', acts: ['Read'] })
      + push({ when: '4m', title: 'office-alerts waits for you', text: 'severe care · 1 decision · a step that cannot be undone', acts: ['Read'] })
      + push({ when: 'Sat', title: 'alert-history cannot start', text: 'it starts after pilot-push, which ended with gaps', acts: ['Open'] })
      + push({ when: '15:58', title: 'change-feed released v0.47.0', text: 'office-alerts and pilot-push have started.', quiet: true })
      + push({ when: '03:03', title: 'A goal-file run finished: tide-alerts', text: '3 contracts accepted, 1 set aside. 21 decisions were made for you.', acts: ['Read what it decided'], quiet: true })
      + `</div>`,
  }), { desk: null, differs: ['The web under 760 has no system notifications; it draws the same notices in the page, as the desk does.'] });

  const asks = [{ name: 'change-feed', icon: 'doc', slug: 'change-feed', asks: 'ready to accept', act: 'Read', go: 'contract-ready' }, { name: 'office-alerts', icon: 'doc', slug: 'office-alerts', asks: '1 decision · 1 added row · read “can’t be undone”', act: 'Read and decide', go: 'contract-proposed' }, { name: 'alert-history', icon: 'doc', slug: 'alert-history', asks: '1 added row: keep or strike A2', act: 'Decide', go: 'contract-addition-whole' }];
  const convo = (head) => D.convo({ items: D.talk('closure'), work: D.work({ grid: D.GRID.settling, state: '3 contracts need you', asks }), dock: D.DOCK.done('15:02'), head });
  notice('phone-head-design', 'The phone’s folded header when a design needs you', 'Folded, the header is one line of the rail’s badges. When a design needs you the line turns peach and says so in words: the design’s name when one thing waits, a count when several do. It does not open by itself.', () => ({
    phone: () => convo('scrolled'),
  }), { desk: null, differs: ['The web under 760 folds the same way.'] });

  notice('inbox-design-waiting', 'The inbox narrowed to what waits on you', 'The first chip narrows the tree to what waits on you. A design stays under its conversation with only the contracts that need you; the count on the chip counts each thing once: three in this design.', () => ({
    desk: () => O.desk({ open: D.ROW_ID, inbox: { filter: 'waiting', dirs: W.waitingDirs() }, pages: [convo()] }),
    phone: () => O.inbox(W.inbox({ filter: 'waiting', dirs: W.waitingDirs() })),
  }));
})();
