// One-time, local-only workspace import. Run while both apps are closed.
import { createHash } from "node:crypto";
import { lstatSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { appId, validWorkspace } from "../../../web/src/desktop/contracts.ts";

const previous = "io.github.joshsymonds.Orrery";
const hash = value => createHash("sha256").update(JSON.stringify(value)).digest("hex");

function check(path, file = false) {
  const s = lstatSync(path);
  if (s.uid !== process.getuid() || (file ? !s.isFile() || (s.mode & 0o077) : !s.isDirectory() || (s.mode & 0o022))) {
    throw new Error("Unsafe workspace path");
  }
}

export function convert(parent, service, profile, apply) {
  if (!isAbsolute(parent) || realpathSync(parent) !== parent) throw new Error("Use a physical appData directory");
  check(parent);
  const config = { service, profile };
  const key = hash(config);
  const name = hash([service, profile]) + ".json";
  const dir = id => [join(parent, id), join(parent, id, key), join(parent, id, key, "workspaces")];
  for (const path of dir(previous)) check(path);
  const source = join(dir(previous).at(-1), name);
  check(source, true);
  const workspace = JSON.parse(readFileSync(source, "utf8"));
  if (workspace?.appId !== previous) throw new Error("Unexpected source ID");
  workspace.appId = appId;
  if (!validWorkspace(workspace, config)) throw new Error("Invalid workspace or profile");
  const dest = join(dir(appId).at(-1), name);
  for (const path of dir(appId)) {
    if (apply) {
      try { mkdirSync(path, {mode: 0o700}); } catch (e) { if (e.code !== "EEXIST") throw e; }
    }
    if (lstatSync(path, {throwIfNoEntry: false})) check(path);
  }
  if (lstatSync(dest, {throwIfNoEntry: false})) throw new Error("Destination occupied");
  if (apply) {
    const data = JSON.stringify(workspace);
    writeFileSync(dest, data, {flag: "wx", mode: 0o600, flush: true});
    if (readFileSync(dest, "utf8") !== data) throw new Error("Workspace verification failed");
  }
  return {windows: workspace.windows.length, revision: workspace.revision, imported: apply};
}

if (import.meta.main) {
  const [parent, service, profile, action, ...extra] = process.argv.slice(2);
  if (!profile || !service || !["plan", "apply"].includes(action) || extra.length) {
    throw new Error("Usage: node workspace.mjs APP_DATA SERVICE_ORIGIN PROFILE plan|apply");
  }
  try {
    console.log(convert(parent, service, profile, action === "apply"));
  } catch (error) {
    // Malformed JSON errors may reproduce a fragment of a private draft.
    console.error(error instanceof SyntaxError ? "Invalid workspace JSON" : error.message);
    process.exitCode = 1;
  }
}
