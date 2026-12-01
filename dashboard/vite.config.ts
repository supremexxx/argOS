import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// Assets stay external files so that the server can forbid inline code.
export default defineConfig({ plugins: [react()], build: { assetsInlineLimit: 0, modulePreload: { polyfill: false } } });
