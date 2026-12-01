// Runs the Android Test Lab app on an emulator against the shipped server. It
// needs the Android SDK, a booted emulator, a JDK, Go, OpenSSL and the
// PostgreSQL server tools. ARGOS_ANDROID_SERIAL names one of several emulators;
// ARGOS_GRADLE_OFFLINE=1 forbids Gradle any download.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { deviceScenarios, run } from "./device-scenarios.mjs";

const project = fileURLToPath(new URL("../../sdks/android/", import.meta.url));
const bundle = "test.argos.testlab";
const sdkRoot = process.env.ANDROID_HOME ?? join(homedir(), "Library/Android/sdk");
const studioJdk = "/Applications/Android Studio.app/Contents/jbr/Contents/Home";
const adbPath = join(sdkRoot, "platform-tools/adb");
let serial;

// Only an emulator is ever driven: the scenarios install and erase an app.
function emulator() {
  const running = run(adbPath, ["devices"]).split("\n").map(line => line.split("\t"))
    .filter(([name, state]) => name.startsWith("emulator-") && state === "device").map(([name]) => name);
  const wanted = process.env.ARGOS_ANDROID_SERIAL ?? (running.length === 1 ? running[0] : undefined);
  assert.ok(wanted && running.includes(wanted), "set ARGOS_ANDROID_SERIAL to one of: " + running.join(", "));
  return wanted;
}

const adb = (...args) => run(adbPath, ["-s", serial, ...args], { timeout: 120000 });
// The device shell reads the arguments again.
const quoted = value => "'" + String(value).replaceAll("'", "'\\''") + "'";
const log = (...filter) => adb("logcat", "-d", ...filter);

function start(settings) {
  const id = randomUUID();
  adb("shell", "am", "force-stop", bundle);
  adb("logcat", "-c");
  const extras = Object.entries({ ...settings, ARGOS_RUN: id }).flatMap(([key, value]) => ["--es", key, quoted(value)]);
  // Without `-W`: Android 6 never reports the start of an app that dies at once.
  adb("shell", "am", "start", "-n", bundle + "/.MainActivity", ...extras);
  return id;
}

const crashed = () => {
  const report = log("-s", "AndroidRuntime:E");
  return report.includes("Process: " + bundle) ? report : undefined;
};

async function waitFor(read, what) {
  for (const deadline = Date.now() + 90000; Date.now() < deadline; await delay(300)) {
    const found = read();
    if (found !== undefined) return found;
  }
  assert.fail("no " + what + " from the app: " + log("-s", "ArgosTestLab:I", "AndroidRuntime:E"));
}

const kill = () => { adb("shell", "am", "force-stop", bundle); };

const alive = () => { try { return adb("shell", "pidof", bundle).trim() !== ""; } catch { return false; } };

// Waits for the app to end by itself, then for the system to record it.
async function died(meanwhile = () => {}) {
  await waitFor(() => {
    if (!alive()) return true;
    meanwhile();
  }, "death");
  await delay(3000);
}

deviceScenarios({
  name: "Android",
  sdk: "argos.kotlin",
  platform: "android",
  system: "Android",
  catalog: {
    "application.id": ["argos.testlab"], "application.platform": ["android"], "sdk.name": ["argos.kotlin"],
    "payload.type": [bundle + ".CheckoutError", bundle + ".TestLabException"],
    "payload.frames[].module": [bundle + ".Lab"], "payload.frames[].function": ["checkout"], "payload.frames[].file": ["Lab.kt"],
    "payload.category": ["checkout", "hang", "native", "anr"], "payload.source": ["watchdog", "exit_info"],
    "payload.threads[].id": ["main", "faulting"], "payload.threads[].frames[].module": [bundle + ".Lab", "libc.so"],
    "payload.threads[].frames[].function": ["block"], "payload.threads[].frames[].file": ["Lab.kt"],
    "payload.modules[].name": ["libc.so"], "build_ids": ["hex"],
    "payload.method": ["process_to_first_frame", "frame_metrics", "resident_set", "trim_memory", "process_time"]
  },
  async prepare() {
    serial = emulator();
    const env = { ...process.env, ANDROID_HOME: sdkRoot };
    if (!env.JAVA_HOME && existsSync(studioJdk)) env.JAVA_HOME = studioJdk;
    const offline = process.env.ARGOS_GRADLE_OFFLINE === "1" ? ["--offline"] : [];
    execFileSync(join(project, "gradlew"), [...offline, "--quiet", ":testlab:assembleDebug"], { cwd: project, env, stdio: "pipe", timeout: 600000 });
  },
  install() {
    try { adb("uninstall", bundle); } catch { /* not installed */ }
    adb("install", join(project, "testlab/build/outputs/apk/debug/testlab-debug.apk"));
  },
  // The app's own loopback address leads to this machine.
  reach(port) { adb("reverse", "tcp:" + port, "tcp:" + port); },
  terminate() {
    try { kill(); adb("reverse", "--remove-all"); } catch { /* the emulator is gone */ }
  },
  launch(settings) {
    const id = start(settings);
    let stopped = false;
    const result = waitFor(() => {
      if (stopped) return null;
      const line = log("-s", "ArgosTestLab:I").split("\n").find(text => text.includes("ARGOS_RESULT " + id));
      if (line) return JSON.parse(line.slice(line.indexOf("{")));
      assert.equal(crashed(), undefined, "the app crashed");
    }, "result");
    // A later launch starts a new process.
    const end = async () => { stopped = true; kill(); };
    // `force-stop` ends the process at once, as a kill signal does.
    return { result, finish: end, kill: end, abort: end };
  },
  async crash(settings) {
    start(settings);
    const report = await waitFor(crashed, "crash");
    // The system may still show its dialog for the dead process.
    kill();
    return report;
  },
  // Test images (ATD) draw nothing unless asked; an app reads this when it starts.
  draw() {
    const previous = adb("shell", "getprop", "debug.hwui.drawing_enabled").trim();
    adb("shell", "setprop", "debug.hwui.drawing_enabled", "1");
    return () => adb("shell", "setprop", "debug.hwui.drawing_enabled", quoted(previous));
  },
  // What each measure must be after a few seconds with one frozen frame.
  // Starts and frames are measured from Android 7, warnings before Android 14.
  measures() {
    const version = Number(adb("shell", "getprop", "ro.build.version.sdk").trim());
    const frames = { unit: "%", method: "frame_metrics", least: 0.01, most: 100 };
    return {
      ...(version >= 24 ? {
        "startup.cold": { unit: "ms", method: "process_to_first_frame", least: 1, most: 60000 },
        "frames.slow": frames, "frames.frozen": frames
      } : {}),
      "memory.peak": { unit: "bytes", method: "resident_set", least: 1e6, most: 4e9 },
      ...(version < 34 ? { "memory.warnings": { unit: "1", method: "trim_memory", least: 0, most: 100 } } : {}),
      "cpu.usage": { unit: "%", method: "process_time", least: 0, most: 2000 }
    };
  },
  // Android records why a process died from version 11.
  diagnoses() { return Number(adb("shell", "getprop", "ro.build.version.sdk").trim()) >= 30; },
  async crashNatively(settings) {
    start(settings);
    await died();
  },
  // The system ends an app that leaves an input unanswered, when it shows no dialog.
  async freeze(settings) {
    adb("shell", "settings", "put", "global", "hide_error_dialogs", "1");
    try {
      start(settings);
      await delay(3000);
      await died(() => adb("shell", "input", "tap", "200", "400"));
    } finally {
      adb("shell", "settings", "delete", "global", "hide_error_dialogs");
    }
  },
  async checkHangs(events, issuesOf) {
    const blocked = events.filter(event => event.payload.threads[0].frames.some(frame => frame.function === "block"));
    assert.ok(blocked.length >= 2, "the blocked frame");
    assert.equal(new Set(await issuesOf(blocked)).size, 1, "one incident for the same block");
  },
  async checkSystemReports(native, frozen, issuesOf) {
    // Without names, a native crash is grouped by where its frames sit in the listed
    // libraries. The system does not unwind the managed frames of this provoked crash
    // equally each time, so two crashes may differ there.
    const places = native.map(event => JSON.stringify(event.payload.threads[0].frames.filter(frame => frame.module === "libc.so")));
    const issues = await issuesOf(native);
    for (const [index, place] of places.entries()) {
      for (const [other, otherPlace] of places.entries()) assert.equal(issues[index] === issues[other], place === otherPlace, "one incident for the same places");
    }
    for (const event of native) {
      assert.deepEqual([event.severity, event.payload.source, event.payload.confidence, event.payload.threads[0].id], ["fatal", "exit_info", "high", "faulting"]);
      assert.ok(event.payload.threads[0].frames.some(frame => frame.module === "libc.so" && /^0x[0-9a-f]+$/.test(frame.address)));
      const library = event.payload.modules.find(module => module.name === "libc.so");
      assert.match(library.build_id, /^[0-9a-f]{16,64}$/);
    }
    const [anr] = frozen;
    assert.deepEqual([anr.severity, anr.payload.source, anr.payload.threads[0].id], ["error", "exit_info", "main"]);
    assert.ok(anr.payload.threads[0].frames.some(frame => frame.function === "block" && frame.file === "Lab.kt"));
  },
  background() { adb("shell", "input", "keyevent", "KEYCODE_HOME"); },
  foreground() { adb("shell", "am", "start", "-n", bundle + "/.MainActivity"); },
  queueFiles() {
    const list = path => adb("shell", "run-as", bundle, "ls", path).split(/\s+/).filter(Boolean);
    return list("no_backup/argos").flatMap(queue => list("no_backup/argos/" + queue).map(name => ({
      name,
      content: execFileSync(adbPath, ["-s", serial, "exec-out", "run-as", bundle, "cat", `no_backup/argos/${queue}/${name}`], { maxBuffer: 64 * 1024 * 1024 })
    })));
  },
  checkHandled(payload) {
    assert.equal(payload.type, bundle + ".CheckoutError");
    assert.deepEqual([payload.frames[0].module, payload.frames[0].function, payload.frames[0].file], [bundle + ".Lab", "checkout", "Lab.kt"]);
    assert.ok(payload.frames.length > 1, "the whole stack");
  },
  checkUncaught(payload) {
    assert.equal(payload.type, bundle + ".TestLabException");
    assert.ok(payload.frames.length > 1 && payload.frames.every(frame => frame.module && frame.function));
  }
});
