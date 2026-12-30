// Drive the production bundle against deterministic Connect responses. Keep
// these image fixtures separate from the isolated receiving-peer proof.
import { checkSquare, chooseSquare, interactions } from "./interactions.mjs";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

const [bundle, destination, revision, only] = process.argv.slice(2);
if (!revision) throw Error("usage: node web/field-test/capture.mjs web/build/page output revision [profile]");
const files = resolve(bundle);
const dir = "/work/Observatory";
const host = "halyard";
const repositoryId = "observatory";
const questions = [
  ["Starling","Every frame under 10 ms?","Yes. The slowest of the 120 sample frames took 8.46 ms. That leaves 1.54 ms of headroom."],
  ["Night Watch","Same booking on my phone?","Yes. Both devices show the same telescope booking, including changes to the start time."],
  ["Starpack","How fast can we pack?","The last sample packed the catalog inside the startup budget. We can compare a smaller catalog in this conversation."],
];
const replies = ["Starling is intended for the Render host and Flight simulator.",
  "Observatory has three Director conversations. Starling covers frame time, Night Watch covers bookings and Starpack covers packing speed."];
function fixture() {
  const rows = [];
  const time = String(Math.floor(Date.now()/1000));
  const log = [];
  const transcripts = new Map();
  const add = (id,label,question,answer,directorDesignIds=[]) => {
    const session = {id,label,dir,host,repositoryId,directorDesignIds,state:"done",summary:question,seen:time,changed:time};
    rows.unshift(session);
    transcripts.set(id,{session,question,answer});
  };
  questions.forEach(([name,q,a],index) => add("director-"+index,name,q,a,[name]));
  rows.reverse();
  const server = createServer(async (req,res) => {
    const url = req.url;
    if (req.method === "GET") {
      const file = url === "/" ? "index.html" : url.slice(1);
      const type = {html:"text/html",js:"text/javascript",css:"text/css",ttf:"font/ttf"}[file.split(".").at(-1)];
      if (!type || !/^[\w.-]+$/.test(file)) return res.writeHead(404).end();
      res.setHeader("Content-Type",type);
      return res.end(await readFile(join(files,file)));
    }
    const bytes = [];
    for await (const part of req) bytes.push(part);
    const body = Buffer.concat(bytes);
    const stream = req.headers["content-type"]?.includes("connect+json");
    const input = JSON.parse(body.subarray(stream ? 5 : 0).toString() || "{}");
    const method = url.slice(url.lastIndexOf(".")+1);
    if (stream) {
      res.writeHead(200, {"Content-Type":"application/connect+json"});
      res.flushHeaders();
      if (method === "Sessions/WatchConversation") {
        const turn = transcripts.get(input.id);
        log.push({watch:input.id});
        if (!turn) return res.end();
        const data = Buffer.from(JSON.stringify({transcript:input.id,seq:"2",reset:true,oldest:"1",
          state:{session:turn.session},items:[{kind:"prompt",text:turn.question,time},
            {kind:"reply",text:turn.answer,time}]}));
        const header = Buffer.alloc(5);
        header.writeUInt32BE(data.length,1);
        res.write(Buffer.concat([header,data]));
      }
      return;
    }
    const send = value => { res.setHeader("Content-Type","application/json"); res.end(JSON.stringify(value)); };
    switch(method) {
      case "Sessions/ListHeadless": return send({sessions:rows});
      case "Host/Status": return send({host,ownerScope:"fixture-owner",hosts:[{name:host,reachable:true,
        checkouts:[{dir,repositoryId},{dir:"/work/Common Frame",repositoryId:"frame"}]}]});
      case "Host/ResolveProject": return send({dir:input.dir,repositoryId});
      case "Host/ConversationModels": return send({groups:[{harness:"codex",models:[
        {id:"gpt-6-sol",preset:true},{id:"gpt-6-sol+daybreak",preset:true}]}]});
      case "Control/Start": {
        log.push({start:input});
        if (input.prompt === "No send on close") {
          res.writeHead(400,{"Content-Type":"application/json"});
          return res.end(JSON.stringify({code:"invalid_argument",message:"Choose another directory"}));
        }
        if (!transcripts.has(input.id)) add(input.id,input.prompt,input.prompt,replies[rows.length-3]);
        return send({id:input.id});
      }
      case "Inbox/Send": case "Control/Interrupt": log.push({unexpected:method}); break;
    }
    send({});
  });
  return {server, log, rows, transcripts};
}

const browser = await chromium.launch({executablePath:process.env.CHROMIUM || "/run/current-system/sw/bin/chromium",args:["--disable-gpu"]});
const profiles = [["desktop",1400,880,"light"],["phone",390,844,"dark"],["compact",320,640,"light"]];
try {
  for (const [profile,width,height,colorScheme] of profiles) {
    if (only && profile !== only) continue;
    const mobile = width < 760;
    const path = join(destination,profile);
    await mkdir(path,{recursive:true});
    const {server,log,rows,transcripts} = fixture();
    await new Promise(resolve => server.listen(0,"127.0.0.1",resolve));
    const page = await browser.newPage({viewport:{width,height},colorScheme,deviceScaleFactor:1,locale:"en-US",
      timezoneId:"UTC",reducedMotion:"reduce",isMobile:mobile,hasTouch:mobile});
    page.setDefaultTimeout(6000);
    const issues = [];
    page.on("pageerror",e => { console.error(e.message); issues.push(e.message); });
    const go = async locator => (typeof locator === "string" ? page.locator(locator) : locator)[mobile?"tap":"click"]();
    const capture = async name => {
      await page.mouse.move(0,0);
      await page.evaluate(async () => { await document.fonts.ready; await new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))); });
      const frame = () => page.screenshot({caret:"hide",animations:"disabled"});
      let data = await frame();
      // Chromium's touch highlight can outlive DOM readiness and CSS animations.
      if (mobile) {
        const deadline = Date.now()+6000;
        for (let stable = 1; stable < 4;) {
          const next = await frame();
          stable = next.equals(data) ? stable+1 : 1;
          assert.ok(Date.now() < deadline, name+" did not settle");
          data = next;
        }
      }
      await writeFile(join(path,name+".png"),data);
      assert.equal(data.readUInt32BE(16),width);
      assert.equal(data.readUInt32BE(20),height);
    };
    try {
      await page.goto("http://127.0.0.1:"+server.address().port+"/");
      await page.locator(".inbox .row").first().waitFor();
      assert.equal(await page.locator(".field-workspace").count(),0);
      if (!mobile) await page.locator(".app .reply:not([hidden]) textarea").first().fill("Inbox draft");
      await go(".field-entry");
      const field = () => go(".ft-field");
      const message = page.locator(".fw-thread:visible textarea");
      for (const [name] of questions.slice(0,2)) {
        await go(page.locator(".fp-node").filter({hasText:name}));
        await message.waitFor();
        await field();
      }
      await page.locator(".fp-node").nth(2).waitFor();
      await capture("01-field");
      await go(".ft-new");
      const starter = page.locator(".field-starter");
      const prompt = starter.locator('[aria-label="Prompt"]');
      await prompt.waitFor();
      await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "Prompt");
      await starter.locator('[aria-label="Model"] option[value="gpt-6-sol+daybreak"]').waitFor({state:"attached"});
      await capture("02-ask");
      await starter.locator('[aria-label="Model"]').selectOption("gpt-6-sol+daybreak");
      assert.equal(await starter.locator('[aria-label="Harness"]').inputValue(),"codex");
      const question = "Where will Starling ship?";
      await prompt.fill(question);
      await capture("03-model");
      await go(starter.locator("button.primary"));
      await page.getByText(replies[0],{exact:true}).first().waitFor();
      await capture("04-thread");
      await message.fill("Unsent follow-up");
      await field();
      await go(".fw-back button");
      await page.locator(".field-entry").waitFor();
      if (!mobile) assert.equal(await page.locator(".app .reply:not([hidden]) textarea").first().inputValue(),"Inbox draft");
      await go(".field-entry");
      await page.locator(".fp-board").waitFor();
      const view = await page.locator(".fp-viewport").boundingBox();
      const xy = [view.x+60,view.y+88];
      const square = await chooseSquare(page,mobile,...xy);
      await starter.locator(".start-square").waitFor();
      await capture("05-place");
      const placed = "What is happening?";
      await prompt.fill(placed);
      // Lose the page after acceptance, before any position transaction can
      // start. A fresh document must finish the claim without another Start.
      await page.evaluate(() => {
        const open = indexedDB.open.bind(indexedDB);
        indexedDB.open = (name,...args) => {
          if (name !== "vada.field") return open(name,...args);
          window.blockedPosition = true;
          return {};
        };
      });
      await go(starter.locator("button.primary"));
      await page.getByText(replies[1],{exact:true}).first().waitFor();
      assert.ok(await page.evaluate(() => window.blockedPosition));
      await page.reload();
      await page.locator(".fw-thread:visible .fw-place").filter({hasText:"Show on Field"}).waitFor();
      await go(".fw-thread:visible .fw-place");
      const marker = page.locator(".fp-node[data-highlight=true]");
      await marker.waitFor();
      assert.ok((await marker.innerText()).includes(placed));
      await checkSquare(marker,square,log);
      await capture("06-placed");
      await go(".fp-chats");
      await page.locator(".fp-row").filter({hasText:question}).waitFor();
      await capture("07-chats");
      await go(page.locator(".fp-row").filter({hasText:question}));
      assert.equal(await message.inputValue(),"Unsent follow-up");
      await page.locator(".fw-thread:visible").getByText(replies[0],{exact:true}).waitFor();
      await capture("08-resume");
      await go(page.locator(".ft-open").filter({hasText:"Starling"}).first());
      await page.locator(".fw-thread:visible").getByText(questions[0][2],{exact:true}).waitFor();
      await capture("09-director");
      await field();
      await go(".fp-project");
      await page.locator(".fp-row").filter({hasText:"Common Frame"}).waitFor();
      await capture("10-projects");
      await go(page.locator(".fp-row").filter({hasText:"Common Frame"}));
      await page.locator(".fp-empty").waitFor();
      await capture("11-empty");
      assert.equal(await page.locator(".fp-node").count(),0);
      const starts = log.filter(e => e.start);
      assert.equal(starts.length,2);
      assert.deepEqual([starts[0].start.host,starts[0].start.dir,starts[0].start.harness,starts[0].start.model],
        [host,dir,"codex","gpt-6-sol+daybreak"]);
      assert.equal(starts[0].start.expectedRepositoryId,repositoryId);
      assert.equal(starts[0].start.exactModel,true);
      const steps = await interactions({page,go,width,height,log,rows,question,transcripts});
      steps.push("reload after acceptance before IndexedDB open, original square and exact start count");
      assert.deepEqual(log.filter(e => e.start).map(e => e.start.prompt),[question,placed,"No send on close"]);
      assert.ok(!log.some(e => e.unexpected));
      assert.deepEqual(issues,[]);
      await writeFile(join(path,"trace.json"),JSON.stringify({revision,browser:browser.version(),width,height,colorScheme,steps,log},null,2));
      console.log(profile, "11 screens", browser.version(), revision);
    } catch (error) {
      console.error((await page.locator("body").innerText()).slice(-700),log);
      await page.screenshot({path:join(path,"failure.png")});
      throw error;
    } finally {
      await page.close();
      server.closeAllConnections();
      server.close();
    }
  }
} finally { await browser.close(); }
