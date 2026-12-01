// Bundles the browser SDK. The schema validators are generated as source, so the
// bundle evaluates no code at run time and works under a strict content policy.
import { build } from "esbuild";
import { fileURLToPath, pathToFileURL } from "node:url";
import standalone from "ajv/dist/standalone/index.js";
import { _ } from "ajv/dist/2020.js";
import { createAjv, validatorRefs } from "../../protocol/contracts/v1/schema-compiler.mjs";

const contracts = fileURLToPath(new URL("../../protocol/contracts/v1/", import.meta.url));

function validatorSource() {
  const ajv = createAjv({ code: { source: true, esm: true, formats: _`formats` } });
  const code = (standalone.default ?? standalone)(ajv, validatorRefs);
  return `import { fullFormats } from "ajv-formats/dist/formats.js";
import { customFormats } from "./formats.mjs";
const formats = { ...fullFormats, ...customFormats };
${code}`;
}

const validators = {
  name: "argos-validators",
  setup(bundle) {
    bundle.onLoad({ filter: /[\\/]contracts[\\/]v1[\\/]validators\.mjs$/ }, () => ({ contents: validatorSource(), loader: "js", resolveDir: contracts }));
  }
};

export async function buildBrowserSdk({ outfile, write = true } = {}) {
  const result = await build({
    entryPoints: [fileURLToPath(new URL("./browser.mjs", import.meta.url))],
    outfile: outfile ?? fileURLToPath(new URL("./dist/argos.browser.mjs", import.meta.url)),
    bundle: true, platform: "browser", format: "esm", target: "es2022", minify: true, plugins: [validators], write, logLevel: "silent", metafile: true
  });
  return result;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { metafile } = await buildBrowserSdk();
  for (const [file, output] of Object.entries(metafile.outputs)) console.log(`${file}: ${output.bytes} bytes`);
}
