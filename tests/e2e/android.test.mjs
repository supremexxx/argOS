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

deviceScenarios({
  name: "Android",
  sdk: "argos.kotlin",
  platform: "android",
  system: "Android",
  catalog: {
    "application.id": ["argos.testlab"], "application.platform": ["android"], "sdk.name": ["argos.kotlin"],
    "payload.type": [bundle + ".CheckoutError", bundle + ".TestLabException"],
    "payload.frames[].module": [bundle + ".Lab"], "payload.frames[].function": ["checkout"], "payload.frames[].file": ["Lab.kt"],
    "payload.category": ["checkout"]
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
    const result = waitFor(() => {
      const line = log("-s", "ArgosTestLab:I").split("\n").find(text => text.includes("ARGOS_RESULT " + id));
      if (line) return JSON.parse(line.slice(line.indexOf("{")));
      assert.equal(crashed(), undefined, "the app crashed");
    }, "result");
    // A later launch starts a new process.
    return { result, async finish() { kill(); }, async kill() { kill(); } };
  },
  async crash(settings) {
    start(settings);
    const report = await waitFor(crashed, "crash");
    // The system may still show its dialog for the dead process.
    kill();
    return report;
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
