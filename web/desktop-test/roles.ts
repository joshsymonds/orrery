import assert from "node:assert/strict";
import { join } from "node:path";
import { _electron, type Locator, type Page } from "playwright-core";
import type { SyntheticService } from "./api";
import { service } from "./service";
import type { Row } from "../src/rows";

// Verify the rendered status separately from the scripted answer.
type Turn = {id: string; role: "scheduler" | "shipper"; text: string; reply: string; status: string};

const demo: Turn[] = [
  {id:"fleet", role:"scheduler", text:"Reserve Dock for gaming", reply:"Dock is reserved.", status:"Reserved"},
  {id:"release", role:"shipper", text:"Why is publication held?", reply:"You asked me to wait.", status:"Held"},
  {id:"release", role:"shipper", text:"Lift that one", reply:"Review is still required.", status:"In review"},
];

function rows(policy = "Available", release = "Held"): Row[] {
  const now = Math.floor(Date.now()/1000);
  const row = (id: string, repositoryId: string, label: string, host: string, serviceRole?:string): Row => ({
    id, key:"session:" + id, kind:"session", archiveKind:"headless", archiveId:id, repositoryId,
    label, host, serviceRole, project:repositoryId ? "/home/user/Personal/" + repositoryId : "",
    state:"idle", changed:now-240, seen:now, archived:false, unseen:false, putOff:false,
    summary:"", question:"", questionHash:"", tool:"",
  });
  return [
    {...row("work", "atlas", "Scheduling integration", "dock"), placementReason:"Configured default"},
    {...row("idle", "books", "", "harbor", "shipper"), roleStatus:"Idle · No release queued"},
    {...row("unconfigured", "catalog", "", "pier", "shipper"), roleStatus:"Unconfigured"},
    {...row("release", "atlas", "", "dock", "shipper"), roleStatus:"Scheduling · " + release},
    {...row("fleet", "", "", "", "scheduler"), roleStatus:"Fleet · 3 hosts",
      schedulerHosts:[{name:"Dock",status:policy}, {name:"Harbor",status:"Available"}, {name:"Pier",status:"Light work"}]},
  ];
}

async function conversations(view: Locator) {
  const list = view.locator(".inbox-rows");
  if (!await list.isVisible()) await view.getByRole("button", {name:"Conversations",exact:true}).click();
  await list.waitFor();
}

async function shot(page: Page, name: string, width: number) {
  await page.setViewportSize({width, height:785});
  await page.mouse.move(1,1);
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  const overflow = await page.locator(".dt-view:not([hidden]) :is(.inbox-rows,.service-row,.title-row,.dock-input):visible,.dt-bar")
    .evaluateAll(nodes => nodes.filter(n => n.scrollWidth > n.clientWidth + 1).map(n => n.className));
  await page.screenshot({path:join(process.env.ARTIFACTS!,name + ".png"), animations:"disabled"});
  const layout = await page.evaluate(() => {
    const root = document.documentElement;
    const tab = document.querySelector(".dt-flow [aria-selected=true]")?.closest(".dt-tab");
    const flow = document.querySelector(".dt-flow")!;
    return {width:root.clientWidth, total:root.scrollWidth,
      tab:tab?.clientWidth ?? 0, flow:flow.clientWidth,
      wide:[...document.querySelectorAll(".dt-workspace, .dt-usage, .u-strip, .u-groups, .u-provider")]
        .filter(n => n.scrollWidth > n.clientWidth + 1).map(n => [n.className,n.clientWidth,n.scrollWidth])};
  });
  console.log(name, layout);
  assert.deepEqual(overflow, [], name);
  assert.ok(layout.total <= layout.width + 1 && layout.flow >= layout.tab, name);
  console.log("Captured", name, width);
}

async function draftAcrossReply(page: Page, pane: Locator, api: SyntheticService, id: string, observed?: string) {
  const box = pane.locator(".dock-input textarea");
  if (observed) await pane.locator(".reader").getByText("Review is still required.").waitFor();
  await box.fill("lift");
  const time = Math.floor(Date.now()/1000);
  await api.items(id, [
    {kind:"prompt", time, text:"What about the new hold?", prompt_id:"new-" + id},
    {kind:"reply", time, text:"The new hold is for B."},
  ]);
  const reply = pane.locator(".reader").getByText("The new hold is for B.", {exact:true});
  await reply.waitFor();
  assert.ok(await reply.evaluate(node => {
    const bounds = node.closest(".reader")!.getBoundingClientRect();
    const rect = node.getBoundingClientRect();
    return rect.top >= bounds.top && rect.bottom <= bounds.bottom;
  }));
  assert.ok(!await pane.locator(".jump-latest").isVisible());
  await box.press("End");
  await box.pressSequentially(" that one");
  const sent = page.waitForResponse("**/vada.v1.Inbox/Send");
  await box.press("Enter");
  const response = await sent;
  assert.ok(response.ok());
  const {message} = response.request().postDataJSON();
  console.log("Draft through visible B", {observed, say:message.say});
  assert.deepEqual(message.say, {id, text:"lift that one", promptId:message.id,
    ...(observed && {observedPromptId:observed})});
}

async function restoreDraft(page: Page, view: Locator, api: SyntheticService) {
  const box = view.locator(".dock-input textarea");
  // The previous successful send cleared the reference. A fresh draft
  // starts from B. Navigate away to flush the edit before a renderer restart.
  await box.fill("Check again");
  await page.locator("[data-home] [role=tab]").click();
  await conversations(view);
  await view.locator('[data-key="session:release"]').click();
  await page.reload({waitUntil:"domcontentloaded"});
  assert.equal(await box.inputValue(), "Check again");
  const time = Math.floor(Date.now()/1000);
  await api.items("release", [
    {kind:"prompt", time, text:"What about C?", prompt_id:"new-c"},
    {kind:"reply", time, text:"Hold C."},
  ]);
  await view.locator(".reader").getByText("Hold C.", {exact:true}).waitFor();
  await box.fill("Check again please");
  const sent = page.waitForResponse("**/vada.v1.Inbox/Send");
  await box.press("Enter");
  const response = await sent;
  assert.ok(response.ok());
  const {message} = response.request().postDataJSON();
  assert.deepEqual(message.say, {id:"release", text:"Check again please", promptId:message.id,
    observedPromptId:"new-release"});
  console.log("Restored new draft", message.say);
}

async function backscroll(page: Page, panes: Locator, api: SyntheticService) {
  // A second client gets a new answer below our reading position.
  const time = Math.floor(Date.now()/1000);
  await api.items("release", [
    {kind:"prompt", time, text:"Why hold A?", prompt_id:"ask-a"},
    {kind:"reply", time, text:"Holding A.\n\n" + "Details of A.\n\n".repeat(60)},
  ]);
  const right = panes.nth(1);
  const reader = right.locator(".reader");
  const answer = reader.getByText("Holding A.", {exact:true});
  for (const pane of [panes.first(), right]) {
    await pane.locator(".reader").getByText("Holding A.", {exact:true})
      .evaluate(node => node.scrollIntoView({block:"center"}));
    await pane.locator(".jump-latest").waitFor();
  }
  await api.items("release", [
    {kind:"prompt", time, text:"Why hold B?", prompt_id:"ask-b"},
    {kind:"reply", time, text:"Holding B."},
  ]);
  for (const pane of [panes.first(), right]) {
    const unseen = pane.locator(".reader").getByText("Holding B.", {exact:true});
    await unseen.waitFor();
    assert.ok(await unseen.evaluate(node => node.getBoundingClientRect().top >=
      node.closest(".reader")!.getBoundingClientRect().bottom));
  }
  assert.ok(await answer.evaluate(node => {
    const bounds = node.closest(".reader")!.getBoundingClientRect();
    const rect = node.getBoundingClientRect();
    return rect.top >= bounds.top && rect.bottom <= bounds.bottom;
  }));
  await shot(page,"backscroll",1170);
  const box = right.locator(".dock-input textarea");
  await box.fill("lift that one");
  const followup = page.waitForRequest("**/vada.v1.Inbox/Send");
  await box.press("Enter");
  const say = (await followup).postDataJSON().message.say;
  assert.equal(say.id, "release");
  assert.equal(say.observedPromptId, undefined);
  console.log("Backscroll follow-up", say);
}

async function mappedProject(page: Page, view: Locator, api: SyntheticService) {
  const time = Math.floor(Date.now()/1000);
  const project = view.locator("section.read.project");
  const mapped = rows();
  const older = {host:"capture", dir:"/work/app.worktrees/demo"};
  mapped[0].started = time;
  // The synthetic desktop service has no scheduler. Return the checkout
  // from the request on both Create and List so the renderer routes the job.
  const schedules: Record<string, unknown>[] = [];
  await page.route("**/vada.v1.Schedules/List", route => route.fulfill({json:{schedules}}));
  await page.route("**/vada.v1.Schedules/Create", route => {
    const {id, title, prompt, project} = route.request().postDataJSON();
    const at = new Date((time+3600)*1000).toISOString();
    const schedule = {id, title, prompt, project, status:"scheduled", effective:{...project, harness:"codex"},
      timing:{at}, nextRun:String(time+3600), nextRunText:at};
    schedules.push(schedule);
    return route.fulfill({json:{schedule}});
  });
  const inventory = [...mapped,
    {...mapped[0], id:"older", label:"Older checkout", host:older.host, project:older.dir, started:time-600},
    {...mapped[0], id:"sub", label:"Subdirectory", host:older.host, project:"/work/app.worktrees/demo/src"},
    {...mapped[0], id:"other", label:"Independent repository", repositoryId:"other", host:older.host, project:"/work/app"},
    {...mapped[0], id:"same", label:"Unrelated checkout", repositoryId:"same", host:older.host, project:"/elsewhere/atlas"},
  ];
  await api.seed(inventory);
  await view.locator('[data-key="session:work"]').click();
  await view.locator(".dt-placement").filter({hasText:"dock · Configured default"}).waitFor();
  await page.getByRole("button", {name:"New tab", exact:true}).click();
  await conversations(view);
  await view.locator('[data-key="session:older"]').click();
  await view.locator(".dt-directory").filter({hasText:older.dir}).click();
  await project.locator(".proj-head .path").filter({hasText:older.dir}).waitFor();
  await shot(page,"mapped-project",1170);
  await project.getByText("Schedule work").click();
  const form = page.getByRole("dialog");
  await form.getByLabel("Title").fill("Atlas");
  await form.getByLabel("Prompt").fill("Run later");
  await form.getByLabel("From now").fill("1h");
  const create = page.waitForRequest("**/vada.v1.Schedules/Create");
  await form.getByText("Schedule it").click();
  const schedule = (await create).postDataJSON();
  assert.deepEqual(schedule.project, older);
  assert.ok(!schedule.creator && !schedule.overrides?.host && !schedule.overrides?.dir);
  console.log("Schedule project", schedule.project);
  await project.locator(".job-body").filter({hasText:"capture · default"}).waitFor();
  const badge = view.locator('.dir:has([data-key="session:release"]) [data-scheduled]');
  await badge.getByText("1 scheduled", {exact:true}).waitFor();
  // Only List can bring this failure to the card. Change the Shipper status to trigger a refresh.
  schedules[0].problem = "Host unavailable";
  const read = page.waitForResponse("**/vada.v1.Schedules/List");
  await api.seed(inventory.map(row => row.id === "release" ? {...row, roleStatus:"Scheduling · In review"} : row));
  assert.deepEqual((await (await read).json()).schedules[0].project, older);
  await badge.getByText("1 could not start", {exact:true}).waitFor();
  assert.equal(await view.locator('.dir:has([data-key="session:other"]) [data-scheduled]').count(), 0);
  await project.locator(".proj-head .path").filter({hasText:older.dir}).waitFor();
  for (const id of ["release", "work", "older", "sub"]) {
    await project.locator(`[data-key="session:${id}"]`).waitFor();
  }
  assert.equal(await project.locator('[data-key="session:other"],[data-key="session:same"]').count(), 0);
  assert.equal(await project.locator('.service-row[data-service="shipper"]').count(), 1);
  await shot(page,"mapped-schedule",1170);
  await project.getByText("New session here").click();
  const startAt = {host:await form.getByLabel("Host").inputValue(), dir:await form.getByLabel("Folder").inputValue()};
  assert.deepEqual(startAt, older);
  await page.route("**/vada.v1.Control/Start", route => route.abort());
  await form.getByLabel("Prompt").fill("Run now");
  const start = page.waitForRequest("**/vada.v1.Control/Start");
  await form.getByText("Start the session").click();
  const {host, dir} = (await start).postDataJSON();
  assert.deepEqual({host, dir}, older);
  console.log("Start project", {host, dir});
}

// The installed package exercises the routing matrix on a fresh Field.
// Reload to exercise discovery without waiting on poll timers.
export async function fieldRoles(page: Page, api: SyntheticService) {
  const owner = "a".repeat(64);
  const view = page.locator(".dt-view:not([hidden])");
  const selected = page.locator('.dt-tab:has([role=tab][aria-selected=true])');
  const tab = (id:string) => page.locator(`.dt-tab[data-tab="${id}"] [role=tab]`);
  const action = (name:string) => view.getByRole("button",{name,exact:true});
  const project = view.locator(".fp-project");
  const box = view.locator(".dock-input textarea");
  const reply = (text:string) => view.locator(".reader").getByText(text,{exact:true});
  const reload = () => page.reload({waitUntil:"domcontentloaded"});
  await action("Scheduler").waitFor();
  const baseline = (await api.calls("Inbox.Delivery")).length;

  const serviceRow = (id:string, repositoryId:string, project:string, roleStatus:string): Row => ({
    ...rows()[3], id, key:"session:"+id, archiveId:id, host:"local", project, repositoryId, roleStatus,
  });
  const fleet = {...rows()[4], id:"policy", key:"session:policy", archiveId:"policy"};
  const a = serviceRow("alpha","one","/work/manual","Unconfigured");
  const b = serviceRow("beta","two","/other/manual","Ready");

  // No project, no ordinary chat, no separate checkout discovery.
  await api.discovery(owner, []);
  await api.seed([fleet]);
  await reload();
  await action("Scheduler").waitFor();
  const home = await selected.getAttribute("data-tab");
  assert.ok(home);

  async function choose(name:string) {
    await project.click();
    await view.locator('[data-menu="projects"] .fp-row').filter({hasText:name}).click();
    await project.filter({hasText:name}).waitFor();
  }
  async function open(role:string) {
    await action(role).click();
    const service = role.toLowerCase();
    await view.locator(`.dt-head svg[data-service="${service}"]`).waitFor();
    await selected.locator(`svg[data-service="${service}"]`).waitFor();
    const id = await selected.getAttribute("data-tab");
    assert.ok(id && id !== home);
    return id;
  }
  async function exchange(role:string, recipient:string, question:string, answer:string) {
    const id = await open(role);
    assert.equal(await box.inputValue(),"");
    await box.fill(question);
    const sent = page.waitForResponse("**/vada.v1.Inbox/Send");
    await box.press("Enter");
    const response = await sent;
    assert.ok(response.ok());
    const {message} = response.request().postDataJSON();
    assert.ok(message.id);
    assert.deepEqual(message.say,{id:recipient,text:question,promptId:message.id});
    const time = Math.floor(Date.now()/1000);
    await api.items(recipient,[
      {kind:"prompt",time,text:question,prompt_id:message.id},
      {kind:"reply",time,text:answer},
    ]);
    await reply(answer).waitFor();
    await tab(home!).click();
    assert.equal(await open(role),id);
    await reply(answer).waitFor();
    await tab(home!).click();
    return id;
  }
  const scheduler = await exchange("Scheduler",fleet.id,"Any free hosts?","Dock is free.");
  await api.seed([fleet,a]);
  await reload();
  await choose("manual");
  const alpha = await exchange("Shipper",a.id,"Can I release?","No configuration yet.");

  const mapping = [a,b].map(row => ({dir:row.project,repositoryId:row.repositoryId!}));
  const namesake = {...rows()[0],label:"Shipper",host:"local",project:a.project,repositoryId:a.repositoryId};
  await api.discovery(owner,mapping);
  await api.seed([fleet,a,b,namesake]);
  await reload();
  await choose(a.project);
  assert.equal(await open("Shipper"),alpha);
  await reply("No configuration yet.").waitFor();
  await view.locator(".dt-role-status").filter({hasText:"Unconfigured"}).waitFor();
  await tab(home).click();
  assert.equal(await open("Scheduler"),scheduler);
  await reply("Dock is free.").waitFor();
  await tab(home).click();
  await choose(b.project);
  const beta = await exchange("Shipper",b.id,"Release state?","Second manual ready.");
  assert.notEqual(beta,alpha);
  assert.equal(await open("Scheduler"),scheduler);
  await reply("Dock is free.").waitFor();
  await tab(home).click();

  // A namesake is not a binding. Neither the other project nor the first
  // matching service may be used to resolve a missing or duplicate role.
  for (const [extra,reason] of [
    [[],/missing|no shipper|not (?:available|listed|found)|unavailable/i],
    [[a,serviceRow("extra","one",a.project,"Idle")],/multiple|more than one|ambiguous/i],
  ] as const) {
    await api.seed([fleet,b,namesake,...extra]);
    await reload();
    await choose(a.project);
    const shipper = action("Shipper");
    if (await shipper.isEnabled()) await shipper.click();
    await view.getByText(reason).filter({hasText:/shipper/i}).first().waitFor();
    assert.equal(await selected.getAttribute("data-tab"),home);
  }

  await api.seed([fleet,a,b,namesake]);
  await reload();
  await choose(a.project);
  assert.equal(await open("Shipper"),alpha);
  const draft = "Only for the first manual";
  await box.fill(draft);
  await tab(home).click();
  await project.waitFor();
  await api.discovery(owner,[{dir:a.project,repositoryId:"two"},mapping[1]]);
  await api.seed([fleet,{...a,project:"/retired/legacy"},b]);
  // No reload or selection change between remapping and this gesture.
  await action("Shipper").click();
  await view.locator(".dt-field-note").filter({hasText:/checkout changed/i}).waitFor();
  assert.equal(await selected.getAttribute("data-tab"),home);
  await reload();
  await tab(alpha).click();
  await reply("No configuration yet.").waitFor();
  assert.equal(await box.inputValue(),draft);
  await tab(home).click();
  await choose("manual");
  const checkout = view.getByLabel("Active checkout",{exact:true});
  const option = checkout.locator("option").filter({hasText:a.project});
  await checkout.selectOption({label:await option.textContent() ?? ""});
  assert.ok((await checkout.locator("option:checked").innerText()).includes(a.project));
  assert.equal(await open("Shipper"),beta);
  await reply("Second manual ready.").waitFor();
  assert.equal(await box.inputValue(),"");
  assert.equal((await api.calls("Inbox.Delivery")).length,baseline+3);
}

async function run() {
  const local = await service(() => {});
  const {origin} = local.api;
  try {
    await local.api.seed(rows());
    const app = await _electron.launch({
      executablePath:process.env.ELECTRON, args:["--ozone-platform=x11",join(process.env.HOME!,"app/main.js")],
      env:{...process.env, VADA_URL:origin, VADA_PROFILE:"role-journey"},
    });
    try {
      const page = await app.firstWindow();
      const view = page.locator(".dt-view:not([hidden])");
      async function returnToList() {
        await page.locator("[data-home] [role=tab]").click();
        await conversations(view);
      }
      const scheduler = view.locator(".service-row[data-service=scheduler]");
      // Exercise the synthetic launch's Field with the same fleet as the Inbox.
      await view.locator(".fp-project").filter({hasText:/atlas|books|catalog/}).waitFor();
      await view.getByRole("button",{name:"Shipper",exact:true}).waitFor();
      await view.getByRole("button",{name:"Scheduler",exact:true}).click();
      await view.locator(".dt-head svg[data-service=scheduler]").waitFor();
      await returnToList();
      await scheduler.waitFor();
      assert.equal(await view.locator(".inbox-rows > :first-child").getAttribute("data-key"),"session:fleet");
      const first = view.locator('.dir-kids > :first-child[data-service="shipper"]');
      assert.deepEqual(await first.locator(".service-status").allTextContents(),
        ["Scheduling · Held", "Idle · No release queued", "Unconfigured"]);
      await shot(page,"inbox",1170);
      await shot(page,"narrow",360);
      await view.locator("button.proj").first().click();
      const project = view.locator("section.read.project");
      await project.locator(".service-status").filter({hasText:"Held"}).waitFor();
      await shot(page,"project",360);
      await project.locator(".service-row").click();
      await view.locator(".dt-head svg[data-service=shipper]").waitFor();
      await returnToList();
      await scheduler.waitFor();
      await shot(page,"compact",320);
      await page.setViewportSize({width:1170,height:785});
      const previous = new Map<string,string>();
      for (const turn of demo) {
        const key = await page.evaluate(id => CSS.escape("session:" + id), turn.id);
        const row = view.locator(`.service-row[data-key=${key}][data-service=${turn.role}]`);
        await row.click();
        await view.locator(`.dt-head svg[data-service=${turn.role}]`).waitFor();
        await page.locator(`[role=tab][aria-selected=true] svg[data-service=${turn.role}]`).waitFor();
        const box = view.locator(".dock-input textarea");
        await box.fill(turn.text);
        const sent = page.waitForResponse("**/vada.v1.Inbox/Send");
        await box.press("Enter");
        const response = await sent;
        assert.ok(response.ok());
        const {message} = response.request().postDataJSON();
        assert.ok(message.id);
        const observed = previous.get(turn.id);
        assert.deepEqual(message.say, {id:turn.id, text:turn.text, promptId:message.id,
          ...(observed && {observedPromptId:observed})});
        previous.set(turn.id,message.id);
        const time = Math.floor(Date.now()/1000);
        await local.api.items(turn.id, [
          {kind:"prompt", time, text:turn.text, prompt_id:message.id},
          {kind:"reply", time, text:turn.reply},
        ]);
        await local.api.seed(rows("Reserved",turn.role === "shipper" ? turn.status : "Held"));
        await view.locator(".reader").getByText(turn.reply, {exact:false}).first().waitFor();
        await returnToList();
        await row.filter({hasText:turn.status}).waitFor();
        console.log("Verified send, reply and status",turn.role,turn.id,message.id);
      }
      await shot(page,"updated",1170);
      await scheduler.click();
      await shot(page,"scheduler",1170);
      await shot(page,"scheduler-compact",320);
      // Expiry changes a connected host without a new reply.
      await local.api.seed(rows("Available","In review"));
      await returnToList();
      await scheduler.locator(".service-host").first().filter({hasText:"Available"}).waitFor();
      await view.locator('[data-key="session:release"]').click();
      await shot(page,"shipper",360);
      await page.setViewportSize({width:1170,height:785});
      await draftAcrossReply(page, view, local.api, "release", previous.get("release"));
      await restoreDraft(page, view, local.api);
      const menu = async (name:string) => {
        await page.getByRole("button",{name:"Window menu"}).click();
        await page.getByRole("button",{name,exact:true}).click();
      };
      await menu("Split conversation");
      const right = view.locator(".dt-pane").nth(1);
      await right.locator(".dt-head svg[data-service=shipper]").waitFor();
      await menu("Show Inbox sidebar");
      await right.locator('[data-key="session:idle"]').click();
      await right.locator(".dt-role-status").filter({hasText:"Idle"}).waitFor();
      await shot(page,"split",1170);
      await draftAcrossReply(page, right, local.api, "idle");
      await page.getByRole("button",{name:"Go back"}).click();
      await right.locator(".dt-role-status").filter({hasText:"In review"}).waitFor();
      assert.equal(await view.locator(".dt-head svg[data-service=shipper]").count(),2);
      assert.equal((await local.api.calls("Inbox.Delivery")).length,demo.length + 3);
      await backscroll(page, view.locator(".dt-pane"), local.api);
      await returnToList();
      await mappedProject(page, view, local.api);
    } finally { await app.close(); }
  } finally { await local.close(); }
}
if (process.argv[2] === "synthetic") run().catch(error => { console.error(error); process.exitCode = 1; });
