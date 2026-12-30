import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const src = (path) => fileURLToPath(new URL(`./src/${path}`, import.meta.url));

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: [
      { find: /^@\//, replacement: src("") },
      { find: "react-style-singleton", replacement: src("lib/style-singleton.ts") }, // 兼容 CSP
    ],
  },
  build: {
    assetsInlineLimit: 0, // CSP 不允许 data: 资源
    chunkSizeWarningLimit: 700,
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: { "/api": { target: "http://127.0.0.1:8090", ws: true } },
  },
});
