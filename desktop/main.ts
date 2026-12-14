import type { Command, HostEvent, Sender } from "../web/src/desktop/contracts";
import type { WorkspaceStore } from "./state";

export const webPreferences = { sandbox: true, contextIsolation: true, nodeIntegration: false } as const;
export interface WindowHost {
  store: WorkspaceStore;
  dispatch(sender: Sender, command: Command): Promise<HostEvent>;
}
