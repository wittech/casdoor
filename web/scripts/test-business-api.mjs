import {spawn} from "node:child_process";
import {mkdtemp, readFile, writeFile, rm, realpath} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join, dirname} from "node:path";
import {fileURLToPath} from "node:url";
import assert from "node:assert/strict";
import {createServer} from "vite";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
if (typeof WebSocket === "undefined") throw new Error("The browser interaction check requires Node.js 22 or newer");
const temporary = await mkdtemp(join(tmpdir(), "casdoor-api-ui-"));
let server, chrome, socket;
const pending = new Map();
let nextId = 0, sessionId, dialogs = 0, acceptDialog = true;

function command(method, params = {}, session = sessionId) {
  const id = ++nextId;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`CDP timeout: ${method}`)); }, 15000);
    pending.set(id, {resolve: value => { clearTimeout(timer); resolve(value); }, reject: reason => { clearTimeout(timer); reject(reason); }});
    socket.send(JSON.stringify({id, method, params, ...(session ? {sessionId: session} : {})}));
  });
}
async function evaluate(expression) {
  const result = await command("Runtime.evaluate", {expression, returnByValue: true, awaitPromise: true});
  if (result.exceptionDetails) throw new Error(result.exceptionDetails.text + ": " + JSON.stringify(result.exceptionDetails.exception));
  return result.result.value;
}
async function waitFor(expression) {
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) {
    if (await evaluate(expression)) return;
    await new Promise(resolve => setTimeout(resolve, 80));
  }
  throw new Error("UI condition timed out: " + expression);
}
async function click(expression) {
  // Radix dropdowns keep their overlay during the closing animation.
  await waitFor(`(() => { const element = (${expression}); if (!element || element.disabled || getComputedStyle(element).pointerEvents === "none") return false; element.scrollIntoView({block:"center"}); const r=element.getBoundingClientRect(); const hit=document.elementFromPoint(r.x+r.width/2,r.y+r.height/2); return hit === element || element.contains(hit); })()`);
  const bounds = await evaluate(`(() => { const element = (${expression}); if (!element) throw new Error("Element missing"); element.scrollIntoView({block:"center"}); const r=element.getBoundingClientRect(); return {x:r.x+r.width/2,y:r.y+r.height/2}; })()`);
  await command("Input.dispatchMouseEvent", {type: "mousePressed", ...bounds, button: "left", clickCount: 1});
  await command("Input.dispatchMouseEvent", {type: "mouseReleased", ...bounds, button: "left", clickCount: 1});
}
const button = label => `[...document.querySelectorAll("button")].find(e => e.textContent.trim() === ${JSON.stringify(label)})`;
const row = id => `[...document.querySelectorAll("tbody tr")].find(e => e.textContent.includes(${JSON.stringify(id)}))`;

try {
  server = await createServer({root, cacheDir: join(temporary, "vite"), server: {host: "127.0.0.1", port: 0, fs: {allow: [root, await realpath(join(root, "node_modules"))]}}, logLevel: "error"});
  await server.listen();
  const address = server.httpServer.address();
  const url = `http://127.0.0.1:${address.port}/test/business-api.html`;
  const profile = join(temporary, "chrome");
  const executable = process.env.CHROME_BIN || (process.platform === "darwin" ? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" : "google-chrome");
  chrome = spawn(executable, ["--headless=new", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-sync", "--remote-debugging-port=0", `--user-data-dir=${profile}`, "about:blank"], {stdio: "ignore"});
  let connection;
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) {
    try { connection = (await readFile(join(profile, "DevToolsActivePort"), "utf8")).trim().split("\n"); break; } catch { await new Promise(resolve => setTimeout(resolve, 100)); }
  }
  assert.ok(connection, "Chrome did not start; set CHROME_BIN to a local Chrome/Chromium executable");
  socket = new WebSocket(`ws://127.0.0.1:${connection[0]}${connection[1]}`);
  await new Promise((resolve, reject) => { socket.addEventListener("open", resolve, {once: true}); socket.addEventListener("error", reject, {once: true}); });
  socket.addEventListener("message", event => {
    const message = JSON.parse(String(event.data));
    if (message.id) {
      const item = pending.get(message.id);
      if (item) { pending.delete(message.id); if (message.error) item.reject(new Error(message.error.message)); else item.resolve(message.result); }
    }
    if (message.method === "Page.javascriptDialogOpening") {
      dialogs++;
      command("Page.handleJavaScriptDialog", {accept: acceptDialog}).catch(() => undefined);
    }
  });
  const target = await command("Target.createTarget", {url: "about:blank"}, null);
  sessionId = (await command("Target.attachToTarget", {targetId: target.targetId, flatten: true}, null)).sessionId;
  await command("Page.enable");
  await command("Emulation.setDeviceMetricsOverride", {width: 1360, height: 1000, deviceScaleFactor: 1, mobile: false});
  await command("Page.navigate", {url});
  await waitFor("document.body.innerText.includes(\"分页查询订单\") && document.querySelectorAll(\"tbody tr\").length === 4");
  await evaluate("history.replaceState({...history.state,idx:0},\"\",location.pathname); history.pushState({...history.state,idx:1},\"\",\"?step=one\"); history.pushState({...history.state,idx:2},\"\",\"?step=two\"); history.back();");
  await waitFor("history.state.idx === 1");
  assert.equal(await evaluate(`${row("health")}.querySelectorAll('[role="combobox"]').length`), 0);
  assert.equal(await evaluate(`${row("order.legacy")}.querySelectorAll('[role="combobox"]').length`), 0);
  await click(`${row("order.list")}.querySelector('[role="combobox"]')`);
  await click("[...document.querySelectorAll(\"[role=option]\")].find(e=>e.textContent.trim()===\"允许\")");
  await waitFor(`${row("order.list")}.querySelector('[role="combobox"]').textContent.includes("允许") && !document.querySelector('[role="listbox"]') && getComputedStyle(document.body).pointerEvents !== 'none'`);
  await click(button("保存接口权限"));
  await waitFor("window.businessApiSmoke.saves.length === 1 && [...document.querySelectorAll(\"button\")].find(e=>e.textContent.trim()===\"保存接口权限\")?.disabled === true");
  const saved = await evaluate("window.businessApiSmoke.saves[0]");
  assert.equal(saved.role, "org/reader");
  assert.equal(saved.baseRevision, 10);
  assert.deepEqual(saved.grants, [{api: "order.list", effect: "allow"}]);
  await waitFor("document.body.innerText.includes(\"配置版本 11\")");
  await evaluate("window.businessApiSmoke.failSave = true");
  await click(`${row("order.list")}.querySelector('[role="combobox"]')`);
  await click("[...document.querySelectorAll(\"[role=option]\")].find(e=>e.textContent.trim()===\"拒绝\")");
  await waitFor(`${row("order.list")}.querySelector('[role="combobox"]').textContent.includes("拒绝") && !document.querySelector('[role="listbox"]') && getComputedStyle(document.body).pointerEvents !== 'none'`);
  await click(button("保存接口权限"));
  await waitFor("document.querySelector(\"[role=alert]\")?.textContent.includes(\"revision conflict\")");
  assert.equal(await evaluate(`${button("保存接口权限")}.disabled`), false, "conflict must retain unsaved edits");
  acceptDialog = false;
  for (const navigation of ["forward", "back"]) {
    const before = dialogs;
    await evaluate(`history.${navigation}()`);
    const deadline = Date.now() + 5000;
    while (dialogs === before && Date.now() < deadline) await new Promise(resolve => setTimeout(resolve, 50));
    assert.ok(dialogs > before, `${navigation} must confirm unsaved changes`);
    await waitFor("history.state.idx === 1 && location.search === \"?step=one\"");
  }
  const previousDialogs = dialogs;
  await click("[...document.querySelectorAll(\"[role=tab]\")].find(e=>e.textContent.trim()===\"用户权限预览\")");
  const dialogDeadline = Date.now() + 5000;
  while (dialogs === previousDialogs && Date.now() < dialogDeadline) await new Promise(resolve => setTimeout(resolve, 50));
  assert.ok(dialogs > previousDialogs, "unsaved changes must request confirmation");
  assert.equal(await evaluate("document.querySelector(\"[role=tab][data-state=active]\").textContent.trim()"), "角色授权");
  acceptDialog = true;
  await click(button("刷新"));
  await waitFor("!document.querySelector(\"[role=alert]\")");
  await waitFor("document.body.innerText.includes(\"分页查询订单\")");
  await evaluate("window.businessApiSmoke.failEnvironment = \"staging\"");
  await click("document.querySelector(\"[role=combobox]\")");
  await click("[...document.querySelectorAll(\"[role=option]\")].find(e=>e.textContent.includes(\"staging\"))");
  await waitFor("document.querySelector(\"[role=alert]\")?.textContent.includes(\"scope unavailable\")");
  assert.equal(await evaluate(`${button("保存接口权限")}.disabled`), true, "failed scope load must disable saving");
  assert.equal(await evaluate("document.body.innerText.includes(\"分页查询订单\")"), false, "failed scope load must not retain another scope's editable rows");
  await click("document.querySelector(\"[role=combobox]\")");
  await click("[...document.querySelectorAll(\"[role=option]\")].find(e=>e.textContent.includes(\"production\"))");
  await waitFor("document.body.innerText.includes(\"分页查询订单\") && !document.querySelector(\"[role=alert]\")");
  await click("[...document.querySelectorAll(\"[role=tab]\")].find(e=>e.textContent.trim()===\"用户权限预览\")");
  await click("document.querySelectorAll(\"[role=combobox]\")[1]");
  await click("[...document.querySelectorAll(\"[role=option]\")].find(e=>e.textContent.includes(\"Alice\"))");
  await waitFor("window.businessApiSmoke.previews.includes(\"org/alice\")");
  assert.equal(await evaluate(`${button("保存接口权限")} !== undefined`), false);
  await command("Page.navigate", {url: url + "?catalog=1"});
  await waitFor("document.body.innerText.includes(\"确认重新启用\")");
  await click(button("确认重新启用"));
  await waitFor("window.businessApiSmoke.approvals.length === 1 && !document.body.innerText.includes(\"确认重新启用\")");
  await command("Emulation.setDeviceMetricsOverride", {width: 390, height: 844, deviceScaleFactor: 1, mobile: true});
  assert.ok(await evaluate("document.documentElement.scrollWidth <= window.innerWidth + 1"), "page must not overflow at mobile width");
  const capture = await command("Page.captureScreenshot", {format: "png", captureBeyondViewport: true});
  const screenshot = join(temporary, "business-api-mobile.png");
  await writeFile(screenshot, Buffer.from(capture.data, "base64"));
  console.log(JSON.stringify({passed: ["catalog metadata", "noneditable lifecycle/public rows", "role save payload", "conflict retains edits", "back/forward cancellation", "failed scope isolation", "unsaved navigation guard", "user preview", "review approval", "mobile containment"], screenshot}, null, 2));
} catch (error) {
  if (socket?.readyState === WebSocket.OPEN && sessionId) {
    try { console.error(await evaluate("JSON.stringify({state:window.businessApiSmoke,text:document.body.innerText})")); } catch { /* The page may already be closed. */ }
  }
  throw error;
} finally {
  if (socket?.readyState === WebSocket.OPEN) { try { await command("Browser.close", {}, null); } catch { /* Chrome may have exited. */ } socket.close(); }
  if (chrome && !chrome.killed) chrome.kill();
  if (server) await server.close();
  // Keep the screenshot, but discard the isolated browser profile and build cache.
  await rm(join(temporary, "chrome"), {recursive: true, force: true}).catch(() => undefined);
  await rm(join(temporary, "vite"), {recursive: true, force: true}).catch(() => undefined);
}
