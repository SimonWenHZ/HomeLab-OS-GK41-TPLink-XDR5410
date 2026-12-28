import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    // Project rule: every emitted file keeps a fixed name — no hash, no date, no
    // suffix. The app ships as assets/index.js + assets/index.css (cssCodeSplit is
    // off so the chassis/policy styles do not become separate fixed-name files).
    // Cache busting rides on ?v=<build stamp> (scripts/stamp-entry.mjs), because
    // the server serves /assets/* as max-age=31536000, immutable.
    cssCodeSplit: false,
    rollupOptions: {
      output: {
        inlineDynamicImports: true,
        entryFileNames: "assets/[name].js",
        chunkFileNames: "assets/[name].js",
        assetFileNames: "assets/[name][extname]",
      },
    },
  },
  server: {
    host: "0.0.0.0",
    port: 4180,
  },
  preview: {
    host: "0.0.0.0",
    port: 4180,
  },
});
