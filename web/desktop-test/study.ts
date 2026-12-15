import {execFileSync} from "node:child_process";
import {extname} from "node:path";
import type {Page} from "playwright-core";

// Load only committed wireframe assets. A local wallpaper, preview server
// or an external URL must never supply pixels to a comparison.
export async function study(page:Page, scene:string){
  for(const [tree,hash] of Object.entries({desktop:"8d6f08fd5ef299a8b85ccbae951938452cb6ffde","round11/alchemy":"98fe14a381ccd722c0ac4e4de48fd9a3539bac21"})){
    if(execFileSync("git",["rev-parse","HEAD:web/visual/wireframe/"+tree],{encoding:"utf8"}).trim()!==hash)throw Error("study source changed");
  }
  const base="http://study.invalid/";
  const types:Record<string,string>={".html":"text/html",".js":"text/javascript",".css":"text/css",".woff":"font/woff",".woff2":"font/woff2"};
  await page.route("**/*",async route=>{
    const url=new URL(route.request().url());
    const path=url.pathname.slice(1);
    if(url.origin+"/"!==base||! /^(desktop|round11\/alchemy)\/[\w./-]+$/.test(path)) return route.abort();
    if(path.endsWith("wallpaper.jpg")) return route.fulfill({contentType:"image/svg+xml",body:'<svg xmlns="http://www.w3.org/2000/svg" width="800" height="600"><rect fill="#342060" width="800" height="600"/><circle cx="400" cy="300" r="230" fill="#a34573"/></svg>'});
    const contentType=types[extname(path)];
    if(!contentType) return route.abort();
    const body=execFileSync("git",["show","HEAD:web/visual/wireframe/"+path],{maxBuffer:16*1024*1024});
    return route.fulfill({contentType,body});
  });
  await page.goto(base+"desktop/index.html#"+encodeURIComponent(scene));
  await page.locator("#desk > *").first().waitFor();
  await page.evaluate(()=>document.fonts.ready.then(()=>true));
  return page.screenshot();
}
