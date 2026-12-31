import { fieldRoles } from "./roles";
import { chooseProject } from "./tabs";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import type { Page } from "playwright-core";
import { appId } from "../src/desktop/contracts";
import type { Scenario } from "./api";

const assertions = [
  "clean flake build", "private installation", "desktop entry launch", "authorized device",
  "foreign link refused", "foreign frame refused", "denied workspace hidden", "reconnected",
  "browser layout", "browser access", "rollback", "browser handoff", "workspace images", "Field services",
] as const;

// Exercise the server's device guard independently of the UI's error display.
async function access(page: Page) {
  return page.evaluate(async () => {
    const response = await fetch("/vada.v1.Inbox/List", {
      method: "POST", body: "{}",
      headers: { "Content-Type": "application/json", "Connect-Protocol-Version": "1",
        "X-Vada-Client": "vada web", "X-Vada-Device": localStorage.getItem("vada.device") ?? "" },
    });
    return response.status;
  });
}

function run(command: string, ...args: string[]) {
  return execFileSync(command, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
}

const scenario: Scenario = {
  assertions,
  async run({ service, installed, browser, assert }) {
    // The driver builds and installs before entering the compositor. Check
    // the actual installed target against a clean evaluation of this tree.
    const output = run("nix", "build", "--no-link", "--print-out-paths", ".#vada-desktop");
    const revision = run("git", "rev-parse", "HEAD");
    assert("clean flake build", /^[a-f0-9]{40}$/.test(revision) &&
      output.endsWith("-" + revision) && /^\/nix\/store\/[a-z0-9]{32}-vada-desktop-[.\w-]+$/.test(output));
    const executable = output + "/bin/vada-desktop";
    const version = run(executable, "--version");
    const profile = join(process.env.HOME!, "profile");
    const entry = readFileSync(join(profile, "share/applications", appId + ".desktop"), "utf8").split("\n");
    assert("private installation",
      readdirSync(join(output, "bin")).length === 1 &&
      realpathSync(join(profile, "bin/vada-desktop")) === executable &&
      entry.includes("Name=Vada") && entry.includes("Exec=" + executable) &&
      entry.includes("Icon=" + appId) && entry.includes("StartupWMClass=" + appId) &&
      version === "vada-desktop 1.0.0-" + revision &&
      existsSync(join(profile, "share/icons/hicolor/scalable/apps", appId + ".svg")));
    console.log(executable, version);

    const url = "http://192.0.2.1:19423/?view=demo&n=2#split";
    const second = "https://example.org/path?q=one%20two#more";
    await service.seed([{
      kind: "session", id: "links", key: "session:links", archiveId: "links", archiveKind: "headless",
      label: "Links", project: "/work/vada", host: "local", state: "idle", summary: "Browser handoff",
      question: "", questionHash: "", tool: "", changed: Math.floor(Date.now() / 1000), seen: 0, unseen: true, archived: false, putOff: false,
    }]);
    await service.stream("links", "[**Open preview**](" + url + ") and " + second +
      "\n\n[Workspace shot](shots/preview.png) and ![Inline shot](shots/inline.png)");

    // Intercept Linux browser dispatch inside the disposable test profile.
    // No destination should reach the machine's real browser in a capture.
    const bin = mkdtempSync(join(tmpdir(), "browser-"));
    const log = join(bin, "xdg-open.log");
    writeFileSync(log, "");
    writeFileSync(join(bin, "xdg-open"), '#!/bin/sh\nprintf "%s\\n" "$@" >> "$0.log"\n', { mode: 0o700 });
    const path = process.env.PATH;
    process.env.PATH = bin + ":" + path;
    const { page } = await installed.launch("package");
    process.env.PATH = path;
    const strip = page.locator(".dt-bar");
    await strip.waitFor();
    assert("desktop entry launch", new URL(page.url()).origin === service.origin &&
      await page.evaluate(() => window.vadaDesktop?.scope.profile === "package" && !("require" in window)));
    const device = await page.evaluate(() => localStorage.getItem("vada.device"));
    assert("authorized device", !!device && await access(page) === 200);

    // Serve synthetic PNGs only on the disposable service origin. Verify the
    // renderer supplied the conversation and device for both relative paths.
    const images: string[] = [];
    await page.route(service.origin + "/conversation-image?*", async route => {
      const request = route.request();
      const query = new URL(request.url()).searchParams;
      if (request.headers()["x-vada-device"] !== device || query.get("session") !== "links" ||
          query.has("pane") || query.has("host")) throw Error("Wrong image context");
      images.push(query.get("path")!);
      await route.fulfill({ contentType: "image/png", body: Buffer.from(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "base64") });
    });
    await chooseProject(page, "vada");
    await page.locator(".fp-board:visible .fp-node").filter({hasText:"Links"}).click();
    await strip.getByRole("tab", { name: /Links/, selected: true }).waitFor();
    const pictures = page.locator(".reader:visible a[href^='blob:'] > img.markdown-image");
    await pictures.nth(1).waitFor();
    const decoded = await pictures.evaluateAll(async nodes => Promise.all(nodes.map(async node => {
      const img = node as HTMLImageElement;
      await img.decode();
      return img.naturalWidth === 1 && img.naturalHeight === 1 && img.parentElement!.getAttribute("href") === img.src;
    })));
    assert("workspace images", decoded.length === 2 && decoded.every(Boolean) &&
      images.sort().join(",") === "shots/inline.png,shots/preview.png" &&
      await pictures.last().getAttribute("alt") === "Inline shot");
    const preview = page.getByRole("link", { name: "Open preview" });
    await preview.waitFor();
    const beforeLink = page.url();
    // The system opener runs outside the renderer. Wait for its output
    // before sending the next gesture so the assertions observe dispatch order.
    const waitFor = async (n: number) => {
      const signal = AbortSignal.timeout(10000);
      while (readFileSync(log, "utf8").split("\n").length <= n) await delay(20, undefined, {signal});
    };
    const expected = [url, second, url, ""].join("\n");
    await preview.evaluate(el => (el as HTMLElement).click());
    await preview.click();
    await waitFor(1);
    await page.getByRole("link", { name: second }).click({ button: "middle" });
    await waitFor(2);
    await preview.press("Enter");
    await waitFor(3);
    assert("browser handoff", readFileSync(log, "utf8") === expected &&
      page.url() === beforeLink && (await installed.windows()).length === 1 && await preview.isVisible());

    const navigations: string[] = [];
    page.on("framenavigated", frame => navigations.push(frame.url()));
    const refused = await page.evaluate(async () => {
      const link = document.createElement("a");
      link.href = "https://foreign.invalid/";
      document.body.append(link);
      link.click();
      link.target = "_blank";
      link.click();
      link.remove();
      const frame = document.createElement("iframe");
      // Chromium can fire load for a blocked frame before it dispatches
      // the policy violation. Require the specific refusal and check actual
      // frame destinations instead of inferring success from event order.
      const blocked = new Promise<boolean>(resolve => {
        const violation = (e: SecurityPolicyViolationEvent) => {
          if (e.effectiveDirective !== "frame-src") return;
          document.removeEventListener("securitypolicyviolation", violation);
          resolve(e.disposition === "enforce" && e.blockedURI.startsWith("https://foreign.invalid"));
        };
        document.addEventListener("securitypolicyviolation", violation);
      });
      frame.src = link.href;
      document.body.append(frame);
      const result = await Promise.race([blocked, new Promise<boolean>(resolve => {
        setTimeout(() => resolve(false), 5000);
      })]);
      frame.remove();
      return result;
    });
    assert("foreign link refused", readFileSync(log, "utf8") === expected &&
      new URL(page.url()).origin === service.origin &&
      (await installed.windows()).length === 1 && await access(page) === 200);
    assert("foreign frame refused", refused && page.frames().length === 1 &&
      !navigations.some(url => url.startsWith("https://foreign.invalid")));

    await service.authorize(device!, false);
    // Navigate via the page's ordinary registration path. The host replaces
    // a refused document, so wait for the replacement rather than reload's load event.
    await page.evaluate(() => location.reload());
    const reconnect = page.getByRole("link", { name: "Reconnect" });
    await reconnect.waitFor();
    assert("denied workspace hidden", !await strip.count() &&
      await page.evaluate(() => !("vadaDesktop" in window) && !document.querySelector("#app")));
    await service.authorize(device!, true);
    await reconnect.click();
    await strip.waitFor();
    assert("reconnected", await access(page) === 200 &&
      await page.evaluate(() => localStorage.getItem("vada.device")) === device);

    const ordinary = await browser(service.origin);
    await ordinary.locator("main.app .list").waitFor();
    assert("browser layout", await ordinary.evaluate(() => !("vadaDesktop" in window) &&
      !document.querySelector(".dt-workspace") && document.querySelectorAll("#app main.app").length === 1));
    const other = await ordinary.evaluate(() => localStorage.getItem("vada.device"));
    const before = await access(ordinary);
    await service.authorize(other!, false);
    const denied = await access(ordinary);
    await service.authorize(other!, true);
    assert("browser access", !!other && other !== device && before === 200 &&
      [401, 403].includes(denied) && await access(ordinary) === 200);

    await page.getByRole("button",{name:"New tab",exact:true}).click();
    await fieldRoles(page,service);
    assert("Field services",true);

    // Exercise generation changes only on a private disposable installation.
    const dir = mkdtempSync(join(tmpdir(), "rollback-"));
    try {
      const path = join(dir, "profile");
      const binary = join(path, "bin/vada-desktop");
      run("nix", "profile", "add", "--profile", path, output);
      const initial = realpathSync(binary);
      run("nix", "profile", "remove", "--profile", path, "--all");
      const removed = !existsSync(binary);
      run("nix", "profile", "rollback", "--profile", path);
      assert("rollback", initial === executable && removed && realpathSync(binary) === executable &&
        run(binary, "--version") === version);
    } finally {
      rmSync(dir, { recursive: true });
    }
  },
};

export default scenario;
