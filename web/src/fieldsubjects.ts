import type { FieldChat } from "./field";

// A native copy can move between windows. A browser copy belongs to one
// sessionStorage namespace, including its independent state after duplication.
export function subjects(scope: string, desktop: boolean) {
  const key = (copy: string) => "vada.field.subject."+JSON.stringify([scope,copy]);
  const memory = new Map<string,string>();
  const read = (copy: string) => {
    if (memory.has(copy)) return memory.get(copy);
    try {
      return (desktop ? window.localStorage : window.sessionStorage).getItem(key(copy));
    } catch { return undefined; }
  };
  function bind(copy: string, id: string) {
    memory.set(copy,id);
    try {
      (desktop ? window.localStorage : window.sessionStorage).setItem(key(copy),id);
      memory.delete(copy);
    } catch { /* Keep this explicit choice for the mounted workspace. */ }
  }
  return {
    bind,
    onCopy(from: string, to: string) {
      const id = read(from);
      if (id) bind(to,id);
    },
    resolve(copy: string, choices: FieldChat[]) {
      const id = read(copy);
      if (id) return choices.find(entry => entry.id === id);
      // A restored legacy tab carries only the session, never a Design choice.
      if (choices.length === 1 && !choices[0].director) return choices[0];
    },
  };
}
