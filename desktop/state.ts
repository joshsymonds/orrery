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

function privateDirectory(dir: string) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  function privateOpen(path: string, flags: number) {
    const fd = openSync(path, flags | constants.O_NOFOLLOW, 0o600);
    try {
      const stat = fstatSync(fd);
      if ((stat.mode & 0o077) || stat.uid !== process.getuid?.() ||
          (path === dir ? !stat.isDirectory() : !stat.isFile())) {
        throw new Error("Unsafe storage permissions");
      }
      return fd;
    } catch (error) {
      closeSync(fd);
      throw error;
    }
  }
  closeSync(privateOpen(dir, constants.O_DIRECTORY));
  function replace(path: string, value: string) {
    const temp = path + "." + randomUUID();
    const fd = privateOpen(temp, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL);
    try {
      try {
        writeFileSync(fd, value);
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
  }
  function readFile(path: string) {
    let fd: number;
    try {
      fd = privateOpen(path, constants.O_RDONLY);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return null;
      throw error;
    }
    try {
      return readFileSync(fd, "utf8");
    } finally {
      closeSync(fd);
    }
  }
  return { readFile, replace };
}

// The Electron main process is the sole writer. Keep the read/check/rename in
// one turn, including across store handles for different windows.
export function createWorkspaceStore(root: string): WorkspaceStore {
  const dir = join(root, "workspaces");
  const { readFile, replace } = privateDirectory(dir);
  const file = ({ service, profile }: Profile) =>
    join(dir, createHash("sha256").update(JSON.stringify([service, profile])).digest("hex") + ".json");

  function read(profile: Profile) {
    const value = readFile(file(profile));
    if (value === null) return null;
    const state: unknown = JSON.parse(value);
    if (!validWorkspace(state, profile)) throw new Error("Invalid stored workspace");
    return state;
  }
  return {
    async read(profile) { return read(profile); },
    async compareAndSwap(profile, expected, next) {
      const current = read(profile);
      if (current && current.revision !== expected) return { result: "conflict", state: current };
      if ((!current && expected !== 0) || !validWorkspace(next, profile) || next.revision !== expected + 1) {
        throw new Error("Invalid workspace revision or state");
      }
      replace(file(profile), JSON.stringify(next));
      return { result: "committed", state: next };
    },
  };
}

function preferenceKey(key: unknown): key is string {
  if (typeof key !== "string" || key.length > 16384 || key.includes("\0")) return false;
  if (key === "vada.desktop.background" || /^vada\.desktop\.background\..+$/.test(key)) return true;
  const home = "vada.field.home.";
  const isHome = key.startsWith(home);
  const encoded = isHome ? key.slice(home.length) : key;
  try {
    const parts: unknown = JSON.parse(encoded);
    return Array.isArray(parts) && JSON.stringify(parts) === encoded &&
      (isHome ? parts.length === 2 : parts.length === 3 &&
        (parts[0] === "vada.field.camera" || parts[0] === "vada.desktop.field")) &&
      parts.every(part => typeof part === "string" && part.length && !part.includes("\0"));
  } catch { return false; }
}

// The root already identifies a service and profile. Never interpret a renderer
// key as a path. Commit each completed edit before acknowledging synchronous IPC.
export function createPreferenceStore(root: string) {
  const dir = join(root, "preferences");
  const file = (key: string) => join(dir, createHash("sha256").update(key).digest("hex"));
  return {
    read(key: unknown) {
      if (!preferenceKey(key)) return null;
      try { return privateDirectory(dir).readFile(file(key)); }
      catch { return null; }
    },
    write(key: unknown, value: unknown) {
      if (!preferenceKey(key) || typeof value !== "string" || value.length > 65536) return false;
      try {
        privateDirectory(dir).replace(file(key), value);
        return true;
      } catch { return false; }
    },
  };
}
