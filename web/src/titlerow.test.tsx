import assert from "node:assert/strict";
import { test } from "node:test";

import { type JSX, render } from "preact";

import { installTestDom, removeTestDom } from "./testdom";
import { type Crumb, TitleRow } from "./titlerow";

// withRow renders the element into a fresh test DOM, runs the check on its container, and removes the DOM.
async function withRow(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

function textOf(root: ParentNode, selector: string): string | null {
  return root.querySelector(selector)?.textContent ?? null;
}

function countOf(root: ParentNode, selector: string): number {
  return root.querySelectorAll(selector).length;
}

test("‹ is a button labelled back that calls onBack once, and calls no crumb", async () => {
  let backs = 0;
  let goes = 0;
  const crumbs: Crumb[] = [{ label: "orrery", onGo: () => (goes += 1) }, { label: "Rota export" }];
  await withRow(
    <TitleRow
      crumbs={crumbs}
      onBack={() => {
        backs += 1;
      }}
    />,
    (container) => {
      const back = container.querySelector(".back");
      assert.equal(textOf(container, ".back"), "‹");
      assert.equal(back?.getAttribute("type") ?? null, "button");
      assert.equal(back?.getAttribute("aria-label") ?? null, "back");
      container.querySelector<HTMLButtonElement>(".back")?.click();
      assert.equal(backs, 1);
      assert.equal(goes, 0);
    },
  );
});

test("each crumb but the last calls its own onGo, and the last crumb calls nothing", async () => {
  const went: string[] = [];
  let backs = 0;
  const crumbs: Crumb[] = [
    { label: "orrery", onGo: () => went.push("orrery") },
    { label: "Rota export", onGo: () => went.push("Rota export") },
    { label: "Usage", onGo: () => went.push("Usage") },
  ];
  await withRow(
    <TitleRow
      crumbs={crumbs}
      onBack={() => {
        backs += 1;
      }}
    />,
    (container) => {
      const buttons = container.querySelectorAll<HTMLButtonElement>(".crumbs button.crumb");
      assert.equal(buttons.length, 2);
      buttons[0]?.click();
      assert.deepEqual(went, ["orrery"]);
      buttons[1]?.click();
      assert.deepEqual(went, ["orrery", "Rota export"]);
      assert.equal(backs, 0);
    },
  );
});

test("the last crumb is the page: a span marked aria-current page, not a button", async () => {
  const crumbs: Crumb[] = [{ label: "orrery", onGo: () => {} }, { label: "Usage" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(textOf(container, ".crumbs .here"), "Usage");
    assert.equal(container.querySelector(".crumbs .here")?.tagName ?? null, "SPAN");
    assert.equal(container.querySelector(".crumbs .here")?.getAttribute("aria-current") ?? null, "page");
    assert.equal(countOf(container, ".crumbs button.crumb"), 1);
  });
});

test("a crumb with no handler is a plain label, and a crumb with one is a button", async () => {
  const crumbs: Crumb[] = [{ label: "first › builder" }, { label: "Rota export", onGo: () => {} }, { label: "s1" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(textOf(container, ".crumbs span.crumb:not(.here)"), "first › builder");
    assert.equal(countOf(container, ".crumbs button.crumb"), 1);
    assert.equal(textOf(container, ".crumbs button.crumb"), "Rota export");
  });
});

test("the crumbs read as one line, a › between each", async () => {
  const crumbs: Crumb[] = [
    { label: "orrery", onGo: () => {} },
    { label: "Rota export", onGo: () => {} },
    { label: "Usage" },
  ];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(textOf(container, ".crumbs")?.replace(/\s+/g, " ").trim(), "orrery › Rota export › Usage");
    assert.equal(countOf(container, ".crumbs .sep"), 2);
    assert.equal(textOf(container, ".crumbs .sep"), "›");
  });
});

test("the row draws no Orrery mark and no count: the crumbs open on the first crumb", async () => {
  const crumbs: Crumb[] = [{ label: "tidepool", place: true }, { label: "Tide table cache warm-up" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(countOf(container, ".mark-crumb, .mark, .needs, svg"), 0);
    assert.equal(container.querySelector(".crumbs")?.firstElementChild?.textContent ?? null, "tidepool");
  });
});

test("the page crumb carries its whole text as its title, so a title cut short reads whole on hover", async () => {
  const title = "Merging main into a story-out client branch, resolving four conflicts in the dock";
  await withRow(<TitleRow crumbs={[{ label: "commonframe", place: true }, { label: title }]} onBack={() => {}} />, (container) => {
    assert.equal(container.querySelector(".crumbs .here")?.getAttribute("title") ?? null, title);
  });
});

test("the state shows when it is given, with its glyph before it when one is", async () => {
  const crumbs: Crumb[] = [{ label: "orrery", onGo: () => {} }, { label: "Usage" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} state="running" glyph="working" />, (container) => {
    assert.equal(textOf(container, ".state"), "running");
    assert.equal(container.querySelector(".state")?.previousElementSibling?.getAttribute("data-state") ?? null, "working");
  });
});

test("the state shows nothing when it is empty or not given", async () => {
  const crumbs: Crumb[] = [{ label: "orrery", onGo: () => {} }, { label: "Usage" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} state="" />, (container) => {
    assert.equal(container.querySelector(".state") !== null, false);
  });
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(container.querySelector(".state") !== null, false);
  });
});

test("children show inside .acts", async () => {
  const crumbs: Crumb[] = [{ label: "orrery", onGo: () => {} }, { label: "Usage" }];
  await withRow(
    <TitleRow crumbs={crumbs} onBack={() => {}}>
      <button type="button" class="pause">
        Pause
      </button>
      <button type="button" class="stop">
        Stop
      </button>
    </TitleRow>,
    (container) => {
      assert.equal(container.querySelector(".title-row .acts") !== null, true);
      assert.equal(textOf(container, ".acts .pause"), "Pause");
      assert.equal(textOf(container, ".acts .stop"), "Stop");
      assert.equal(countOf(container, ".acts button"), 2);
    },
  );
});

test("the row holds its parts in order on its first line, under a header, and the strip on a line of its own", async () => {
  const crumbs: Crumb[] = [{ label: "orrery", onGo: () => {} }, { label: "Usage" }];
  await withRow(
    <TitleRow crumbs={crumbs} onBack={() => {}} state="running" strip={<div class="pane-strip" />}>
      <button type="button">Pause</button>
    </TitleRow>,
    (container) => {
      const header = container.querySelector(".title-row");
      assert.equal(header?.tagName ?? null, "HEADER");
      assert.deepEqual(
        [...(header?.children ?? [])].map((child) => child.className),
        ["line1", "pane-strip"],
      );
      assert.deepEqual(
        [...(header?.querySelector(".line1")?.children ?? [])].map((child) => child.className),
        ["back", "crumbs", "state", "acts"],
      );
    },
  );
});

test("markup in a label or a state shows as text, not as elements", async () => {
  const crumbs: Crumb[] = [{ label: "<b>orrery</b>", onGo: () => {} }, { label: "<i>usage</i>" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} state="<u>running</u>" />, (container) => {
    assert.equal(textOf(container, ".crumb"), "<b>orrery</b>");
    assert.equal(textOf(container, ".here"), "<i>usage</i>");
    assert.equal(textOf(container, ".state"), "<u>running</u>");
    assert.equal(countOf(container, "b, i, u"), 0);
  });
});

test("HeadTitle: a place crumb draws with class crumb place and the inbox's project-name class, and the page crumb does not", async () => {
  const crumbs: Crumb[] = [{ label: "tidepool", place: true }, { label: "Tide table cache warm-up" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(countOf(container, ".crumbs .crumb.place"), 1);
    assert.equal(countOf(container, ".crumbs .crumb.place.project-name"), 1);
    assert.equal(container.querySelector(".crumbs .here")?.classList.contains("project-name") ?? null, false);
    assert.equal(textOf(container, ".crumbs .crumb.place"), "tidepool");
    assert.equal(container.querySelector(".crumbs .here")?.classList.contains("place") ?? null, false);
  });
});

test("HeadTitle: a non-empty note draws one page-note with role alert after the header, as text", async () => {
  const crumbs: Crumb[] = [{ label: "tidepool", place: true }, { label: "Tide table cache warm-up" }];
  const note = "Could not archive this session: <b>the server did not answer</b>. Nothing changed.";
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} note={note} />, (container) => {
    assert.equal(countOf(container, "p.page-note"), 1);
    const drawn = container.querySelector("p.page-note");
    assert.equal(drawn?.getAttribute("role") ?? null, "alert");
    assert.equal(drawn?.textContent ?? null, note);
    assert.equal(countOf(container, "p.page-note b"), 0);
    assert.equal(drawn?.previousElementSibling?.classList.contains("title-row") ?? null, true);
  });
});

test("HeadTitle: no note, or an empty one, draws no page-note", async () => {
  const crumbs: Crumb[] = [{ label: "tidepool", place: true }, { label: "Tide table cache warm-up" }];
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} />, (container) => {
    assert.equal(countOf(container, "p.page-note"), 0);
  });
  await withRow(<TitleRow crumbs={crumbs} onBack={() => {}} note="" />, (container) => {
    assert.equal(countOf(container, "p.page-note"), 0);
  });
});
