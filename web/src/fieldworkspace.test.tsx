import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "./desktop/fixture";
import { newTab } from "./desktop/tabs";
import { renderClient } from "./fieldworkspace";
import { subjects } from "./fieldsubjects";
import { HostStatusResponseSchema, SeenResponseSchema, ResolveProjectResponseSchema, StartResponseSchema, SessionsWatchConversationResponseSchema, WatchConversationResponseSchema } from "./gen/vada/v1/vada_pb";
import { MessageReceiptSchema } from "./gen/vada/v1/inbox_pb";
import { startedSession } from "./started";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom } from "./testdom";
import { turn } from "./testwait";

test("desktop Field returns to its Inbox and retains native readers without syncing local starters", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app,state,bridge} = fixture();
  const inbox = newTab({kind:"inbox"},[]);
  state.windows[0] = {...state.windows[0], tabs:[inbox],selected:inbox.id};
  const host = "host";
  const dir = "/repo";
  app.rows = [{...startedSession("session",app.now),host,project:dir,repositoryId:"r",directorDesigns:["Design"]}];
  app.clients.host.status = async () => create(HostStatusResponseSchema,{
    ownerScope:"owner",hosts:[{name:host,reachable:true,checkouts:[{dir,repositoryId:"r"}]}],
  });
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => { button.click(); await turn(); });
    await act(turn);
  };
  await act(async () => { render(renderClient(app,{bridge}),root); await turn(); });
  await act(turn);
  await click(".field-entry");
  await click(".fp-node");
  assert.ok(root.querySelector('.fw-thread[data-session="session"]'));
  await click(".ft-new");
  assert.ok(root.querySelector(".field-starter"));
  await click(".ft-field");
  await click(".fw-back button");
  const win = state.windows[0];
  assert.deepEqual(win.tabs.map(tab => tab.panes[0].target),[{kind:"inbox"},{kind:"session",session:"session"}]);
  assert.equal(win.selected,inbox.id);
  assert.ok(root.querySelector(".dt-view:not([hidden]) .field-entry"));
  assert.ok(!root.querySelector(".field-workspace"));
});

test("Field stops reporting the Inbox selection while access is pending or refused", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app} = fixture();
  const views: (string | undefined)[] = [];
  let refuse!: () => void;
  app.clients.host.status = () => new Promise((_, reject) => { refuse = () => reject(new Error("offline")); });
  await act(async () => {
    render(renderClient({...app, onViewing:view => views.push(view.value)}),root);
    await turn();
  });
  const inbox = views.at(-1);
  assert.ok(inbox);
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => { button.click(); await turn(); });
  };
  await click(".field-entry");
  assert.match(root.textContent!,/Opening Field/);
  assert.equal(views.at(-1),undefined);
  await act(async () => { refuse(); await turn(); });
  assert.match(root.textContent!,/Could not load Field/);
  assert.equal(views.at(-1),undefined);
  await click(".fw-error button:last-child");
  assert.equal(views.at(-1),inbox);
});

test("opening input counts towards Field dwell and a failed seen write can be retried in place", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app} = fixture();
  app.rows = [{...startedSession("reader",app.now), host:"one",project:"/repo",repositoryId:"repo",
    directorDesigns:["Design"],unseen:true,seen:0}];
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:"owner",
    hosts:[{name:"one",reachable:true,checkouts:[{dir:"/repo",repositoryId:"repo"}]}]});
  const watches: AbortSignal[] = [];
  const watch = app.clients.sessions.watchConversation;
  app.clients.sessions.watchConversation = (request,options) => {
    watches.push(options!.signal!);
    return watch(request,options);
  };
  const writes: string[] = [];
  app.clients.control.seen = async request => {
    writes.push(request.id!);
    if (writes.length === 1) throw new Error("offline");
    return create(SeenResponseSchema);
  };
  Object.defineProperty(document,"hasFocus",{value:() => true});
  mockTimers(t, ["setTimeout", "Date"]);
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => {
      button.dispatchEvent(new window.Event("pointerdown",{bubbles:true}));
      button.click();
      await turn();
    });
    await act(turn);
  };
  await act(async () => { render(renderClient(app),root); await turn(); });
  await click(".field-entry");
  await click(".fp-node");
  const reader = root.querySelector<HTMLElement>(".fw-thread .reader")!;
  Object.defineProperties(reader,{scrollHeight:{value:900},clientHeight:{value:300}});
  reader.scrollTop = 600;
  const composer = root.querySelector<HTMLTextAreaElement>(".fw-thread textarea")!;
  composer.focus();
  const page = new window.KeyboardEvent("keydown",{key:"PageUp",bubbles:true,cancelable:true});
  await act(() => { composer.dispatchEvent(page); });
  assert.ok(page.defaultPrevented && document.activeElement === composer);
  assert.equal(reader.scrollTop,340);
  await act(() => t.mock.timers.tick(999));
  assert.deepEqual(writes,[]);
  await act(async () => { t.mock.timers.tick(1); await turn(); });
  assert.deepEqual(writes,["reader"]);
  assert.match(root.querySelector(".fw-thread [role=alert]")?.textContent ?? "",/could not mark seen/);
  await click(".fw-thread [role=alert] button");
  assert.deepEqual(writes,["reader","reader"]);
  assert.ok(!root.querySelector(".fw-thread [role=alert]"));
  assert.ok(!root.querySelector(".ft-tab [data-unread]"));
  await click(".ft-field");
  assert.ok(watches.length >= 2 && watches.every(signal => signal.aborted));
  await click(".fp-chats");
  assert.doesNotMatch(root.querySelector(".fp-panel")!.textContent!,/Unread/);
  const cycle = new window.KeyboardEvent("keydown",{key:"Tab",ctrlKey:true,bubbles:true,cancelable:true});
  await act(() => { document.dispatchEvent(cycle); });
  assert.ok(!cycle.defaultPrevented);
  assert.ok(root.querySelector(".fp-panel"));
});

function browser(t: TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app} = fixture();
  const status = create(HostStatusResponseSchema,{ownerScope:"owner",hosts:[
    {name:"one",reachable:true,checkouts:[{dir:"/repo",repositoryId:"r"}]},
    {name:"two",reachable:true,checkouts:[{dir:"/other",repositoryId:"r"}]},
  ]});
  app.rows = [];
  app.clients.host.status = async () => status;
  const draw = async () => {
    await act(async () => { render(renderClient({...app,host:status}),root); await turn(); });
    await act(turn);
  };
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => { button.click(); await turn(); });
    await act(turn);
  };
  return {app,status,draw,root,click};
}

async function secondCheckout(t: TestContext) {
  const view = browser(t);
  const {root,draw,click} = view;
  await draw();
  await click(".field-entry");
  const choose = (value: string) => act(() => {
    const select = root.querySelector<HTMLSelectElement>('[aria-label="Active checkout"]')!;
    select.value = value;
    select.dispatchEvent(new window.Event("change",{bubbles:true}));
  });
  await choose("1");
  const target = () => ["Host","Folder"].map(label =>
    root.querySelector<HTMLInputElement>('.field-starter [aria-label="'+label+'"]')?.value);
  return {...view,choose,target};
}

test("the second checkout survives offline reload and reconnect before inventory refresh", async t => {
  const {app,root,draw,click,status,target} = await secondCheckout(t);
  await click(".ft-new");
  assert.deepEqual(target(),["two","/other"]);
  await click(".ft-field");
  await act(() => render(null,root));
  const checkouts = status.hosts[1].checkouts;
  status.hosts[1].reachable = false;
  status.hosts[1].checkouts = [];
  const offline = create(HostStatusResponseSchema,{ownerScope:status.ownerScope,hosts:[status.hosts[0]]});
  app.clients.host.status = async () => offline;
  await draw();
  await click(".ft-new");
  assert.deepEqual(target(),["two","/other"]);
  await click(".ft-field");

  // The ordinary poll sees the machine before Field receives its checkouts.
  status.hosts[1].reachable = true;
  const fresh = create(HostStatusResponseSchema,{
    ownerScope:status.ownerScope,hosts:[status.hosts[0],{...status.hosts[1],checkouts}],
  });
  let refresh!: () => void;
  app.clients.host.status = request => request.includeCheckouts
    ? new Promise(resolve => { refresh = () => resolve(fresh); })
    : Promise.resolve(status);
  await draw();
  await click(".ft-new");
  assert.deepEqual(target(),["two","/other"]);
  await click(".ft-field");
  await act(async () => { refresh(); await turn(); });
  await click(".ft-new");
  assert.deepEqual(target(),["two","/other"]);
});

test("a remapped selection requires a project decision or a deliberate checkout switch", async t => {
  const {app,root,draw,click,status,choose,target} = await secondCheckout(t);
  await act(() => render(null,root));
  status.hosts[1].checkouts[0].repositoryId = "replacement";
  app.clients.host.resolveProject = async request => create(ResolveProjectResponseSchema,{
    dir:request.dir,repositoryId:request.host === "two" ? "replacement" : "r",
  });
  await draw();
  assert.match(root.querySelector(".fw-back")!.textContent!,/two · \/other \(project changed\)/);
  await click(".ft-new");
  assert.deepEqual(target(),["two","/other"]);
  const prompt = root.querySelector<HTMLTextAreaElement>('.field-starter [aria-label="Prompt"]')!;
  await act(() => {
    prompt.value = "Keep my selected machine";
    prompt.dispatchEvent(new window.Event("input",{bubbles:true}));
  });
  assert.match(root.querySelector(".field-starter")!.textContent!,/Use other off Field/);
  assert.ok(root.querySelector<HTMLButtonElement>(".field-starter button.primary")!.disabled);
  await click(".ft-field");
  await choose("0");
  await click(".ft-new");
  assert.deepEqual(target(),["one","/repo"]);
});

test("an empty project appears after host reconnect without leaving Field", async t => {
  const {app,root,draw,click,status} = browser(t);
  status.hosts[1].reachable = false;
  status.hosts[1].checkouts = [];
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:"owner",
    hosts:[status.hosts[0],...(status.hosts[1].reachable ?
      [{name:"two",reachable:true,checkouts:[{dir:"/empty",repositoryId:"b"}]}] : [])]});
  await draw();
  await click(".field-entry");
  status.hosts[1].reachable = true;
  await draw();
  await click(".fp-project");
  assert.match(root.querySelector(".fp-panel")!.textContent!,/empty/);
});

test("two Directors sharing a session keep distinct copied bindings through projection loss", async t => {
  const {app,draw,click,root} = browser(t);
  const session = {...startedSession("shared",app.now),host:"one",project:"/repo",repositoryId:"r"};
  app.rows = [{...session,directorDesigns:["A","B"]}];
  await draw();
  await click(".field-entry");
  await click(".fp-point:first-of-type .fp-node");
  const tab = root.querySelector(".ft-tab")!;
  await act(() => { tab.dispatchEvent(new window.MouseEvent("contextmenu",{bubbles:true})); });
  await click('[role=menuitem]:nth-child(2)');
  const titles = () => [...root.querySelectorAll(".fw-thread h1")].map(el => el.textContent);
  assert.deepEqual(titles(),["A","A"]);
  await click(".ft-field");
  await click(".fp-point:last-child .fp-node");
  assert.deepEqual(titles(),["A","B"]);
  app.rows = [session];
  await draw();
  assert.deepEqual(titles(),[]);
  await click(".ft-field");
  await click(".fp-chats");
  await click(".fp-row");
  assert.deepEqual(titles(),["New session"]);
  app.rows = [{...session,directorDesigns:["B"]}];
  await draw();
  await click(".ft-open");
  assert.match(root.textContent!,/Conversation unavailable/);
  assert.deepEqual(titles(),[]);
});

test("switching away and back keeps the per-host model request", async t => {
  const {app,draw,click} = browser(t);
  const hosts: string[] = [];
  app.clients.host.conversationModels = request => {
    hosts.push(request.host!);
    return new Promise(() => {});
  };
  await draw();
  await click(".field-entry");
  await click(".ft-new");
  await click(".ft-field");
  await click(".ft-open");
  assert.deepEqual(hosts,["one"]);
});

test("a transferred native copy requires its own Design in the receiving window", async t => {
  browser(t);
  const entries = ["A","B"].map(id => ({
    id,sessionId:"s",director:true,title:id,preview:"",unread:false,activity:"",
  }));
  const from = subjects("owner",true);
  from.bind("original","B");
  from.onCopy("original","moved");
  from.bind("original","A");
  const to = subjects("owner",true);
  assert.equal(to.resolve("moved",entries)?.title,"B");
  assert.equal(to.resolve("moved",entries.slice(0,1)),undefined);
  assert.equal(to.resolve("original",entries)?.title,"A");
  assert.equal(subjects("different",true).resolve("moved",entries),undefined);
});

test("a provisional start uses fresh admission and bounds its label before list handoff", async t => {
  const {app,draw,root,click} = browser(t);
  const checked: string[] = [];
  app.clients.host.resolveProject = async (request,options) => {
    assert.ok(options?.signal);
    checked.push(request.dir!);
    return create(ResolveProjectResponseSchema,{dir:"/repo",repositoryId:"r"});
  };
  const submissions: unknown[] = [];
  app.clients.control.start = async request => {
    submissions.push(request);
    return create(StartResponseSchema,{id:request.id});
  };
  await draw();
  await click(".field-entry");
  await click(".ft-new");
  const prompt = root.querySelector<HTMLTextAreaElement>('[aria-label="Prompt"]')!;
  await act(() => {
    prompt.value = "x".repeat(4096);
    prompt.dispatchEvent(new window.Event("input",{bubbles:true}));
  });
  await click(".field-starter button.primary");
  assert.deepEqual(checked,["/repo","/repo"]);
  assert.equal(submissions.length,1);
  assert.equal((submissions[0] as {expectedRepositoryId:string}).expectedRepositoryId,"r");
  assert.equal(root.querySelector(".fw-thread h1")?.textContent?.length,512);
  assert.ok(!Object.keys(window.localStorage).some(key => key.startsWith("vada.field.starts.")));
});

test("a watch detecting pane reuse after a list refresh removes the Field composer", async t => {
  const {app,draw,click,root} = browser(t);
  const pane = {...startedSession("original",app.now),host:"one",project:"/repo",repositoryId:"r",
    key:"pane:one:%1",id:"%1",kind:"pane" as const,archiveKind:"session" as const};
  app.rows = [pane];
  let reuse!: () => void;
  const replaced = new Promise<void>(resolve => { reuse = resolve; });
  app.clients.panes.watchConversation = async function* () {
    yield create(WatchConversationResponseSchema,{reset:true,seq:1n,state:{pane:{vadaId:"original"}}});
    await replaced;
    yield create(WatchConversationResponseSchema,{seq:2n,state:{pane:{vadaId:"replacement"}}});
  };
  await draw();
  await click(".field-entry");
  await click(".fp-chats");
  await click(".fp-row");
  app.rows = [{...pane}];
  await draw();
  assert.ok(root.querySelector(".fw-thread textarea"));
  await act(async () => { reuse(); await turn(); });
  assert.ok(!root.querySelector(".fw-thread textarea"));
  assert.match(root.textContent!,/Conversation unavailable/);
});

test("an owner change on a normal poll hides the old draft before Field status returns", async t => {
  const {app,draw,click,root,status} = browser(t);
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:"owner",hosts:status.hosts});
  await draw();
  await click(".field-entry");
  await click(".ft-new");
  const prompt = root.querySelector<HTMLTextAreaElement>('[aria-label="Prompt"]')!;
  await act(() => {
    prompt.value = "private";
    prompt.dispatchEvent(new window.Event("input",{bubbles:true}));
  });
  let complete!: () => void;
  app.clients.host.status = () => new Promise(resolve => {
    complete = () => resolve(create(HostStatusResponseSchema,{ownerScope:"next",hosts:status.hosts}));
  });
  status.ownerScope = "next";
  await draw();
  assert.ok(!root.querySelector(".field-starter"));
  await act(async () => { complete(); await turn(); });
  assert.ok(root.querySelector(".fp-board"));
  assert.ok(!root.querySelector(".ft-open"));
  await click(".ft-new");
  assert.equal(root.querySelector<HTMLTextAreaElement>('[aria-label="Prompt"]')?.value,"");
});

test("Field keeps Goal actions with the active session and drops stale controls", async t => {
  const {app,draw,click,root} = browser(t);
  app.rows = [{...startedSession("reader",app.now),host:"one",project:"/repo",repositoryId:"r",directorDesigns:["Design"]}];
  let change!: (id:string, summary:string) => void;
  app.clients.sessions.watchConversation = async function* ({id}, options) {
    const signal = options!.signal!;
    let seq = 1n;
    let session = {id,goalSummary:"Goal · active\nCheck the parser",goalActions:["pause"]};
    while (!signal.aborted) {
      const next = new Promise<void>(resolve => {
        change = (id,goalSummary) => { session = {id,goalSummary,goalActions:["pause"]}; resolve(); };
        signal.addEventListener("abort",() => resolve(),{once:true});
      });
      yield create(SessionsWatchConversationResponseSchema,{reset:seq === 1n,seq:seq++,state:{session}});
      await next;
    }
  };
  const sent: string[][] = [];
  app.clients.outbox.send = async (body,id = "") => {
    if (body.case === "say") sent.push([body.value.id,body.value.text]);
    return {id,receipt:create(MessageReceiptSchema)};
  };
  await draw();
  await click(".field-entry");
  await click(".fp-node");
  const button = ".fw-thread > header .goal";
  await click(button);
  const action = document.querySelector<HTMLButtonElement>("dialog.goal-details .goal-actions button");
  assert.ok(action);
  await act(async () => { action.click(); await turn(); });
  assert.deepEqual(sent,[["reader","/goal pause"]]);
  await click(button);
  await click(".ft-field");
  assert.ok(!document.querySelector("dialog.goal-details"));
  assert.ok(!root.querySelector(button));
  await click(".fp-node");
  await click(button);
  await act(async () => { change("reader",""); await turn(); });
  assert.ok(!document.querySelector("dialog.goal-details"));
  assert.ok(!root.querySelector(button));
  await act(async () => { change("reader","Goal · resumed"); await turn(); });
  await click(button);
  await act(async () => { change("other","Goal · active"); await turn(); });
  assert.ok(!document.querySelector("dialog.goal-details"));
  assert.ok(!root.querySelector(button));
});
