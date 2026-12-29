import ribbon from "../web/src/brand/ribbon.json";

// Keep recovery independent of the page, fonts and network it is trying to reach.
export type Failure = "network" | "service" | "access" | "workspace";
export type Connection = Failure | "opening" | "inbox";

const messages: Record<Connection, [string, string]> = {
  opening: ["Opening Vada", "Contacting the server to restore your tabs."],
  inbox: ["Waiting for the inbox", "The page loaded, but the inbox hasn’t answered yet. Vada will open your tabs as soon as it responds."],
  network: ["Reconnecting to Vada", "The server isn’t reachable. Checking again automatically. If this continues, check your network and Tailscale."],
  service: ["Waiting for Vada", "The server responded, but the app isn’t ready. Vada will reconnect automatically."],
  access: ["Access required", "The server refused access. Check your Tailscale login and device access, then reconnect."],
  workspace: ["Can’t open the workspace", "The server responded, but Vada couldn’t open the saved workspace. Reconnect to try again."],
};

export function retries(reason: Failure) {
  return reason === "network" || reason === "service";
}

export function connectionPanel(service: string, state: Connection) {
  const [title, text] = messages[state];
  const host = new URL(service).host;
  return `<style>
  #orrery-connection {
    position:fixed; inset:0; z-index:2147483647; overflow:auto; display:grid; place-items:center;
    color:#faf8ef; background:radial-gradient(ellipse at 50% 45%,#242831,#121419 70%);
    font:15px/1.55 system-ui,sans-serif; text-align:center; color-scheme:dark;
    -webkit-app-region:drag;
  }
  #orrery-connection section { width:min(400px,84vw); padding:30px 0; }
  #orrery-connection svg { display:block; width:94px; height:94px; margin:0 auto 20px; }
  #orrery-connection h1 { font:900 24px/1.25 system-ui,sans-serif; letter-spacing:-.6px; margin:0; color:#faf8ef; }
  #orrery-connection p { font:inherit; color:#bcc2ce; margin:12px auto 20px; text-wrap:balance; }
  #orrery-connection small { display:block; font:13px/1.6 monospace; color:#47e0ba; overflow-wrap:anywhere; }
  #orrery-connection a {
    -webkit-app-region:no-drag; display:inline-block; color:#121419; background:#b59aff;
    font:600 14px/1.5 system-ui,sans-serif; margin-top:24px; padding:9px 22px; border-radius:32px; text-decoration:none;
  }
  #orrery-connection a:hover { background:#cebaff; }
  #orrery-connection a:focus-visible { outline:2px solid #47e0ba; outline-offset:4px; }
  </style>
  <div id="orrery-connection"><section role="status" aria-live="polite">
    <svg aria-hidden="true" viewBox="22 120 316 188" overflow="hidden" fill="none" stroke-width="13.45">
      ${ribbon.map(({ stroke, d }) => `<path stroke="${stroke}" d="${d}"/>`).join("")}
    </svg>
    <h1>${title}</h1><p>${text}</p><small>${host}</small>
    ${state === "opening" ? "" : '<a href="orrery:retry">Reconnect</a>'}
  </section></div>`;
}

export function offlinePage(service: string, reason: Failure) {
  return "data:text/html;charset=utf-8," + encodeURIComponent(
    `<!doctype html><html lang="en"><meta charset="utf-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
    <title>Vada</title><body>${connectionPanel(service, reason)}</body></html>`);
}
