// What the SDKs weigh before an application's own build removes what it does not
// use: the object code of the Swift library for an iOS device, and the dex code
// of the Android library, unshrunk. Run: node benchmarks/size.mjs [--output <dir>]
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const run = (command, args, options = {}) => execFileSync(command, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], timeout: 900000, ...options });
const output = process.argv[2] === "--output" ? process.argv[3] : join(root, "benchmarks/results");

function swiftSize() {
  const work = mkdtempSync("/tmp/argos-size-");
  try {
    // Without the coverage instrumentation that a scheme adds.
    run("xcodebuild", ["build", "-quiet", "-scheme", "Argos", "-configuration", "Release", "-destination", "generic/platform=iOS", "-derivedDataPath", work,
      "CODE_SIGNING_ALLOWED=NO", "CLANG_COVERAGE_MAPPING=NO", "CLANG_ENABLE_CODE_COVERAGE=NO", "SWIFT_ENABLE_CODE_COVERAGE=NO"], { cwd: join(root, "sdks/swift") });
    const object = join(work, "Build/Products/Release-iphoneos/Argos.o");
    const total = Number(run("xcrun", ["size", "-m", object]).match(/^total (\d+)$/m)?.[1]);
    assert.ok(total > 0, "no size read");
    return { what: "object code of the Swift library (segments __TEXT and __DATA), arm64, Release, for an iOS device, before the app's linker removes what it does not use", bytes: total, objectFileBytes: statSync(object).size };
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

function androidSize() {
  const sdk = process.env.ANDROID_HOME ?? join(homedir(), "Library/Android/sdk");
  const studio = "/Applications/Android Studio.app/Contents/jbr/Contents/Home";
  const env = { ...process.env, ANDROID_HOME: sdk, ...(!process.env.JAVA_HOME && existsSync(studio) ? { JAVA_HOME: studio } : {}) };
  const offline = process.env.ARGOS_GRADLE_OFFLINE === "1" ? ["--offline"] : [];
  const project = join(root, "sdks/android");
  run(join(project, "gradlew"), [...offline, "--quiet", ":argos:assembleRelease"], { cwd: project, env });
  const aar = join(project, "argos/build/outputs/aar/argos-release.aar");
  const work = mkdtempSync("/tmp/argos-size-");
  try {
    run("unzip", ["-q", aar, "classes.jar", "-d", work]);
    const tools = readdirSync(join(sdk, "build-tools")).sort().at(-1);
    const platform = readdirSync(join(sdk, "platforms")).sort().at(-1);
    run(join(sdk, "build-tools", tools, "d8"), ["--release", "--min-api", "23", "--lib", join(sdk, "platforms", platform, "android.jar"), "--output", work, join(work, "classes.jar")]);
    const dex = readdirSync(work).filter(name => name.endsWith(".dex")).reduce((sum, name) => sum + statSync(join(work, name)).size, 0);
    return { what: "dex code of the Android library, unshrunk, minimum API 23; the app's own shrinking removes what it does not use", bytes: dex, archiveBytes: statSync(aar).size };
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

const result = {
  version: 1, date: new Date().toISOString().slice(0, 10),
  commit: run("git", ["rev-parse", "--short", "HEAD"], { cwd: root }).trim() + (run("git", ["status", "--porcelain", "--", "sdks", "benchmarks", "protocol"], { cwd: root }).trim() ? "+changes" : ""),
  swift: swiftSize(), android: androidSize()
};
mkdirSync(output, { recursive: true });
writeFileSync(join(output, `size-${result.date}.json`), JSON.stringify(result, null, 2) + "\n");
console.log(JSON.stringify(result, null, 2));
