#!/usr/bin/env node
// Drive the real web transport on a blank, isolated origin, without UI selectors.
import { createRequire } from "node:module";
import { execFileSync } from "node:child_process";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";

const web = new URL("../../web/", import.meta.url);
const { chromium } = createRequire(new URL("package.json", web))("playwright-core");
const client = execFileSync("esbuild", ["--bundle", "--global-name=Vada", "--format=iife"], {
  input: 'export * from "./src/client.ts"; export { register, pageDevice } from "./src/device.ts";',
  cwd: fileURLToPath(web), encoding: "utf8", maxBuffer: 8 << 20,
});
const executablePath = execFileSync("which", ["chromium"], { encoding: "utf8" }).trim();
const browser = await chromium.launch({ executablePath, args: ["--disable-background-networking", "--no-proxy-server"] });
try {
  const page = await browser.newPage({ serviceWorkers: "block" });
  page.on("pageerror", error => console.error(error));
  for await (const line of createInterface({ input: process.stdin })) {
    const step = JSON.parse(line);
    if (step.stage === "open") {
      const { base, login } = step;
      if (!/^http:\/\/127(\.\d+){3}:\d+$/.test(base)) throw Error("expected loopback");
      await page.route("**/*", route => {
        const url = new URL(route.request().url());
        if (url.origin !== base) return route.abort();
        if (url.pathname === "/") return route.fulfill({ contentType: "text/html", body: "<title>Proof</title>" });
        if (!url.pathname.startsWith("/vada.v1.")) return route.abort();
        return route.continue({ headers: { ...route.request().headers(), "Tailscale-User-Login": login } });
      });
      await page.addInitScript({ content: client + "\nglobalThis.Vada = Vada;" });
      await page.goto(base);
    }
    let receipt = await page.evaluate(async step => {
      const api = Vada.createClients(Vada.createTransport());
      const { stage, session: id, text } = step;
      if (stage === "open") await Vada.register(api.devices, Vada.pageDevice());
      if (stage === "reply" || stage === "queue") {
        const promptId = crypto.randomUUID();
        let watch;
        if (stage === "reply") {
          for await (const delta of api.sessions.watchConversation({ id, limit: 50 })) {
            watch = delta.transcript;
            if (!delta.items.some(item => item.text === "Agree to represent list as an empty array.")) {
              throw Error("missing prior decision");
            }
            break;
          }
        }
        await api.control.say({ id, text, promptId });
        return { watch, session: id, promptId };
      }
      if (stage === "start") {
        const { host, dir, prompt, harness } = step;
        const request = { id: crypto.randomUUID().replaceAll("-", ""), host, dir, prompt, harness };
        localStorage.setItem("pending", JSON.stringify(request));
        let accepted;
        const losing = Vada.createClients(Vada.createTransport({
          fetch: async (...args) => {
            const response = await fetch(...args);
            if (!response.ok) return response;
            accepted = (await response.json()).id;
            throw Error("lost receipt");
          },
        }));
        try {
          await losing.control.start(request);
        } catch (error) {
          if (accepted !== request.id || !String(error).includes("lost receipt")) throw error;
          return { accepted };
        }
        throw Error("start succeeded despite response loss");
      }
      if (stage === "interrupt") {
        const { texts } = await api.control.interrupt({ id });
        return { session: id, texts };
      }
      return {};
    }, step);
    if (step.stage === "start") {
      await page.reload();
      receipt.replayed = await page.evaluate(async () => {
        const api = Vada.createClients(Vada.createTransport());
        return (await api.control.start(JSON.parse(localStorage.getItem("pending")))).id;
      });
    }
    console.log(JSON.stringify(receipt));
    if (step.stage === "close") break;
  }
} finally {
  await browser.close();
}
