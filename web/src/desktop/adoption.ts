function parse(text: string) {
  try { return JSON.parse(text); } catch { return null; }
}

// Version 1 did not tag native tabs. Consult the prior Field's scoped
// journals, even when only a reading anchor or pending reply survived.
// A genuinely native-only tab belongs to the first verified profile owner.
export function legacyOwners(profile: string) {
  const owners = new Set<string>();
  const scopes = new Map<string,string | null>();
  const record = (tab: unknown, scope: unknown) => {
    if (typeof tab !== "string" || typeof scope !== "string") return;
    const value = parse(scope);
    if (!Array.isArray(value) || value[1] !== profile) return;
    owners.add(scope);
    scopes.set(tab,!scopes.has(tab) || scopes.get(tab) === scope ? scope : null);
  };
  const read = "vada.field.read.";
  const strip = "vada.field.tabs.";
  const journal = (key: string) => {
    const parts = parse(key.slice(read.length).replace(/\.(anchor|copy)$/, ""));
    if (!Array.isArray(parts) || typeof parts[2] !== "string") return;
    const copy = parse(parts[2]);
    record(Array.isArray(copy) ? copy[0] : parts[2],parts[0]);
  };
  try {
    const storage = window.localStorage;
    for (let i = 0; i < storage.length; i++) {
      const key = storage.key(i);
      if (key?.startsWith(read)) journal(key);
      if (key?.startsWith("vada.say.")) {
        const pane = parse(storage.getItem(key) ?? "")?.pane;
        if (typeof pane === "string" && pane.startsWith(read)) journal(pane);
      }
      if (key?.startsWith(strip)) {
        const local = parse(key.slice(strip.length))?.[0];
        const scope = typeof local === "string" && parse(local)?.[0];
        const order = parse(storage.getItem(key) ?? "")?.order;
        if (Array.isArray(order)) for (const tab of order) record(tab,scope);
      }
    }
  } catch {
    // The absence of readable storage is not evidence of an unscoped tab.
    return () => false;
  }
  return (id:string, owner:string) => scopes.has(id) ? scopes.get(id) === owner :
    !owners.size || (owners.size === 1 && owners.has(owner));
}
