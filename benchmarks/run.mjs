// Measures what the SDKs cost: the same Test Lab application, started cold many
// times with and without the SDK, on one simulator or emulator. It writes a
// versioned JSON file and a readable report under benchmarks/results/.
//
//   node benchmarks/run.mjs --platform ios|android [--runs 100] [--idle-runs 3]
//        [--idle 60] [--events 1000] [--profile full|minimal] [--output <dir>]
//
// A figure is "measured on" the device it names, never "validated" by it: a
// simulator or an emulator says nothing of the energy of a phone. See README.md.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const run = (command, args, options = {}) =>
  execFileSync(command, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], timeout: 900000, maxBuffer: 64 * 1024 * 1024, ...options });

function parse(argv) {
  const options = { runs: 100, idleRuns: 3, idle: 60, events: 1000, profile: "full", output: join(root, "benchmarks/results") };
  const names = { platform: "platform", runs: "runs", "idle-runs": "idleRuns", idle: "idle", events: "events", profile: "profile", output: "output" };
  for (let index = 0; index < argv.length; index += 2) {
    const name = names[argv[index]?.replace(/^--/, "")];
    assert.ok(name && argv[index + 1] !== undefined, "unknown or incomplete option: " + argv[index]);
    options[name] = ["platform", "profile", "output"].includes(name) ? argv[index + 1] : Number(argv[index + 1]);
  }
  assert.ok(["ios", "android"].includes(options.platform), "--platform ios or android");
  assert.ok(["full", "minimal"].includes(options.profile), "--profile full or minimal");
  return options;
}

// The modules a profile switches on, as the Test Lab reads them.
const profiles = {
  full: {
    ARGOS_PERFORMANCE: "true", ARGOS_NETWORK: "true", ARGOS_TRACES: "true", ARGOS_FLOWS: "true", ARGOS_HANGS: "true",
    ARGOS_DIAGNOSTICS: "true", ARGOS_LIFECYCLE: "true", ARGOS_SELF_DIAGNOSTICS: "true"
  },
  minimal: {}
};

const bundle = "test.argos.testlab";

function ios() {
  const simctl = (...args) => run("xcrun", ["simctl", ...args]);
  const project = join(root, "sdks/swift/TestLab/ArgosTestLab.xcodeproj");
  let device, app, work;
  const found = () => {
    const devices = JSON.parse(simctl("list", "devices", "available", "--json")).devices;
    const version = runtime => runtime.match(/iOS-(\d+)-(\d+)/)?.slice(1).map(Number) ?? [0, 0];
    const choice = Object.entries(devices).filter(([runtime]) => runtime.includes("SimRuntime.iOS"))
      .sort(([a], [b]) => version(b)[0] - version(a)[0] || version(b)[1] - version(a)[1])
      .flatMap(([runtime, list]) => list.map(entry => ({ ...entry, runtime })))
      .find(entry => process.env.ARGOS_IOS_SIMULATOR ? entry.udid === process.env.ARGOS_IOS_SIMULATOR || entry.name === process.env.ARGOS_IOS_SIMULATOR : entry.name === "iPhone 17");
    assert.ok(choice, "no simulator; set ARGOS_IOS_SIMULATOR");
    return choice;
  };
  return {
    async prepare() {
      const choice = found();
      device = choice.udid;
      work = mkdtempSync("/tmp/argos-bench-");
      const derived = process.env.ARGOS_IOS_DERIVED_DATA ?? join(work, "derived");
      // A Release build, as a user's is.
      run("xcodebuild", ["build", "-quiet", "-project", project, "-scheme", "ArgosTestLab", "-configuration", "Release",
        "-destination", "platform=iOS Simulator,id=" + device, "-derivedDataPath", derived]);
      app = join(derived, "Build/Products/Release-iphonesimulator/ArgosTestLab.app");
      simctl("bootstatus", device, "-b");
      try { simctl("uninstall", device, bundle); } catch { /* not installed */ }
      simctl("install", device, app);
      return {
        kind: "simulator", name: choice.name, system: "iOS " + choice.runtime.match(/iOS-(\d+)-(\d+)/).slice(1).join("."),
        architecture: "arm64", build: "Release",
        host: { model: run("sysctl", ["-n", "hw.model"]).trim(), cpu: run("sysctl", ["-n", "machdep.cpu.brand_string"]).trim(), system: "macOS " + run("sw_vers", ["-productVersion"]).trim() }
      };
    },
    async launch(settings) {
      const child = spawn("xcrun", ["simctl", "launch", "--console-pty", "--terminate-running-process", device, bundle], {
        env: { ...process.env, ...Object.fromEntries(Object.entries(settings).map(([key, value]) => ["SIMCTL_CHILD_" + key, String(value)])) },
        stdio: ["ignore", "pipe", "pipe"]
      });
      let output = "";
      const exited = once(child, "exit");
      const timer = setTimeout(() => child.kill(), 240000);
      for (const stream of [child.stdout, child.stderr]) stream.on("data", chunk => { output += chunk; });
      await exited;
      clearTimeout(timer);
      const line = output.match(/ARGOS_BENCH (\{.*\})/);
      assert.ok(line, "no result from the app: " + output);
      return JSON.parse(line[1]);
    },
    async finish() {
      try { simctl("terminate", device, bundle); } catch { /* not running */ }
      if (work) rmSync(work, { recursive: true, force: true });
    }
  };
}

function android() {
  const sdkRoot = process.env.ANDROID_HOME ?? join(homedir(), "Library/Android/sdk");
  const studioJdk = "/Applications/Android Studio.app/Contents/jbr/Contents/Home";
  const adbPath = join(sdkRoot, "platform-tools/adb");
  const project = join(root, "sdks/android");
  let serial, previousDrawing;
  const adb = (...args) => run(adbPath, ["-s", serial, ...args], { timeout: 120000 });
  const quoted = value => "'" + String(value).replaceAll("'", "'\\''") + "'";
  const property = name => adb("shell", "getprop", name).trim();
  return {
    async prepare() {
      const running = run(adbPath, ["devices"]).split("\n").map(line => line.split("\t")).filter(([name, state]) => name.startsWith("emulator-") && state === "device").map(([name]) => name);
      serial = process.env.ARGOS_ANDROID_SERIAL ?? (running.length === 1 ? running[0] : undefined);
      assert.ok(serial && running.includes(serial), "set ARGOS_ANDROID_SERIAL to one of: " + running.join(", "));
      const env = { ...process.env, ANDROID_HOME: sdkRoot };
      if (!env.JAVA_HOME && existsSync(studioJdk)) env.JAVA_HOME = studioJdk;
      const offline = process.env.ARGOS_GRADLE_OFFLINE === "1" ? ["--offline"] : [];
      execFileSync(join(project, "gradlew"), [...offline, "--quiet", ":testlab:assembleBenchmark"], { cwd: project, env, stdio: "pipe", timeout: 900000 });
      try { adb("uninstall", bundle); } catch { /* not installed */ }
      adb("install", join(project, "testlab/build/outputs/apk/benchmark/testlab-benchmark.apk"));
      // Test images draw nothing unless asked.
      previousDrawing = property("debug.hwui.drawing_enabled");
      adb("shell", "setprop", "debug.hwui.drawing_enabled", "1");
      return {
        kind: "emulator", name: property("ro.boot.qemu.avd_name") || property("ro.product.model"),
        system: "Android " + property("ro.build.version.release") + " (API " + property("ro.build.version.sdk") + ")",
        architecture: property("ro.product.cpu.abi"), build: "benchmark (not debuggable, not shrunk)",
        host: { model: run("sysctl", ["-n", "hw.model"]).trim(), cpu: run("sysctl", ["-n", "machdep.cpu.brand_string"]).trim(), system: "macOS " + run("sw_vers", ["-productVersion"]).trim() }
      };
    },
    async launch(settings) {
      const id = randomUUID();
      adb("shell", "am", "force-stop", bundle);
      adb("logcat", "-c");
      const extras = Object.entries({ ...settings, ARGOS_RUN: id }).flatMap(([key, value]) => ["--es", key, quoted(value)]);
      adb("shell", "am", "start", "-n", bundle + "/.BenchActivity", ...extras);
      for (const deadline = Date.now() + 240000; Date.now() < deadline; await delay(250)) {
        const line = adb("logcat", "-d", "-s", "ArgosTestLab:I").split("\n").find(text => text.includes("ARGOS_BENCH " + id));
        if (line) return JSON.parse(line.slice(line.indexOf("{")));
      }
      assert.fail("no result from the app");
    },
    async finish() {
      try {
        adb("shell", "am", "force-stop", bundle);
        adb("shell", "setprop", "debug.hwui.drawing_enabled", quoted(previousDrawing));
      } catch { /* the emulator is gone */ }
    }
  };
}

// Nearest-rank percentile of a list of numbers.
export function percentile(values, share) {
  assert.ok(values.length > 0, "no value");
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil(share * sorted.length) - 1)];
}

export function summarize(values) {
  const present = values.filter(value => typeof value === "number" && Number.isFinite(value));
  if (present.length === 0) return undefined;
  return { n: present.length, min: Math.min(...present), p50: percentile(present, 0.5), p95: percentile(present, 0.95), max: Math.max(...present) };
}

const figures = [
  ["startupMs", "start to first frame", "ms"],
  ["initMs", "client creation and start", "ms"],
  ["footprintStartBytes", "memory after the start", "MiB"],
  ["footprintLoadedPeakBytes", "memory after the events, before collection", "MiB"],
  ["footprintLoadedBytes", "memory after the events", "MiB"],
  ["captureMicrosP50", "one capture, median", "µs"],
  ["captureMicrosP95", "one capture, 95th percentile", "µs"],
  ["idleCpuPercent", "processor at rest", "% of a core"]
];

export function summarizeRuns(samples) {
  const result = {};
  for (const mode of ["off", "on"]) {
    result[mode] = {};
    for (const [name] of figures) {
      const summary = summarize((samples[mode] ?? []).map(sample => sample[name]));
      if (summary) result[mode][name] = summary;
    }
  }
  return result;
}

const mebibytes = bytes => bytes / 1048576;
const shown = (name, value) => (name.endsWith("Bytes") ? mebibytes(value) : value).toFixed(name.endsWith("Percent") ? 3 : 2);

export function report(result) {
  const lines = [
    `# Cost of the SDK, ${result.platform}`, "",
    `Measured on ${result.device.name}, ${result.device.system}, ${result.device.architecture}, ${result.device.kind}, ` +
      `build ${result.device.build}; host ${result.device.host.model} (${result.device.host.cpu}), ${result.device.host.system}.`,
    `SDK at commit ${result.commit}, profile \`${result.profile}\` (${Object.keys(profiles[result.profile]).join(", ") || "no module"}), ` +
      `${result.runs} cold launches each, ${result.idleRuns} runs of ${result.idle} s at rest, ${result.events} events loaded, on ${result.date}.`,
    "", "An emulator or a simulator measures time and memory of the machine it runs on; it says nothing of energy, and its figures are not those of a phone.", "",
    "| Figure | Without | With | With, minus without |", "|---|---|---|---|"
  ];
  for (const [name, label, unit] of figures) {
    for (const [key, quantile] of [["p50", "median"], ["p95", "P95"]]) {
      const off = result.summary.off[name], on = result.summary.on[name];
      if (!on && !off) continue;
      if (name === "idleCpuPercent" && key === "p95") continue;
      if (name.startsWith("capture") && key === "p95") continue;
      const delta = on && off ? shown(name, on[key] - off[key]) : "";
      lines.push(`| ${label}, ${quantile} (${unit}) | ${off ? shown(name, off[key]) : ""} | ${on ? shown(name, on[key]) : ""} | ${delta} |`);
    }
  }
  return lines.join("\n") + "\n";
}

async function main() {
  const options = parse(process.argv.slice(2));
  const platform = options.platform === "ios" ? ios() : android();
  const device = await platform.prepare();
  const base = {
    ARGOS_ENDPOINT: "https://localhost:9", ARGOS_KEY: "argos_ingest_bench", ARGOS_SCENARIO: "bench",
    ARGOS_BENCH_EVENTS: options.events, ...profiles[options.profile]
  };
  const samples = { off: [], on: [] };
  const launch = (mode, extra = {}) => platform.launch({ ...base, ...(mode === "off" ? { ARGOS_SDK: "off" } : {}), ...extra });
  try {
    // The first starts of an installed app are slower than the ones after.
    for (const mode of ["off", "on"]) for (let index = 0; index < 2; index++) await launch(mode);
    // Interleaved, so that the machine's drift touches both alike.
    for (let index = 0; index < options.runs; index++) {
      for (const mode of index % 2 === 0 ? ["off", "on"] : ["on", "off"]) samples[mode].push(await launch(mode));
      if ((index + 1) % 10 === 0) console.error(`${index + 1}/${options.runs} cold launches`);
    }
    const idle = { off: [], on: [] };
    for (let index = 0; index < options.idleRuns; index++) {
      for (const mode of ["off", "on"]) {
        console.error(`rest ${index + 1}/${options.idleRuns}, ${mode}`);
        idle[mode].push((await launch(mode, { ARGOS_IDLE: options.idle, ARGOS_BENCH_EVENTS: 0 })).idleCpuPercent);
      }
    }
    for (const mode of ["off", "on"]) for (const value of idle[mode]) samples[mode].push({ idleCpuPercent: value });
  } finally {
    await platform.finish();
  }
  const commit = run("git", ["rev-parse", "--short", "HEAD"], { cwd: root }).trim();
  const dirty = run("git", ["status", "--porcelain", "--", "sdks", "benchmarks", "protocol"], { cwd: root }).trim() !== "";
  const result = {
    version: 1, platform: options.platform, date: new Date().toISOString().slice(0, 10), commit: commit + (dirty ? "+changes" : ""),
    profile: options.profile, runs: options.runs, idleRuns: options.idleRuns, idle: options.idle, events: options.events, device,
    summary: summarizeRuns(samples)
  };
  mkdirSync(options.output, { recursive: true });
  const name = `${options.platform}-${device.name.toLowerCase().replace(/[^a-z0-9]+/g, "-")}-${options.profile}-${result.date}`;
  writeFileSync(join(options.output, name + ".json"), JSON.stringify(result, null, 2) + "\n");
  writeFileSync(join(options.output, name + ".md"), report(result));
  console.log(report(result));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) await main();
