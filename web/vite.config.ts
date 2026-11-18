import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The admin UI is served by the Go binary under the same origin (embedded
// web/dist) and calls /api/* on that origin. In dev, Vite proxies /api to the
// local service so cookies and the CSRF header stay same-origin.
export default defineConfig({
  base: "/",
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
  },
});
