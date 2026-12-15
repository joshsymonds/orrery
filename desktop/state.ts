import { createHash, randomUUID } from "node:crypto";
import { closeSync, constants, fstatSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync,
  rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { validWorkspace, type Profile, type Workspace } from "../web/src/desktop/contracts";

// Serialize per profile. Validate the complete replacement and commit all
// windows atomically at expected + 1, or return the current revision intact.
export interface WorkspaceStore {
  read(profile: Profile): Promise<Workspace | null>;
  compareAndSwap(profile: Profile, expected: number, next: Workspace): Promise<{
    result: "committed" | "conflict";
    state: Workspace;
  }>;
}

// The Electron main process is the sole writer. Keep the read/check/rename in
// one turn, including across store handles for different windows.
export function createWorkspaceStore(root: string): WorkspaceStore {
  const dir = join(root, "workspaces");
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const file = ({ service, profile }: Profile) =>
    join(dir, createHash("sha256").update(JSON.stringify([service, profile])).digest("hex") + ".json");

  function privateOpen(path: string, flags: number) {
    const fd = openSync(path, flags | constants.O_NOFOLLOW, 0o600);
    try {
      const stat = fstatSync(fd);
      if ((stat.mode & 0o077) || stat.uid !== process.getuid?.() ||
          (path === dir ? !stat.isDirectory() : !stat.isFile())) {
        throw new Error("Unsafe workspace permissions");
      }
      return fd;
    } catch (error) {
      closeSync(fd);
      throw error;
    }
  }
  closeSync(privateOpen(dir, constants.O_DIRECTORY));
  function read(profile: Profile) {
    let fd: number;
    try {
      fd = privateOpen(file(profile), constants.O_RDONLY);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return null;
      throw error;
    }
    try {
      const state: unknown = JSON.parse(readFileSync(fd, "utf8"));
      if (!validWorkspace(state, profile)) throw new Error("Invalid stored workspace");
      return state;
    } finally {
      closeSync(fd);
    }
  }
  return {
    async read(profile) { return read(profile); },
    async compareAndSwap(profile, expected, next) {
      const current = read(profile);
      if (current && current.revision !== expected) return { result: "conflict", state: current };
      if ((!current && expected !== 0) || !validWorkspace(next, profile) || next.revision !== expected + 1) {
        throw new Error("Invalid workspace revision or state");
      }
      const path = file(profile);
      const temp = path + "." + randomUUID();
      const fd = privateOpen(temp, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL);
      try {
        try {
          writeFileSync(fd, JSON.stringify(next));
          fsyncSync(fd);
        } finally {
          closeSync(fd);
        }
        renameSync(temp, path);
      } finally {
        rmSync(temp, { force: true });
      }
      const directory = privateOpen(dir, constants.O_DIRECTORY);
      try {
        fsyncSync(directory);
      } finally {
        closeSync(directory);
      }
      return { result: "committed", state: next };
    },
  };
}
