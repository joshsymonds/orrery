import { strict as assert } from "node:assert";
import { test } from "node:test";
import { appId, version, type Command, type HostEvent, type Workspace } from "../web/src/desktop/contracts";
import { connectionPanel, offlinePage, retries } from "./connection";
import { Authority, allowedResource, browserURL, serviceOrigin } from "./authority";
import { Windows } from "./windows";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createWorkspaceStore } from "./state";

const profile = { service: "https://service.test", profile: "work" };
const envelope = { ...profile, version, appId, window: "a", request: "one" } as const;

test("DesktopHost top level authority", () => {
  const sender = { ...profile, window: "a", origin: profile.service, authorized: true, topLevel: true };
  const ledger = new Authority();
  const command = { ...envelope, kind: "close" };
  for (const patch of [{ authorized: false }, { topLevel: false }, { window: "other" },
    { origin: "https://foreign.test" }, { profile: "private" }]) {
    assert.equal(ledger.admit({ ...sender, ...patch }, command), false);
  }
  assert.equal(ledger.admit(sender, { ...command, path: "/tmp" }), false);
  assert.ok(ledger.admit(sender, command));
  assert.equal(ledger.admit(sender, command), false);
});

test("DesktopHost browser handoff allows only credential-free web links", () => {
  for (const url of ["http://192.0.2.1:19423/?split#current", "https://example.org/a%20b?x=1&y=2#part"]) {
    assert.equal(browserURL(url), url);
  }
  for (const url of [null, {}, "//example.org", "file:///tmp/file", "data:text/plain,hi", "javascript:void(0)",
    "mailto:test@example.org", "vada:retry", "https://user:secret@example.org/", "https://", "blob:https://example.org/id"]) {
    assert.equal(browserURL(url), null);
  }
});

test("DesktopHost rejected navigation", () => {
  const site = serviceOrigin(profile.service);
  assert.equal(serviceOrigin("http://127.0.0.1:3000/"), "http://127.0.0.1:3000");
  assert.ok(allowedResource(site, site + "/#inbox", "mainFrame"));
  assert.ok(allowedResource(site, site + "/main.js", "script"));
  assert.ok(allowedResource(site, "blob:" + site + "/object", "image"));
  assert.ok(!allowedResource(site, "blob:https://foreign.test/object", "image"));
  assert.ok(!allowedResource(site, "blob:" + site + "/object", "script"));
  assert.equal(allowedResource(site, site, "subFrame"), false);
  assert.ok(allowedResource(site, site + "/math.html#inline", "subFrame"));
  assert.ok(allowedResource(site, site + "/diagram.html", "subFrame"));
  assert.equal(allowedResource(site, "https://foreign.test/math.html", "subFrame"), false);
  assert.equal(allowedResource(site, site + "/math.html?query", "subFrame"), false);
  for (const url of ["https://service.test.evil", "https://user@service.test", site + "/redirect",
    site + "/?secret", "http://service.test", "file:///tmp", "blob:https://service.test/x", "javascript:void(0)"]) {
    assert.equal(allowedResource(site, url, "mainFrame"), false);
  }
  assert.throws(() => serviceOrigin("https://user:password@service.test"));
  assert.throws(() => serviceOrigin("http://service.test"));
});

test("DesktopHost stale window transfer", async () => {
  const tab = { id: "t", copy: "c", label: null, accent: null, divider: 0.5, selectedPane: "p",
    panes: [{ id: "p", target: { kind: "inbox" }, draft: "private", source: "desktop", opacity: 0.5,
      anchor: null, availability: "ready" }] } as const;
  let state: Workspace = { ...profile, version, appId, revision: 1, windows: [
    { id: "a", tabs: [{ ...tab, panes: [...tab.panes] }], pins: [], selected: "t", recent: [] },
    { id: "b", tabs: [], pins: [], selected: null, recent: [] },
  ] };
  const events: HostEvent[] = [];
  const client = { send(e: HostEvent) { events.push(e); }, close() {}, title() {}, focus() {}, focused: () => false };
  const host = new Windows({
    async read() { return state; },
    async compareAndSwap(_, expected, next) {
      assert.equal(expected, state.revision);
      state = next;
      return { result: "committed", state };
    },
  }, profile, () => {});
  await host.start();
  let request = 0;
  const bound = host.bind(client, () => true);
  const send = (c: Command) => bound.dispatch({ ...profile, window: c.window, origin: profile.service,
    authorized: true, topLevel: true }, { ...c, request: String(++request) });
  const hello = { ...envelope, kind: "hello", requested: ["transfer"] } as const;
  await send({ ...hello, requested: [...hello.requested] });
  const transfer = { ...envelope, kind: "transfer", transfer: "move", tab: "t", destination: "b", revision: 1 } as const;
  assert.equal((await send(transfer)).kind, "ok");
  await send({ ...hello, requested: [...hello.requested], window: "b" });
  assert.ok(events.some(e => e.kind === "deactivated" && e.window === "b"));
  assert.deepEqual(events.filter(e => e.window === "b").map(e => e.kind),
    ["snapshot", "deactivated", "offer", "welcome"]);
  const ack = { ...envelope, kind: "ack", transfer: "move", window: "b", decision: "accept" } as const;
  assert.equal((await send({ ...ack, window: "a" })).kind, "refused");
  await send({ ...envelope, kind: "update", revision: 1, next: state.windows[0] });
  assert.equal((await send(ack)).kind, "cancelled");
  assert.equal(state.windows[0].selected, "t");
  assert.equal((await send({ ...transfer, revision: 2, transfer: "fresh" })).kind, "ok");
  assert.equal((await send({ ...ack, transfer: "fresh" })).kind, "committed");
  assert.equal(state.windows[0].tabs.length, 0);
  assert.equal(state.windows[1].tabs[0].panes[0].draft, "private");
  assert.equal((await send({ ...ack, transfer: "fresh" })).kind, "refused");
});

test("Desktop recovery distinguishes server interruptions from refused access", () => {
  for (const reason of ["network", "service", "access", "workspace"] as const) {
    const page = decodeURIComponent(offlinePage(profile.service, reason));
    assert.match(page, /<title>Vada<\/title>/);
    assert.match(page, /service\.test/);
    assert.match(page, /href="vada:retry">Reconnect/);
    assert.match(page, /default-src 'none'/);
    assert.doesNotMatch(page, /<script|<iframe|vadaDesktop/);
    assert.equal(retries(reason), reason === "network" || reason === "service");
    assert.equal(page.includes("automatically"), retries(reason));
  }
  assert.match(connectionPanel(profile.service, "inbox"), /inbox hasn’t answered/);
});

async function windowsWithOwners(pinned = false, root?:string) {
  const parked = {id:"private",copy:"copy",owner:"A",label:null,accent:null,divider:0.5,selectedPane:"p",
    panes:[{id:"p",target:{kind:"inbox"},draft:"unsent A",source:"desktop",opacity:0.5,
      anchor:{entry:"anchor",offset:42},availability:"ready"}]} as const;
  let state: Workspace = {...profile,version,appId,revision:1,windows:[
    {id:"a",tabs:[{...parked,panes:[...parked.panes]}],pins:pinned ? ["private"] : [],selected:"private",
      recent:[{...parked,id:"closed",copy:"old",selectedPane:"q",panes:[{...parked.panes[0],id:"q",draft:"undo me"}]}]},
    {id:"b",tabs:[],pins:[],selected:null,recent:[]},
  ]};
  const events: HostEvent[] = [];
  const store = root && createWorkspaceStore(root);
  if (store) await store.compareAndSwap(profile,0,state);
  const opened: string[] = [];
  let closed = false;
  const host = new Windows({
    async read() { return state; },
    async compareAndSwap(_,expected,next) {
      assert.equal(expected,state.revision);
      if (store) assert.equal((await store.compareAndSwap(profile,expected,next)).result,"committed");
      state = next;
      return {result:"committed",state};
    },
  },profile,id => opened.push(id));
  await host.start();
  const bound = host.bind({send:e => events.push(e),close(){closed=true;},title(){},focus(){},focused:()=>false},()=>true);
  let request = 0;
  const send = (c:Command) => bound.dispatch({...profile,window:c.window,origin:profile.service,authorized:true,topLevel:true},
    {...c,request:String(++request)});
  const hello = (window:string) => send({...envelope,window,kind:"hello",requested:["windows"]});
  await hello("a");
  return {host,hello,send,events,opened,state:()=>state,closed:()=>closed};
}

test("A repeat welcome reports that the workspace is still unfocused", async () => {
  const {hello,events} = await windowsWithOwners();
  events.length = 0;
  await hello("a");
  assert.deepEqual(events.map(e=>e.kind),["snapshot","deactivated","welcome"]);
});

for (const pinned of [false,true]) test("Closing a second account window preserves parked tabs and pins, pinned="+pinned,async t => {
  const root = mkdtempSync(join(tmpdir(),"parked-"));
  t.after(()=>rmSync(root,{recursive:true,force:true}));
  const {host,state,send,closed} = await windowsWithOwners(pinned,root);
  const recent = structuredClone(state().windows[0].recent);
  if (pinned) {
    assert.equal((await send({...envelope,kind:"close",owner:"A"})).kind,"refused");
    assert.ok(!closed());
  }
  const original = structuredClone(state().windows[0].tabs[0]);
  const result = await send({...envelope,kind:"close",owner:"B"});
  assert.equal(result.kind,"ok");
  assert.ok(closed());
  assert.ok(await host.remove("a"));
  assert.equal(state().windows.length,1);
  assert.deepEqual(state().windows[0].tabs,[original]);
  assert.deepEqual(state().windows[0].pins,pinned ? ["private"] : []);
  const restored = await createWorkspaceStore(root).read(profile);
  assert.deepEqual(restored?.windows[0].recent,recent);
  assert.deepEqual(restored,state());
});

test("Move to a new window offers the tab before the earliest destination welcome", async () => {
  const {send,hello,opened,state,events} = await windowsWithOwners();
  assert.equal((await send({...envelope,kind:"transfer",destination:"new",tab:"private",revision:1,transfer:"move",create:true})).kind,"ok");
  assert.ok(opened.includes("new"));
  await hello("new");
  assert.deepEqual(events.filter(e=>e.window==="new").map(e=>e.kind),["snapshot","deactivated","offer","welcome"]);
  assert.equal((await send({...envelope,window:"new",kind:"ack",decision:"accept",transfer:"move"})).kind,"committed");
  assert.deepEqual(state().windows.find(w=>w.id==="new")?.tabs.map(t=>t.id),["private"]);
});
