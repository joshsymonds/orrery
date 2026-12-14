// Separate browser entry for the adapter phase only. The installed window,
// tab strip, renderer, bridge and state store still own the views.
import { create } from "@bufbuild/protobuf";
import { createClient } from "@connectrpc/connect";
import { render } from "preact";
import { createClients } from "../src/client";
import { appId, version, type DesktopBridge, type Workspace } from "../src/desktop/contracts";
import type { MagnumProviders } from "../src/desktop/context";
import { blueprintTimeline, openLayout } from "../src/desktop/providers";
import { renderWorkspace } from "../src/desktop/workspace";
import { blueprintRecordOf } from "../src/fixtures/magnum";
import { createFixtureTransport } from "../src/fixtures/transport";
import { Blueprints } from "../src/gen/orrery/v1/blueprints_pb";
import { ConversationItemSchema } from "../src/gen/orrery/v1/orrery_pb";
import { parseRoute } from "../src/magnum/route";
import { Reader, ReaderHead } from "../src/reader";

const bridge: DesktopBridge = Reflect.get(window, "orreryDesktop");
const transport = createFixtureTransport().transport;
const record = blueprintRecordOf("accounts-round9");
const blueprints = createClient(Blueprints, transport);
const magnum: MagnumProviders = {
  field: () => <button data-map style={{ width: "100%", height: "100%",
    background: "radial-gradient(circle at 30% 30%, #357891, #162648)" }}
    onClick={event => { event.currentTarget.dataset.hit = "yes"; }}>Field</button>,
  timeline: blueprintTimeline(() => ({ design: record.design, load: { status: "loaded", record }, blueprints })),
  conversation: () => <>
    <ReaderHead label="Account groups" where="Orrery" />
    <Reader seenAt={0} open conversation={{
      transcript: "study", seq: 1n, oldest: 1n, more: false, state: undefined, unfinished: [], queued: [], unsent: [],
      items: Array.from({ length: 48 }, (_, i) => create(ConversationItemSchema,
        { kind: "text", time: BigInt(100 + i), text: "Account group " + (i + 1) })),
    }} />
  </>,
};
const envelope = () => ({ ...bridge.scope, version, appId, request: crypto.randomUUID() } as const);
let latest: Workspace;
bridge.subscribe(event => {
  if (event.kind === "snapshot") latest = event.state;
});
render(renderWorkspace({ clients: createClients(transport), rows: [], now: 0 }, { bridge, magnum }),
  document.getElementById("app")!);

Reflect.set(window, "openStudy", async (hash: string, sources: string[], opacity: number) => {
  const route = parseRoute(hash);
  if (!route) throw Error("Invalid study route");
  const next = structuredClone(latest.windows.find(w => w.id === bridge.scope.window)!);
  const id = crypto.randomUUID();
  const tab = openLayout({ id, copy: id, label: "Study " + (next.tabs.length + 1), accent: null, panes: [], selectedPane: "", divider: 0.5 },
    route, magnum, () => crypto.randomUUID());
  if (!tab) throw Error("Unavailable adapter");
  tab.panes.forEach((p, i) => {
    const source = sources[i];
    if (source === "field" || source === "desktop" || source === "solid") p.source = source;
    p.opacity = opacity;
  });
  next.tabs.push(tab);
  next.selected = id;
  const response = await bridge.invoke({ ...envelope(), kind: "update", revision: latest.revision, next });
  if (response.kind !== "ok") throw Error("Study tab rejected");
  return id;
});
