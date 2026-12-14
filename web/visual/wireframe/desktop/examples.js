// No controller or live sessions. The reader uses example transcripts.
// The field, paired work and designs use the existing Round 11 desk wireframe.
const projects = ['orrery','savecraft','commonframe']
const cases = {
  inbox: ['Inbox', 'All projects', 'inbox'],
  android: ['Android backscroll', 'orrery', 'chat', 'vermissian', 'Earlier messages load in pages of 100.', 'Done'],
  fleet: ['Host fleet', 'orrery', 'chat', 'ultraviolet', 'Checking how a late host reports its status.', 'Working'],
  tabs: ['Desktop tabs', 'orrery', 'chat', 'vermissian', 'Should pinned tabs follow you between windows?', 'Needs you'],
  gates: ['Slow gate runs', 'orrery', 'chat', 'vermissian', 'Found the extra rebuild on the gate host.', 'Done'],
  usage: ['Account usage', 'orrery', 'chat', 'gnomon', 'Comparing the reset times on two accounts.', 'Working'],
  notes: ['Release notes', 'orrery', 'chat', 'vermissian', 'Ready for review.', 'Done'],
  hud: ['Player overlay', 'savecraft', 'chat', 'gnomon', 'Testing the overlay at three resolutions.', 'Working'],
  imports: ['Save imports', 'savecraft', 'chat', 'ultraviolet', 'The import finished without warnings.', 'Done'],
  ship: ['Release notes', 'savecraft', 'chat', 'ultraviolet', 'Which changes go into the preview build?', 'Needs you'],
  map: ['Planet detail', 'commonframe', 'chat', 'gnomon', 'The orbit labels now stay in view.', 'Done'],
  deck: ['Deck pipeline', 'commonframe', 'chat', 'gnomon', 'Rendering the next set of cards.', 'Working'],
  field: ['Project field', 'orrery','field', 'field'],
  work: ['Account groups', 'orrery','work','design:accounts-round9+conv:7c0c46d4','sulphur'],
  mars: ['Android bugs and the host fleet', 'orrery','conversation','conv:d8cfd49a','mars'],
  tweaks: ['Usability tweaks and round 8 wrap-up','orrery','conversation','conv:55642ea1','venus','Needs you'],
  budget: ['Usage dashboard','orrery','design','design:usage-dashboard'],
  capacity: ['Host capacity and the stall fixes','orrery','conversation','conv:00e75975','jupiter'],
  spend: ['Claude Code usage dashboard and accounts','orrery','conversation','conv:7c0c46d4','sulphur'],
  sfield: ['Project field','savecraft','field','p:savecraft/field'],
  cfield: ['Project field','commonframe','field','p:commonframe/field']
}
const current = Object.keys(cases).filter(k=>cases[k][2]==='chat')
const future = Object.keys(cases).filter(k=>!current.includes(k)&&k!=='inbox')
const examples = {
  android: [
    ['You','I want to be able to scroll back as far as I like. Can we fetch older messages as I scroll up?'],
    ['Orrery','Android was using 50 as both the initial page size and the maximum history. I’ll keep the opening read small and ask for earlier pages as you reach the top.'],
    ['You','And if I get a new reply while I’m halfway through reading?'],
    ['Orrery','Your reading position stays put. The reply lands at the bottom, and a shortcut takes you there when you’re ready.'],
    ['check','Checked 150 messages across two pages'],
    ['Orrery','The first page opens with the newest 50 items. Scrolling up adds 100 earlier items above the visible reply. You can keep going as long as the server has history.'],
  ],
  fleet: [
    ['You','Can one slow machine still hold up the rest of the fleet?'],
    ['Orrery','I’m following a request from the controller to each host. The slow one is still processing its previous call. The others are free to take work.'],
    ['check','Compared three host reports'],
    ['Orrery','I’ll keep watching while the delayed host catches up. You can leave this tab open or close it. The check continues either way.']
  ],
  tabs: [
    ['You','I often have a few conversations in the same project. I want each one to have its own tab.'],
    ['Orrery','You can keep the inbox on the left and open each conversation next to it. The project name sits under each title, so two tabs called Release notes are still easy to tell apart.'],
    ['You','How would this work with Magnum?'],
    ['Orrery','A design and the conversation steering it stay together in one tab. You can still keep the project field open in another.'],
  ]
}
const scenarios = [
  ['today','Inbox','Pin your inbox and open multiple conversations from the same project.'],
  ['new','New tab','Search across projects. Open another copy even if the first is already visible.'],
  ['field','Magnum','Explore the field. Ctrl-click a seal or piece to open it in a background tab.'],
  ['work','Work pair','The design and its steering conversation travel together in a single tab.'],
  ['solo','Conversation','Use the field beside a conversation. Change the backdrop in the tab strip.'],
  ['mix','Backdrops','Choose what shows through the timeline and conversation independently.'],
  ['glass','Desktop','Your wallpaper behind both panes.'],
  ['map','Field','The project field behind both panes.'],
  ['color','Colors','Right-click a tab to change its color or title.'],
  ['title','Rename','Follow the same conversation in two different tabs.'],
  ['many','Many tabs','Find a tab by its directory or title, and distinguish two sets of release notes.'],
  ['windows','Two windows','Drag tabs between the two windows. Pin different places in each.']
]
