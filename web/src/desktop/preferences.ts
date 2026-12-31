// Read legacy profiles until the first host write. An empty string records an
// explicit tint reset even if Chromium restores an older localStorage value.
export function readPreference(key: string): string | null {
  try {
    const value = window.vadaDesktop?.readPreference?.(key);
    if (value != null) return value;
  } catch { /* Fall back to the profile's local copy. */ }
  try { return window.localStorage.getItem(key); }
  catch { return null; }
}

export function writePreference(key: string, value: string): boolean {
  const bridge = globalThis.window?.vadaDesktop;
  try {
    if (bridge?.writePreference && !bridge.writePreference(key, value)) return false;
  } catch { return false; }
  // Mirror for older hosts and cross-window storage listeners.
  try {
    if (value === "") window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, value);
    if (!bridge?.writePreference) bridge?.flushStorage?.();
    return true;
  } catch { return !!bridge?.writePreference; }
}
