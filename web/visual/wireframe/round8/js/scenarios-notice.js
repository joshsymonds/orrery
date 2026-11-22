// Round 8 wireframe: notices and attention. What tells him a design needs him: the Director's turn ended on questions,
// the steelman came back with choices, contracts were proposed. Each leads to the conversation or to the design; none
// adds a new kind of notice.
(() => {
  'use strict';
  const { W, esc } = O;
  const D = W.D;
  const notice = D.reg('Notices and attention');

  const N = {
    asks: { tone: 'attention', state: 'waiting', dir: 'tidepool', title: 'The Director asks 4 questions about tide-alerts', body: 'Who should hear about a change? · and 3 more, each with a recommendation', when: 'now', act: 'Open the conversation' },
    steel: { tone: 'attention', icon: 'steel', dir: 'tidepool', title: 'tide-alerts: the steelman is back, with 2 decisions for you', body: 'the Director handled 4 of 6 findings · it asks the other 2 in the conversation', when: '2m', act: 'Open the conversation' },
    proposed: { tone: 'attention', icon: 'doc', dir: 'tidepool', title: 'tide-alerts: 4 contracts are proposed', body: 'change-feed has nothing left · office-alerts has 1 decision and a step that cannot be undone', when: '1m', act: 'Read' },
    released: { tone: 'ok', icon: 'check', dir: 'tidepool', title: 'change-feed released v0.47.0', body: 'tide-alerts · office-alerts and pilot-push have started', when: '15:58', act: 'Open' },
    stuck: { tone: 'attention', icon: 'question', dir: 'tidepool', title: 'tide-alerts: alert-history cannot start', body: 'pilot-push ended with gaps · the Director asks what to do', when: 'Sat', act: 'Open the conversation' },
  };
  const BASIS = 'round 6 flows.md (where a notification lands) · PROCESS.md 3 · PROCESS.md 10';
  notice('notice-design', 'Notices from a design', BASIS,
    'A design sends a notice when it waits on him, and each says where the answer goes. Questions and the steelman’s choices are asked in the conversation, so their action opens the conversation at the message that asks. Proposed contracts open the design. A release that starts the next epics is told quietly.', () => ({
      desk: () => O.desk({ open: 'convo-working', pages: [O.lampPage({ page: { notices: { list: [N.proposed, N.steel, N.asks], more: 1 } } })] }),
    }), { phone: null });

  const DAYS = [['Today', [{ ...N.proposed, unread: true }, N.steel, N.asks, N.released]], ['Earlier', [N.stuck]]];
  notice('notice-centre-design', 'A design’s notices in the centre', BASIS,
    'Every notice collects in the centre by day, read and unread, and lands where its thing is: a question at the message that asked it, proposed contracts at the design.', () => ({
      desk: () => O.desk({ open: 'convo-working', pages: [O.lampPage({ page: { over: O.noticeCentre(DAYS) } })] }),
      phone: () => O.page({ label: 'notices', title: O.titleRow({ back: 'inbox-design', here: 'Notices', one: true, touchCmds: false }), body: `<div class="spage"><div class="nlist">${O.noticeList(DAYS)}</div></div>` }),
    }));

  const push = (o) => `<div class="${O.cls('push', o.quiet && 'quiet')}"><div class="app-line">${O.mark()}<span>Orrery · ${esc(o.when)}</span></div><span class="t">${esc(o.title)}</span><span>${esc(o.text)}</span>${o.acts ? `<div class="acts">${o.acts.map((a) => `<span>${esc(a)}</span>`).join('')}</div>` : ''}</div>`;
  notice('android-design-notifications', 'A design’s notifications in the shade', BASIS,
    'A push’s title is the project and what is asked. The Director’s questions are prose with reasons, so the push carries the first one and opens the conversation; it has no option buttons. Accept is never an action on a notification. Questions and things that cannot start sound; a release is silent.', () => ({
      phone: () => `<div class="shade">`
        + push({ when: 'now', title: 'tidepool: the Director asks 4 questions', text: 'tide-alerts · 1. What would you mind going wrong, and how badly? …', acts: ['Open'] })
        + push({ when: '2m', title: 'tide-alerts: the steelman is back', text: '2 decisions for you · the Director handled the other 4 findings', acts: ['Open'] })
        + push({ when: '4m', title: 'tide-alerts: 4 contracts are proposed', text: 'change-feed has nothing left · office-alerts has 1 decision', acts: ['Read'] })
        + push({ when: 'Sat', title: 'tide-alerts: alert-history cannot start', text: 'pilot-push ended with gaps. The Director asks what to do.', acts: ['Open'] })
        + push({ when: '15:58', title: 'change-feed released v0.47.0', text: 'office-alerts and pilot-push have started.', quiet: true })
        + `</div>`,
    }), { desk: null, differs: ['The web under 760 has no system notifications; it draws the same notices in the page, as the desk does.'] });

  const convo = (head) => D.convo({ ...D.propConvo({ here: undefined }), head });
  notice('phone-head-design', 'The phone’s folded header when a design needs him', 'round 6 flows.md 2 (the folded header) · PROCESS.md 12',
    'Reading back, the phone’s header folds to the title and the subject. The subject is one line already, so nothing of it is lost: when a design needs him it is in attention and says what. It does not open by itself.', () => ({
      phone: () => convo('scrolled'),
    }), { desk: null, differs: ['The web under 760 folds the same way.'] });

  notice('inbox-design-waiting', 'The inbox narrowed to what waits on him', 'round 6 flows.md 1 · correction 6 [C L2230 63c9ab18]',
    'The first chip narrows the tree to what waits on him. A design stays under its conversation with its contracts under it; the chip counts each thing once.', () => ({
      desk: () => O.desk({ open: D.ROW_ID, inbox: { filter: 'waiting', dirs: W.waitingDirs() }, pages: [convo()] }),
      phone: () => O.inbox(W.inbox({ filter: 'waiting', dirs: W.waitingDirs() })),
    }));
})();
