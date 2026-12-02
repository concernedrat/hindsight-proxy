import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The UI is served by the proxy under /_/ (see internal/web).
export default defineConfig({
  base: "/_/",
  plugins: [react()],
  build: {
    outDir: "../internal/web/dist",
    emptyOutDir: true,
    chunkSizeWarningLimit: 700,
    rollupOptions: {
      output: {
        manualChunks: (id) => {
          if (id.includes("@fluentui")) return "fluent";
          if (id.includes("node_modules")) return "vendor";
        },
      },
    },
  },
  server: { proxy: { "/_/api": "http://127.0.0.1:8787" } },
});
