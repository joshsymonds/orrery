import type { Profile, Workspace } from "../web/src/desktop/contracts";

// Serialize per profile. Validate the complete replacement and commit all
// windows atomically at expected + 1, or return the current revision intact.
export interface WorkspaceStore {
  read(profile: Profile): Promise<Workspace | null>;
  compareAndSwap(profile: Profile, expected: number, next: Workspace): Promise<{
    result: "committed" | "conflict";
    state: Workspace;
  }>;
}
