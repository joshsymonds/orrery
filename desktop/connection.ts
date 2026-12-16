// Keep recovery independent of the page, fonts and network it is trying to reach.
export type Failure = "network" | "service" | "access" | "workspace";
export type Connection = Failure | "opening" | "inbox";

const messages: Record<Connection, [string, string]> = {
  opening: ["Opening Orrery", "Contacting the server to restore your tabs."],
  inbox: ["Waiting for the inbox", "The page loaded, but the inbox hasn’t answered yet. Orrery will open your tabs as soon as it responds."],
  network: ["Reconnecting to Orrery", "The server isn’t reachable. Checking again automatically. If this continues, check your network and Tailscale."],
  service: ["Waiting for Orrery", "The server responded, but the app isn’t ready. Orrery will reconnect automatically."],
  access: ["Access required", "The server refused access. Check your Tailscale login and device access, then reconnect."],
  workspace: ["Can’t open the workspace", "The server responded, but Orrery couldn’t open the saved workspace. Reconnect to try again."],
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
    color:#cdd6f4; background:radial-gradient(ellipse at 50% 45%,#202337,#151622 70%);
    font:15px/1.55 system-ui,sans-serif; text-align:center; color-scheme:dark;
    -webkit-app-region:drag;
  }
  #orrery-connection section { width:min(400px,84vw); padding:30px 0; }
  #orrery-connection svg { display:block; width:94px; height:94px; margin:0 auto 20px; }
  #orrery-connection h1 { font:600 24px/1.25 system-ui,sans-serif; letter-spacing:-.6px; margin:0; color:#e2e6ff; }
  #orrery-connection p { font:inherit; color:#b3bad3; margin:12px auto 20px; text-wrap:balance; }
  #orrery-connection small { display:block; font:13px/1.6 monospace; color:#94d8db; overflow-wrap:anywhere; }
  #orrery-connection a {
    -webkit-app-region:no-drag; display:inline-block; color:#151622; background:#b4cafa;
    font:600 14px/1.5 system-ui,sans-serif; margin-top:24px; padding:9px 22px; border-radius:9px; text-decoration:none;
  }
  #orrery-connection a:hover { background:#d0defa; }
  #orrery-connection a:focus-visible { outline:2px solid #94d8db; outline-offset:4px; }
  @media (prefers-reduced-motion:no-preference) {
    #orrery-connection .orbit { transform-origin:64px 64px; animation:orrery-orbit 5s linear infinite; }
  }
  @keyframes orrery-orbit { to { transform:rotate(360deg) } }
  </style>
  <div id="orrery-connection"><section role="status" aria-live="polite">
    <svg aria-hidden="true" viewBox="0 0 128 128">
      <g fill="none" stroke="#94d8db" stroke-width="2.5">
        <ellipse cx="64" cy="64" rx="60" ry="23" transform="rotate(-36 64 64)"/>
        <circle cx="64" cy="64" r="39" opacity=".52"/>
      </g>
      <circle cx="64" cy="64" r="12" fill="#ffd18c"/>
      <g class="${state === "access" || state === "workspace" ? "" : "orbit"}"><circle cx="96" cy="42" r="7" fill="#e2e6ff"/></g>
    </svg>
    <h1>${title}</h1><p>${text}</p><small>${host}</small>
    ${state === "opening" ? "" : '<a href="orrery:retry">Reconnect</a>'}
  </section></div>`;
}

export function offlinePage(service: string, reason: Failure) {
  return "data:text/html;charset=utf-8," + encodeURIComponent(
    `<!doctype html><html lang="en"><meta charset="utf-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
    <title>Orrery</title><body>${connectionPanel(service, reason)}</body></html>`);
}
