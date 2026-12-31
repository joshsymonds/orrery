// The projection filters parked tabs, but retains every window in host order.
// Only the first surviving window may take Starts whose window disappeared.
export function orphanWindows(scope: string, live: string[]) {
  const removed = new Set<string>();
  try {
    const storage = window.localStorage;
    for (let i = 0; i < storage.length; i++) {
      const key = storage.key(i);
      if (!key) continue;
      try {
        const local = startScope(key);
        if (!local) continue;
        const [owner,id] = JSON.parse(local);
        if (owner === scope && typeof id === "string" && id && !live.includes(id) &&
            local === JSON.stringify([scope,id])) removed.add(id);
      } catch { /* Leave unrecognized keys alone. */ }
    }
  } catch { /* Storage unavailable. */ }
  return removed;
}

function startScope(key: string): string | undefined {
  const current = "vada.field.starts.v2.";
  if (key.startsWith(current)) {
    // The scope is a JSON string followed by a dot and an arbitrary draft key.
    const match = /^("(?:\\.|[^"\\])*")\./.exec(key.slice(current.length));
    if (match) return JSON.parse(match[1]);
  }
  for (const prefix of ["vada.field.starts.v1.","vada.field.confirmed."]) {
    if (key.startsWith(prefix)) return key.slice(prefix.length);
  }
  const strip = "vada.field.tabs.";
  if (key.startsWith(strip)) {
    const [local,id] = JSON.parse(key.slice(strip.length));
    if (typeof local === "string" && JSON.parse(local)[1] === id) return local;
  }
}
