// Correctness rules for the repository's JavaScript. The dashboard is checked by
// its TypeScript compiler.
import js from "@eslint/js";
import globals from "globals";

export default [
  { ignores: ["**/node_modules/**", "**/dist/**", "**/build/**", "dashboard/**", "core/**"] },
  js.configs.recommended,
  {
    files: ["**/*.mjs"],
    languageOptions: { ecmaVersion: 2025, sourceType: "module", globals: { ...globals.node, ...globals.browser } }
  }
];
