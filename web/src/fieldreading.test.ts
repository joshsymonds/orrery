import assert from "node:assert/strict";
import { test } from "node:test";
import { fieldReading } from "./fieldreading";
import { installTestDom, removeTestDom } from "./testdom";

function open(desktop = false) {
  return fieldReading("profile", "session", "copy", true, desktop);
}

test("Field keeps browser drafts in the tab and desktop drafts on the device", t => {
  const win = installTestDom();
  t.after(() => removeTestDom(win));
  open().onDraft("browser", "reply");
  open(true).onDraft("desktop");
  assert.equal(open().pane.draft, "browser");
  assert.equal(open().pane.draftPromptId, "reply");
  assert.equal(open(true).pane.draft, "desktop");
  assert.ok(window.sessionStorage.length);
  assert.ok(window.localStorage.length);
});

function trackStorage() {
  const storage = window.sessionStorage;
  const writes: string[] = [];
  let quota = false;
  const journal = {
    getItem: (key: string) => storage.getItem(key),
    setItem(key: string, value: string) {
      if (quota) throw new Error("quota");
      writes.push(value);
      storage.setItem(key, value);
    },
  };
  Object.defineProperty(window, "sessionStorage", { value: journal });
  return { writes, fill: () => { quota = true; } };
}

test("Field never rolls back to a stale draft when storage fills", t => {
  const win = installTestDom();
  t.after(() => removeTestDom(win));
  const storage = trackStorage();
  const reading = open();
  reading.onDraft("old");
  storage.fill();
  reading.onDraft("latest");
  reading.onReading({ entry: "a", offset: 4 });
  assert.equal(open().pane.draft, "latest");
  assert.equal(open().saved, false);
});

test("scrolling never serializes the long Field draft again", t => {
  const win = installTestDom();
  t.after(() => removeTestDom(win));
  const storage = trackStorage();
  const reading = open();
  reading.onDraft("x".repeat(100000));
  storage.writes.length = 0;
  for (let offset = 0; offset < 100; offset++) reading.onReading({ entry: "a", offset });
  assert.deepEqual(open().pane.anchor, { entry: "a", offset: 99 });
  window.dispatchEvent(new Event("pagehide"));
  assert.deepEqual(storage.writes.map(value => JSON.parse(value)), [{ entry: "a", offset: 99 }]);
});

test("desktop transfer leaves another window's later draft intact when the old receipt arrives", t => {
  const win = installTestDom();
  t.after(() => removeTestDom(win));
  const original = open(true);
  original.onDraft("same");
  original.onDelivery({phase:"sending",promptId:"old"});
  window.localStorage.setItem(original.pane.id,JSON.stringify({draft:"same",pending:"new"}));
  original.onDelivery({phase:"accepted",promptId:"old",receipt:{id:"old",queued:false}},"same");
  assert.equal(open(true).pending,"new");
  assert.equal(open(true).pane.draft,"same");
});
