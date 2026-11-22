// Round 8 wireframe: starting a design. From a project's page, from New, from inside a conversation, and from a goal
// file; and the first moment of each.
(() => {
  'use strict';
  const { W } = O;
  const D = W.D;
  const start = D.reg('Starting a design');

  // tidepool's page, before the design exists and after.
  D.project = (o = {}) => ({
    name: 'tidepool', path: '~/code/tidepool', host: 'halyard',
    counts: o.counts || [['chat', '4 conversations'], ['pools', '2 epics'], ['question', '3 things wait on you', 'is-attention'], ['clock', 'last change 2m ago']],
    convos: [
      ...(o.design ? [{ id: D.ROW_ID, state: o.state || 'waiting', title: D.TITLE, age: '6m', l2kind: o.l2kind === undefined ? 'asks' : o.l2kind, said: o.said || 'office-alerts still has one decision, one added row and the step that cannot be undone.', ctx: W.ctx.low, design: o.design }] : []),
      { ...W.rows.beacon, said: 'Which fix should I make?', ctx: W.ctx.mid },
      { ...W.steerers.offlineplan, said: 'Release is running. I will tell you how it goes.', ctx: W.ctx.mid, cards: [] },
    ],
    ended: '3 ended conversations; one left a design set aside', over: o.over, after: o.after,
  });
  const projectDesk = (over) => O.desk({ open: 'project-design', pages: [O.projectPage(D.project())], over });
  const lampDesk = (over) => O.desk({ open: 'convo-working', pages: [O.lampPage()], over });

  start('start-project', 'Starting from a project’s page', 'A project’s page has New design here beside New session here. It opens the start form with the directory filled in: what you want, in your words, and one switch. Start is closed until there are words.', () => ({
    desk: () => projectDesk(O.startPanel('New design in tidepool', { mode: 'design', dir: '~/code/tidepool', idea: '' }, 'from tidepool’s page')),
    phone: () => O.projectPage(D.project()), phoneOver: () => O.startPanel('New design in tidepool', { mode: 'design', dir: '~/code/tidepool', idea: '' }),
  }), { differs: ['On touch the form is a sheet over the project’s page.'] });

  const RESULTS = [
    { kind: 'design', title: '~/code/tidepool', note: 'work “tide alerts” into contracts you accept', first: true },
    { kind: 'fresh', title: '~/code/tidepool', note: 'an ordinary session', first: true },
    { kind: 'goal', title: '~/code/tidepool', note: 'goals/tide-alerts.md · nobody is asked' },
    { kind: 'gotoDesign', title: 'tide-cache', note: 'tidepool · a design set aside on Tuesday' },
    { kind: 'jump', title: 'Why the roster page is slow past forty shifts', note: 'tidepool · waiting on you' },
  ];
  start('start-new', 'Starting from New', 'New is still one field. A directory’s results now say three things it can start: a design, an ordinary session, or a run from a goal file found in that directory; and a design can be found by its name, like a session.', () => ({
    desk: () => lampDesk(O.newPanel({ state: 'results', query: 'tide alerts tidepool', rows: RESULTS, cur: 0 })),
    phone: () => O.inbox(W.inbox({})) + O.newPanel({ state: 'results', query: 'tide alerts tidepool', rows: RESULTS, cur: 0 }),
  }));

  const FORM = { mode: 'design', dir: '~/code/tidepool', idea: D.IDEA, back: 'Other results' };
  start('start-form', 'The start form, filled', 'Where, what you want, and whether to work it as a design. With the switch off this is round 6’s start form and starts an ordinary session. The words become the design’s “What you asked for”, unchanged.', () => ({
    desk: () => lampDesk(O.startPanel('New design', FORM, `${O.kbd('N')} or ${O.kbd('⌘K')}`)),
    phone: () => O.inbox(W.inbox({})) + O.startPanel('New design', FORM),
  }));
  start('start-starting', 'The start form, starting', 'Nothing shows as started until the server answers. The button is closed while it is sent.', () => ({
    desk: () => lampDesk(O.startPanel('New design', { ...FORM, starting: true }, `${O.kbd('N')} or ${O.kbd('⌘K')}`)),
    phone: () => O.inbox(W.inbox({})) + O.startPanel('New design', { ...FORM, starting: true }),
  }));
  start('start-refused', 'The start form, refused', 'A refusal is said where it belongs: under the directory when the directory is the problem, under the button when the server gave another reason. The words are kept.', () => ({
    desk: () => lampDesk(O.startPanel('New design', { ...FORM, dir: '~/code/tidepol', dirError: 'No such directory on halyard. Nothing was started.' }, `${O.kbd('N')} or ${O.kbd('⌘K')}`)),
    phone: () => O.inbox(W.inbox({})) + O.startPanel('New design', { ...FORM, dir: '~/code/tidepol', dirError: 'No such directory on halyard. Nothing was started.' }),
  }));

  // An ordinary conversation that has been circling the problem, before it is a design.
  const PRE = [
    { k: 'you', at: '12:48', text: ['Why did a pilot see yesterday’s table at 06:10?'] },
    { k: 'tools', list: [{ name: 'Read', arg: 'tables/publish.go' }, { name: 'Grep', arg: 'published_at', note: '6 matches' }] },
    { k: 'reply', at: '12:51', md: ['The table was republished at 05:52 and nothing tells anyone. The app shows whatever it last fetched; the pilot’s phone had fetched at 05:40.'] },
    { k: 'you', at: '13:01', text: [D.IDEA] },
  ];
  const preConvo = (x = {}) => D.convo({ title: 'Why a pilot saw yesterday’s table', work: {}, items: PRE, dock: { state: 'done', what: '· 12:51', name: 'tidepool', draft: x.draft, focused: !!x.draft }, ...x });
  const MORE = [{ label: 'Make this a design…', icon: 'design', hover: true, sub: 'work it into contracts' }, 'sep', { label: 'Open in a new window', icon: 'open' }, { label: 'Hide the meters', icon: 'host', kbd: 'm' }, { label: 'Archive', icon: 'archive', kbd: 'A' }];
  start('start-in-convo', 'Starting from inside a conversation', 'Any conversation can become the one that works a design. Make this a design is in its More menu; saying it in words does the same. The conversation stays an ordinary session.', () => ({
    desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, pages: [preConvo({ titleMenu: O.menu(MORE) })] }),
    phone: () => preConvo(), phoneOver: () => O.sheet(O.menu(MORE), { title: 'Why a pilot saw yesterday’s table', sub: 'tidepool' }),
  }), { differs: ['On touch the menu is a sheet, opened from More in the title row.'] });

  const CONVERT = { mode: 'convert', name: 'tide-alerts', idea: D.IDEA };
  start('start-convert', 'Make this a design', 'The form asks for two things: a name, and what you asked for. Both are filled from the conversation and are yours to change; the second is copied from your own last message, never rewritten.', () => ({
    desk: () => O.desk({ inboxState: 'rail', open: D.ROW_ID, pages: [preConvo()], over: O.startPanel('Make this conversation a design', CONVERT, 'this conversation works it') }),
    phone: () => preConvo(), phoneOver: () => O.startPanel('Make this conversation a design', CONVERT),
  }));

  const SAID = [...PRE, { k: 'you', at: '13:02', text: ['Make this a design.'] }, { k: 'tools', list: [{ name: 'design_start', arg: 'tide-alerts · from what you asked at 13:01' }] }, ...D.TALK.start.slice(1)];
  start('start-said', 'Said in words: the first moment in the conversation', 'The conversation started the design with a tool call. The transcript keeps one line where it was started, and the rail gains the design’s tile, live, with no dots yet because it has no contract. Nothing waits on you.', () => ({
    convo: { title: 'Why a pilot saw yesterday’s table', items: SAID, work: D.work({ live: true, state: 'exploring' }), dock: D.DOCK.working('step_start', 'research · How is a table published?', '0:08') },
    phone: () => D.convo({ title: 'Why a pilot saw yesterday’s table', items: SAID, work: D.work({ live: true, state: 'exploring' }), dock: D.DOCK.working('step_start', 'research · How is a table published?', '0:08') }),
  }), { differs: ['On touch the design’s tile is in the strip under the title row; it opens the design as the next page.'] });

  const GOALFILE = '# Tide alerts\n\nTell the harbour office and the pilots on shift when a published\ntide table changes, and say what changed.\n\n- A wrong port in an alert is severe.\n- Do not change how tables are published.';
  const GOAL = { mode: 'goal', dir: '~/code/tidepool', file: 'goals/tide-alerts.md', preview: GOALFILE, previewNote: '7 of 19 lines', back: 'Other results' };
  start('start-goal', 'Starting from a goal file', 'A goal file drives the same flow with nobody present. The form shows the file’s first lines and says what that means before you start it: the conversation answers its own questions, decides, and accepts, and marks every one of those as its own.', () => ({
    desk: () => lampDesk(O.startPanel('Run a goal file', GOAL, `${O.kbd('N')} or ${O.kbd('⌘K')}`)),
    phone: () => O.inbox(W.inbox({})) + O.startPanel('Run a goal file', GOAL),
  }));
  start('start-goal-missing', 'A goal file that is not there', 'The file is checked before anything starts.', () => ({
    desk: () => lampDesk(O.startPanel('Run a goal file', { ...GOAL, file: 'goals/tide-alert.md', preview: '', fileError: 'No file at ~/code/tidepool/goals/tide-alert.md. Nothing was started.' }, `${O.kbd('N')} or ${O.kbd('⌘K')}`)),
    phone: () => O.inbox(W.inbox({})) + O.startPanel('Run a goal file', { ...GOAL, file: 'goals/tide-alert.md', preview: '', fileError: 'No file at ~/code/tidepool/goals/tide-alert.md. Nothing was started.' }),
  }));

  const FIRST = () => D.design({ stage: 'Explore', tone: 'live', pills: [['exploring · just now', 'live']], stageWords: { Explore: 'reading the repository' },
    now: 'The conversation is reading the repository. Each research report shows here as it returns.', log: D.log('start') });
  start('design-first-moment', 'A design’s first moment', 'A design is a record from the moment it is started: what you asked for, in your words, and a track with everything ahead. A page has no empty sections, so nothing else is drawn until it exists.', () => ({
    convo: { items: D.talk('start'), work: D.work({ live: true, state: 'exploring' }), dock: D.DOCK.working('step_start', 'research · How is a table published?', '0:08') },
    tone: 'live', record: () => O.designPage(FIRST()),
  }), { differs: ['On touch the design is a page of its own; its conversation is the bar at its foot.'] });
})();
