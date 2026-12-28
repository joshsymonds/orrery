// Synthetic inventories exercise the same machine picker and autocomplete as the live app.
import { createRouterTransport } from "@connectrpc/connect";
import { useState } from "preact/hooks";
import type { Stories } from "./catalog/story";
import { createClients } from "./client";
import { Host } from "./gen/orrery/v1/orrery_pb";
import { Starter as StarterView } from "./starter";

function Opened({ project = false, sheet = false, empty = false, failed = false, loading = false }) {
  const [clients] = useState(() => createClients(createRouterTransport(router => {
    router.service(Host, {
      status: async () => {
        if (failed) throw new Error("Inventory unavailable");
        if (loading) return new Promise<never>(() => {});
        return { hosts: [
          {name: "halyard", reachable: true, folders: empty ? [] : ["/work/api", "/home/user/api", "/work/tools", "/work/site", "/work/archive/previous-releases/experiments/desktop/alternative-session-picker-prototype", "/work/a-very-long-directory-name-that-should-wrap-onto-a-second-line-in-the-picker"]},
          {name: "dock", reachable: true, folders: ["/home/user/client", "/home/user/server"]},
        ] };
      },
    });
  })));
  return <StarterView clients={clients} hosts={["halyard", "dock"]} defaultHost="halyard" sheet={sheet}
    folder={project ? "/home/user/client" : undefined} host={project ? "dock" : undefined}
    onStarted={() => {}} onClose={() => {}} />;
}

export const Starter: Stories = {
  prompt: () => <Opened sheet />,
  loading: () => <Opened loading />,
  several: () => <Opened />,
  none: () => <Opened empty />,
  failed: () => <Opened failed />,
  "typed-folder": () => <Opened project />,
};
