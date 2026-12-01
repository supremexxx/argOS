// Runs the Swift Test Lab app on an iOS simulator against the shipped server. It
// needs macOS with Xcode, Go, OpenSSL and the PostgreSQL server tools.
// ARGOS_IOS_SIMULATOR names a device; the default is an iPhone 17 on the newest
// runtime. The scenarios crash the app on purpose, so macOS may report it.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { deviceScenarios, run } from "./device-scenarios.mjs";

const project = fileURLToPath(new URL("../../sdks/swift/TestLab/ArgosTestLab.xcodeproj", import.meta.url));
const bundle = "test.argos.testlab";
const simctl = (...args) => run("xcrun", ["simctl", ...args]);
let device, app;

function simulator() {
  if (process.env.ARGOS_IOS_SIMULATOR) return process.env.ARGOS_IOS_SIMULATOR;
  const version = runtime => runtime.match(/iOS-(\d+)-(\d+)/)?.slice(1).map(Number) ?? [0, 0];
  const found = Object.entries(JSON.parse(simctl("list", "devices", "available", "--json")).devices)
    .filter(([runtime]) => runtime.includes("SimRuntime.iOS"))
    .sort(([a], [b]) => version(b)[0] - version(a)[0] || version(b)[1] - version(a)[1])
    .flatMap(([, devices]) => devices).find(candidate => candidate.name === "iPhone 17");
  assert.ok(found, "no iPhone 17 simulator; set ARGOS_IOS_SIMULATOR");
  return found.udid;
}

const terminate = () => { try { simctl("terminate", device, bundle); } catch { /* not running */ } };

// Starts one scenario of the app. `result` resolves with the status it prints.
function start(env) {
  const child = spawn("xcrun", ["simctl", "launch", "--console-pty", "--terminate-running-process", device, bundle], {
    env: { ...process.env, ...Object.fromEntries(Object.entries(env).map(([key, value]) => ["SIMCTL_CHILD_" + key, String(value)])) },
    stdio: ["ignore", "pipe", "pipe"]
  });
  let output = "";
  const exited = once(child, "exit");
  const result = new Promise((resolve, reject) => {
    const timer = setTimeout(() => { child.kill(); reject(new Error("no result from the app: " + output)); }, 60000);
    const read = chunk => {
      output += chunk;
      const line = output.match(/ARGOS_RESULT (\{.*\})/);
      if (line) { clearTimeout(timer); resolve(JSON.parse(line[1])); }
    };
    child.stdout.on("data", read);
    child.stderr.on("data", read);
    child.on("exit", () => { clearTimeout(timer); reject(new Error("the app ended without a result: " + output)); });
  });
  result.catch(() => {});
  return { exited, result, output: () => output };
}

deviceScenarios({
  name: "iOS",
  sdk: "argos.swift",
  platform: "ios",
  system: "iOS",
  catalog: {
    "application.id": ["argos.testlab"], "application.platform": ["ios"], "sdk.name": ["argos.swift"],
    "payload.type": ["ArgosTestLab.CheckoutError", "TestLabException"],
    "payload.frames[].file": ["ArgosTestLab/Lab.swift"], "payload.frames[].function": ["checkout()"], "payload.frames[].module": ["ArgosTestLab"],
    "payload.category": ["checkout", "hang"], "payload.source": ["watchdog"],
    "payload.method": ["process_to_first_frame", "display_link", "phys_footprint", "memory_warnings", "process_time"]
  },
  async prepare(work) {
    device = simulator();
    const derived = process.env.ARGOS_IOS_DERIVED_DATA ?? join(work, "derived");
    run("xcodebuild", ["build", "-quiet", "-project", project, "-scheme", "ArgosTestLab", "-destination", "platform=iOS Simulator,id=" + device, "-derivedDataPath", derived]);
    app = join(derived, "Build/Products/Debug-iphonesimulator/ArgosTestLab.app");
    simctl("bootstatus", device, "-b");
  },
  install() {
    try { simctl("uninstall", device, bundle); } catch { /* not installed */ }
    simctl("install", device, app);
  },
  // The simulator shares this machine's loopback address.
  reach() {},
  terminate,
  launch(settings) {
    const running = start(settings);
    return {
      result: running.result,
      async finish() { await running.exited; },
      async kill() { terminate(); await running.exited; },
      // No chance to finish anything: the process is ended by the system.
      async abort() {
        try {
          // The process of this simulator's app, by the job its launchd keeps for it.
          const line = simctl("spawn", device, "launchctl", "list").split("\n").find(text => text.includes("UIKitApplication:" + bundle));
          const pid = Number(line?.trim().split(/\s+/)[0]);
          if (pid > 0) process.kill(pid, "SIGKILL");
        } catch { /* already gone */ }
        await running.exited;
      }
    };
  },
  async crash(settings) {
    const running = start(settings);
    await running.exited;
    assert.ok(!running.output().includes("ARGOS_RESULT"));
    return running.output();
  },
  // Another application in front sends this one to the background.
  background() { simctl("launch", device, "com.apple.Preferences"); },
  foreground() { simctl("launch", device, bundle); },
  queueFiles() {
    const root = join(simctl("get_app_container", device, bundle, "data").trim(), "Library/Application Support/argos");
    return readdirSync(root, { recursive: true, withFileTypes: true }).filter(entry => entry.isFile())
      .map(file => ({ name: file.name, content: readFileSync(join(file.parentPath, file.name)) }));
  },
  checkHandled(payload) {
    assert.equal(payload.type, "ArgosTestLab.CheckoutError");
    assert.deepEqual([payload.frames[0].file, payload.frames[0].function], ["ArgosTestLab/Lab.swift", "checkout()"]);
  },
  // A simulator draws as a device does.
  draw: () => () => {},
  // What each measure must be after a few seconds with one frozen frame.
  measures() {
    const share = method => ({ unit: "%", method, least: 0, most: 100 });
    return {
      "startup.cold": { unit: "ms", method: "process_to_first_frame", least: 1, most: 60000 },
      "frames.slow": { ...share("display_link"), least: 0.01 },
      "frames.frozen": { ...share("display_link"), least: 0.01 },
      "memory.peak": { unit: "bytes", method: "phys_footprint", least: 1e6, most: 4e9 },
      "memory.warnings": { unit: "1", method: "memory_warnings", least: 0, most: 100 },
      "cpu.usage": { unit: "%", method: "process_time", least: 0, most: 2000 }
    };
  },
  // Without a stack, nothing tells two blocks apart: each is its own incident.
  async checkHangs(events, issuesOf) {
    assert.ok(events.every(event => event.payload.threads.length === 0));
    assert.equal(new Set(await issuesOf(events)).size, events.length);
  },
  checkUncaught(payload) {
    assert.equal(payload.type, "TestLabException");
    assert.ok(payload.frames.some(frame => frame.module === "ArgosTestLab" && /^0x[0-9a-f]+$/.test(frame.address)));
  }
});
