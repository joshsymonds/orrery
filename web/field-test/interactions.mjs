import assert from "node:assert/strict";

// Measure the displayed grid before input. Show on Field recenters it, so
// compare the rendered point relative to the new origin after navigation.
export async function chooseSquare(page, mobile, x, y) {
  const origin = await page.locator(".fp-world").boundingBox();
  const snap = offset => Math.round(offset / 30) * 30 || 0;
  const expected = [snap(x-origin.x),snap(y-origin.y)];
  if (mobile) await page.touchscreen.tap(x,y); else await page.mouse.click(x,y);
  return expected;
}

export async function checkSquare(marker, expected, log) {
  const actual = await marker.evaluate(node => {
    const point = node.closest(".fp-point").getBoundingClientRect();
    const world = node.closest(".fp-world").getBoundingClientRect();
    return [point.x-world.x,point.y-world.y];
  });
  assert.deepEqual(actual,expected);
  log.push({placement:{expected,actual}});
}

// Continue from the last reference state. Input is dispatched in the
// focused element, including shortcuts Chromium may reserve for its own UI.
export async function interactions({page, go, width, height, log, rows, question, transcripts}) {
  const steps = [];
  const selected = page.locator(".fw-thread:visible");
  const message = selected.locator("textarea");
  const field = page.locator(".ft-field");
  const plus = page.locator(".ft-new");
  const prompt = page.locator('.field-starter [aria-label="Prompt"]');
  const start = page.locator(".field-starter button.primary");
  const sessions = log.filter(e => e.start).map(e => e.start.id);
  const cycle = async options => {
    const handled = await page.evaluate(init => !document.activeElement.dispatchEvent(new KeyboardEvent(
      "keydown",{bubbles:true,cancelable:true,...init})),options);
    assert.ok(handled,JSON.stringify(options));
  };
  const forward = () => cycle({ctrlKey:true,key:"Tab"});
  const back = () => cycle({ctrlKey:true,shiftKey:true,key:"Tab"});
  const tab = label => page.locator(".ft-open").filter({has:page.getByText(label,{exact:true})});
  const active = async id => {
    await page.locator('.fw-thread:not([hidden])[data-session="'+id+'"]').waitFor();
    assert.equal(await selected.getAttribute("data-session"),id);
  };
  await go(".fw-back button");
  await page.locator(".field-entry").waitFor();
  if (width >= 760) assert.equal(await page.locator(".app .reply:not([hidden]) textarea").first().inputValue(),"Inbox draft");
  await go(".field-entry");
  await go(plus);
  await prompt.fill("Retain me across projects");
  assert.equal(await page.locator('.field-starter [aria-label="Folder"]').inputValue(),"/work/Common Frame");
  await prompt.evaluate(el => el.setSelectionRange(3,8));
  await back();
  await active(sessions[1]);
  await cycle({key:"[",metaKey:true,shiftKey:true});
  await active(sessions[0]);
  assert.equal(await message.inputValue(),"Unsent follow-up");
  await message.evaluate(el => {el.focus(); el.setSelectionRange(2,5);});
  await cycle({key:"]",metaKey:true,shiftKey:true});
  await active(sessions[1]);
  await back();
  await active(sessions[0]);
  await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "Message");
  assert.deepEqual(await message.evaluate(el => [el.selectionStart,el.selectionEnd]),[2,5]);
  await forward();
  await forward();
  assert.equal(await prompt.inputValue(),"Retain me across projects");
  await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "Prompt");
  assert.deepEqual(await prompt.evaluate(el => [el.selectionStart,el.selectionEnd]),[3,8]);
  await forward();
  await page.locator(".fp-empty").waitFor();
  steps.push("cross-project checkout, all four shortcut directions, focus, selection and draft");
  await go(tab(question));
  await message.evaluate(el => el.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",isComposing:true,bubbles:true})));
  await active(sessions[0]);
  await page.keyboard.press("Escape");
  await page.locator(".fp-board").waitFor();
  const nodes = page.locator(".fp-node");
  await nodes.nth(3).waitFor({state:"attached"});
  assert.equal(await nodes.count(),4);
  await go(".fp-chats");
  await go(page.locator(".fp-row").filter({hasText:question}));
  assert.equal(await tab(question).count(),1);
  await go(".fw-thread:visible .fw-place");
  const view = await page.locator(".fp-viewport").boundingBox();
  const xy = [view.x+view.width*.57,view.y+view.height*.34];
  const square = await chooseSquare(page,width < 760,...xy);
  await selected.locator(".fw-place").filter({hasText:"Show on Field"}).waitFor();
  assert.equal(await message.inputValue(),"Unsent follow-up");
  await go(".fw-thread:visible .fw-place");
  const marker = page.locator(".fp-node[data-highlight=true]");
  await marker.waitFor();
  assert.ok((await marker.innerText()).includes(question));
  await checkSquare(marker,square,log);
  await go(marker);
  await active(sessions[0]);
  await page.reload();
  await active(sessions[0]);
  assert.equal(await message.inputValue(),"Unsent follow-up");
  await selected.locator(".fw-place").filter({hasText:"Show on Field"}).waitFor();
  steps.push("Escape yields to IME, placement from Chats, marker reuse and reload");
  if (width < 760) {
    await message.focus();
    const reduced = Math.max(320,height-350);
    await page.setViewportSize({width,height:reduced});
    await page.waitForFunction(() => document.querySelector(".ft-bar").getBoundingClientRect().bottom <= innerHeight+1);
    for (const item of [field,plus,message,selected.locator("button.go")]) {
      const box = await item.boundingBox();
      assert.ok(box && box.y >= 0 && box.y+box.height <= reduced+1 && box.x >= 0 && box.x+box.width <= width+1, JSON.stringify(box));
    }
    await page.setViewportSize({width,height});
    steps.push("touch and keyboard-sized viewport, persistent Field and plus");
  }
  await go(".ft-tab[data-selected=true] .ft-remove");
  await go(field);
  await go(page.locator(".fp-node").filter({hasText:question}));
  await active(sessions[0]);
  assert.equal(await message.inputValue(),"Unsent follow-up");
  assert.equal(await tab(question).count(),1);
  await go(plus);
  await prompt.fill("No send on close");
  await go(page.getByRole("button",{name:"Pick a square"}));
  await go(page.getByRole("button",{name:"Cancel",exact:true}));
  assert.equal(await prompt.inputValue(),"No send on close");
  await page.keyboard.press("Escape");
  await go(".fp-chats");
  await go(page.locator(".fp-row").filter({hasText:"No send on close"}));
  assert.equal(await prompt.inputValue(),"No send on close");
  assert.equal(log.filter(e => e.start).length,2);
  assert.equal(await start.isEnabled(),true);
  await go(start);
  await page.locator('.field-starter [role="alert"]').waitFor();
  assert.equal(await prompt.inputValue(),"No send on close");
  assert.equal(log.filter(e => e.start).length,3);
  await prompt.fill("Correction");
  assert.ok(await start.isEnabled());
  await go(field);
  await nodes.nth(4).waitFor({state:"attached"});
  assert.equal(await nodes.count(),5);
  steps.push("close and reopen, pick cancellation, starter recovery, definitive refusal without marker");
  // Extend only the unopened third conversation after reference capture.
  transcripts.get("director-2").answer = Array.from({length:80},(_,i) => "Observation "+i+". Repeat the packing measurement.").join("\n\n");
  await go(".fp-chats");
  await go(page.locator(".fp-row").filter({hasText:"Starpack"}));
  await active("director-2");
  const reader = selected.locator(".reader");
  await page.waitForFunction(() => document.querySelector(".fw-thread:not([hidden]) .reader")?.scrollTop > 500);
  await reader.evaluate(el => new Promise(resolve => {
    el.addEventListener("scroll",() => resolve(),{once:true});
    el.scrollTop = 241;
  }));
  const checkBackscroll = async () => {
    await active("director-2");
    await selected.getByText("Observation 0.",{exact:false}).first().waitFor();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    const y = await reader.evaluate(el => el.scrollTop);
    assert.ok(Math.abs(y-241) <= 1,"restored scrollTop "+y);
    const jump = selected.locator(".jump-latest");
    await jump.waitFor();
    assert.ok(await jump.evaluate(button => {
      const rect = button.getBoundingClientRect();
      return rect.bottom <= button.closest(".read").querySelector(".send").getBoundingClientRect().top &&
        button.contains(document.elementFromPoint(rect.x+rect.width/2, rect.y+rect.height/2));
    }),"Jump is reachable above the composer and clear of tabs");
  };
  await back();
  await forward();
  await checkBackscroll();
  await page.reload();
  await checkBackscroll();
  steps.push("long transcript retains its older reading position across cycling and reload");
  await go(tab("Starling"));
  await active("director-0");
  // Wait for the authorized watch to arrive before measuring the next navigation.
  await selected.getByText(transcripts.get("director-0").answer,{exact:true}).waitFor();
  rows.find(row => row.id === "director-0").directorDesignIds = [];
  const watchCount = log.length;
  await page.reload();
  await page.getByText("Conversation unavailable",{exact:false}).first().waitFor();
  assert.equal(await selected.count(),0);
  assert.equal(await page.locator(".fw-thread textarea:visible").count(),0);
  assert.ok(!log.slice(watchCount).some(e => e.watch));
  steps.push("Inbox draft and opt-in return, removed binding has no watch or composer");
  return steps;
}
