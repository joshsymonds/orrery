import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { childState, designStateWords } from "./designrows";
import { type EpicCommands, EpicPage } from "./epicpage";
import type { LoadArtifact } from "./evidence";
import { type Design, DesignSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema, type EpicsGetResponse, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { ProjectPage } from "./projectpage";
import type { Row } from "./rows";
import { installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Project } from "./tree";

// Each test's name carries the words ReleaseVersionWeb: an epic that released reads released and the release tag its step
// named, exactly as stored, and a design's contract whose epic released reads the same on the design's card.

// now is the clock the page measures its times against, in unix seconds.
const now = 10_000;
const conversation = "sess-tide";

// releasedEpic is an orreryd epic that released, with the release tag its release step named ("" when it named none).
function releasedEpic(releaseTag: string): MessageInitShape<typeof EpicSchema> {
  return { id: "e1", slug: "tide-cache", repository: "tide", source: "orreryd", outcome: "released", live: false, releaseTag };
}

// detail makes the epic's response from its epic.
function detail(epic: MessageInitShape<typeof EpicSchema>): EpicsGetResponse {
  return create(EpicsGetResponseSchema, { epic });
}

// noArtifact reads no artifact: no test here opens a log.
const noArtifact: LoadArtifact = async () => {
  throw new Error("no artifact is read in this test");
};

// commands are the page's commands, none of which these tests press.
const commands: EpicCommands = {
  pause: () => {},
  resume: () => {},
  stop: () => {},
  retry: () => {},
  answer: async () => "",
  release: async () => ({ kind: "landed" }),
  close: async () => ({ kind: "landed" }),
  reread: async () => true,
};

// withPage renders the epic page for the detail into a fresh test DOM, runs the check on its container, and removes the DOM.
async function withPage(epic: EpicsGetResponse, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    await act(() => {
      render(
        <EpicPage
          detail={epic}
          history={[]}
          now={now}
          loadArtifact={noArtifact}
          commands={commands}
          numberKeys={false}
          onOpenContract={() => {}}
          onOpenSession={() => {}}
          commandError=""
        />,
        container,
      );
    });
    check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// stateWordOf is the state pill's words in the title row, or null when the row draws none.
function stateWordOf(container: HTMLElement): string | null {
  return container.querySelector(".title-row .state")?.textContent ?? null;
}

// design is a design of two contracts: the first's epic has shipped, and the second's is in the phase given, building by default.
function design(secondPhase = "building"): Design {
  return create(DesignSchema, {
    id: "orrery-0668c87/tide-alerts",
    title: "Tide alerts",
    conversation,
    created: BigInt(now - 70 * 60),
    contracts: [
      { id: "work/change-feed", position: 1n, state: "accepted", epic: "work/change-feed", epicPhase: "released", after: [] },
      {
        id: "work/office-alerts",
        position: 2n,
        state: "accepted",
        epic: "work/office-alerts",
        epicPhase: secondPhase,
        after: ["work/change-feed"],
      },
    ],
  });
}

// tideRow is the conversation that works the design, at rest.
const tideRow: Row = {
  key: "tide",
  id: "%16",
  archiveId: conversation,
  kind: "pane",
  label: "Why a pilot saw yesterday's tide table",
  project: "/srv/tide",
  host: "",
  state: "done",
  summary: "",
  question: "",
  questionHash: "",
  tool: "",
  changed: now - 60,
  seen: now - 60,
  unseen: false,
  archived: false,
  putOff: false,
  archiveKind: "session",
};

// listedEpic is an epic of the design's conversation, as Epics.List lists it, with the fields given.
function listedEpic(slug: string, init: MessageInitShape<typeof EpicSchema>): Epic {
  return create(EpicSchema, { id: `work/${slug}`, repository: "work", slug, path: "/srv/tide", steering: conversation, ...init });
}

// deskProject is the one project of the tree over the design, held under its conversation, and the epics given.
function deskProject(design: Design, epics: Epic[]): Project {
  const projects = buildTree({ rows: [tideRow], epics, details: new Map(), contracts: [], host: "", view: "inbox", designs: [design] });
  assert.equal(projects.length, 1, "the tree draws the one project");
  return projects[0];
}

// drawProject draws the project's page into a fresh test DOM, runs the check on its container, and removes the DOM again.
async function drawProject(project: Project, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    act(() => {
      render(
        <ProjectPage project={project} now={now} narrow={false} onOpen={() => {}} onNewHere={() => {}} onBack={() => {}} />,
        container,
      );
    });
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

test("ReleaseVersionWeb: an epic that released reads released and its release tag as stored in the title row's state", async () => {
  await withPage(detail(releasedEpic("v0.47.0")), (container) => {
    assert.equal(stateWordOf(container), "released v0.47.0");
  });
  await withPage(detail(releasedEpic("")), (container) => {
    assert.equal(stateWordOf(container), "released", "an epic with an empty tag still reads released");
  });
});

test("ReleaseVersionWeb: a design's contract whose epic released reads released and its tag, and the design still counts it released", () => {
  const tide = design();
  const [shipped, building] = tide.contracts;
  assert.deepEqual(childState(tide, shipped, "v0.47.0"), { words: "released v0.47.0", tone: "ok" });
  assert.deepEqual(childState(tide, shipped), { words: "released", tone: "ok" });
  assert.deepEqual(childState(tide, building, "v0.47.0"), { words: "building", tone: "live" });
  assert.equal(designStateWords(tide, undefined, now), "1 released · 1 building");
});

test("ReleaseVersionWeb: a design's card reads its shipped contract released and the tag of the epic it joins, from the epics the page lists", async () => {
  const shipped = listedEpic("change-feed", { live: false, outcome: "released", releaseTag: "v0.47.0" });
  await drawProject(deskProject(design(), [shipped, listedEpic("office-alerts", { live: true })]), (container) => {
    const lines = [...container.querySelectorAll<HTMLElement>(".wcard.dcard .dkid")];
    assert.equal(lines[0]?.querySelector(".st")?.textContent, "released v0.47.0");
    assert.equal(lines[1]?.querySelector(".st")?.textContent, "building");
  });
  const untagged = listedEpic("change-feed", { live: false, outcome: "released" });
  await drawProject(deskProject(design(), [untagged, listedEpic("office-alerts", { live: true })]), (container) => {
    const lines = [...container.querySelectorAll<HTMLElement>(".wcard.dcard .dkid")];
    assert.equal(lines[0]?.querySelector(".st")?.textContent, "released", "a shipped epic with an empty tag still reads released");
  });
});

test("ReleaseVersionWeb: a design whose every contract released reads ok, and each contract its own tag", async () => {
  const epics = [
    listedEpic("change-feed", { live: false, outcome: "released", releaseTag: "v0.47.0" }),
    listedEpic("office-alerts", { live: false, outcome: "released", releaseTag: "v0.48.0" }),
  ];
  await drawProject(deskProject(design("released"), epics), (container) => {
    const card = container.querySelector<HTMLElement>(".wcard.dcard");
    assert.ok(card?.classList.contains("ok"), "a design every contract of which released is ok");
    const lines = [...(card?.querySelectorAll<HTMLElement>(".dkid") ?? [])];
    assert.deepEqual(
      lines.map((line) => line.querySelector(".st")?.textContent),
      ["released v0.47.0", "released v0.48.0"],
    );
  });
});
