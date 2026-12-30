#!/usr/bin/env node
// Browser half of scripts/field-proof/run. Use the actual built page, its
// own device registration and public RPCs. No session or tab state injection.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const browser = await chromium.launch({executablePath:execFileSync("which",["chromium"],{encoding:"utf8"}).trim(),
  args:["--disable-background-networking","--no-proxy-server"]});
const phone = process.argv.includes("--phone");
const page = await browser.newPage({serviceWorkers:"block",...(phone ?
  {viewport:{width:390,height:844},hasTouch:true,isMobile:true,colorScheme:"dark"} :
  {viewport:{width:1400,height:880}})});
const go = locator => phone ? locator.tap() : locator.click();
page.setDefaultTimeout(15000);
const errors = [];
page.on("pageerror",e => { errors.push(e.message); console.error(e.message); });
const current = page.locator(".fw-thread:visible");
const composer = current.locator("textarea");
const field = page.locator(".ft-field");
const plus = page.locator(".ft-new");
const prompt = page.locator('.field-starter [aria-label="Prompt"]');
const watches = [];
const started = [];
let release;
const acceptance = Promise.withResolvers();
let fixture;
function body(request) {
  const bytes = request.postDataBuffer();
  return JSON.parse(bytes.subarray(request.headers()["content-type"].includes("connect+json") ? 5 : 0).toString());
}
async function open(step) {
  fixture = step;
  const {base,login} = step;
  assert.match(base,/^http:\/\/127(\.\d+){3}:\d+$/);
  const held = new Promise(resolve => {release = resolve;});
  await page.route("**/*",async route => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.origin !== base) return route.abort();
    if (req.method() === "GET") {
      const file = url.pathname === "/" ? "index.html" : url.pathname.slice(1);
      if (!/^[\w.-]+\.(html|js|css|ttf)$/.test(file)) return route.abort();
      return route.fulfill({path:fileURLToPath(new URL("../build/page/"+file,import.meta.url))});
    }
    if (!url.pathname.startsWith("/vada.v1.")) return route.abort();
    const headers = {...req.headers(),"Tailscale-User-Login":login};
    if (url.pathname.endsWith("Sessions/WatchConversation")) watches.push(body(req).id);
    if (url.pathname.endsWith("Control/Start")) {
      started.push(body(req));
      const response = await route.fetch({headers});
      if (!response.ok()) return route.fulfill({response});
      acceptance.resolve((await response.json()).id);
      await held;
      return route.abort("failed");
    }
    if (url.pathname.endsWith("Sessions/ListHeadless") && started.length && !released) await held;
    await route.continue({headers});
  });
  await page.goto(base);
  await page.locator(".inbox .row").first().waitFor();
  await go(page.locator(".field-entry"));
  await page.locator(".fp-board").waitFor();
  return {};
}
let released = false;
async function reply(step) {
  if (step.stage === "reply") {
    if (step.moved) {
      watches.length = 0;
      await page.reload();
    } else {
      watches.length = 0;
      await go(page.getByText("Director · list",{exact:true}));
    }
    await current.getByText("Agree to represent list as an empty array.",{exact:true}).first().waitFor();
    assert.ok(watches.includes(step.session));
    assert.equal(step.session,fixture.bindings.list);
    assert.notEqual(step.session,fixture.bindings.lists);
  }
  assert.equal(await current.getAttribute("data-session"),step.session);
  await composer.fill(step.text);
  const send = current.locator("button.go");
  const obstruction = await send.evaluate(button => {
    const rect = button.getBoundingClientRect();
    const hit = document.elementFromPoint(rect.x+rect.width/2,rect.y+rect.height/2);
    return button.contains(hit) ? "" : hit?.outerHTML ?? "outside viewport";
  });
  assert.equal(obstruction,"");
  const [result] = await Promise.all([
    page.waitForResponse(r => r.url().endsWith("Inbox/Send")),
    go(send),
  ]);
  const {say} = body(result.request()).message;
  assert.ok(result.ok(),await result.text());
  assert.equal(say.text,step.text);
  assert.equal(say.id,step.session);
  return {session:say.id,watch:watches.find(id => id === step.session),promptId:say.promptId};
}
async function start(step) {
  await go(field);
  const checkout = page.locator(".fw-back select");
  if (await checkout.count()) await checkout.selectOption({label:step.host+" · "+step.dir});
  await go(plus);
  const setup = page.locator(".field-starter");
  assert.equal(await setup.locator('[aria-label="Host"]').inputValue(),step.host);
  assert.equal(await setup.locator('[aria-label="Folder"]').inputValue(),step.dir);
  await prompt.fill(step.prompt);
  if (step.model) {
    await setup.locator('[aria-label="Model"]').selectOption("other");
    await setup.locator('[aria-label="Native model ID"]').fill(step.model);
    await setup.getByText("Choose a harness to use a native model ID.").waitFor();
    assert.ok(await setup.locator("button.primary").isDisabled());
  }
  await setup.locator('[aria-label="Harness"]').selectOption(step.harness);
  await go(setup.locator("button.primary"));
  // Leave A only once the server accepted it, with its receipt still held.
  const timeout = setTimeout(() => acceptance.reject(new Error("Start acceptance timed out")),15000);
  const accepted = await acceptance.promise.finally(() => clearTimeout(timeout));
  assert.ok(accepted);
  assert.equal(accepted,started[0].id);
  const originalEdit = "Unsent change to A";
  await prompt.fill(originalEdit);
  await go(plus);
  const edit = "Unsent after the first start";
  await prompt.fill(edit);
  await page.reload();
  await page.waitForFunction(edit => document.querySelector('.field-starter [aria-label="Prompt"]')?.value === edit, edit);
  released = true;
  release();
  await page.locator(".ft-open").filter({hasText:step.prompt}).waitFor();
  assert.equal(await prompt.inputValue(),edit);
  const drafts = page.locator(".ft-open").filter({hasText:"New conversation"});
  assert.equal(await drafts.count(),2);
  await go(drafts.first());
  assert.equal(await prompt.inputValue(),originalEdit);
  const [req] = started;
  assert.equal(started.length,1);
  assert.deepEqual([req.id,req.host,req.dir,req.harness,req.prompt],[accepted,step.host,step.dir,step.harness,step.prompt]);
  assert.ok(req.expectedRepositoryId);
  assert.equal(req.model ?? "",step.model ?? "");
  assert.equal(req.exactModel ?? false,!!step.model);
  await go(page.locator(".ft-open").filter({hasText:step.prompt}));
  await composer.waitFor();
  const recovered = await current.getAttribute("data-session");
  assert.equal(recovered,accepted);
  return {accepted,replayed:recovered};
}
async function interrupt(step) {
  await current.locator(".tray").waitFor();
  const count = started.length;
  await composer.focus();
  await page.keyboard.press("Escape");
  await page.locator(".fp-board").waitFor();
  await go(page.locator(".ft-open").filter({hasText:started[0].prompt}));
  await current.locator(".tray").waitFor();
  assert.equal(started.length,count);
  const interrupt = page.waitForResponse(r => r.url().endsWith("Control/Interrupt"));
  await go(current.getByRole("button",{name:/^Interrupt/}));
  const answer = await interrupt;
  return {session:body(answer.request()).id,texts:(await answer.json()).texts};
}
try {
  for await (const line of createInterface({input:process.stdin})) {
    const step = JSON.parse(line);
    const result = await ({open,reply,start,queue:reply,interrupt,close:async () => ({})})[step.stage](step);
    assert.deepEqual(errors,[]);
    console.log(JSON.stringify(result));
    if (step.stage === "close") break;
  }
} catch (error) {
  console.error((await page.locator("body").innerText()).slice(-1200),{watches,started});
  throw error;
} finally {
  release?.();
  await browser.close();
}
