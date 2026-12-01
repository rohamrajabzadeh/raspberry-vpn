import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { fileURLToPath, URL } from "node:url";

// The panel is embedded into the Go binary. Build output goes to
// internal/api/dist, which is served by resberryd.
export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  build: {
    outDir: "../internal/api/dist",
    emptyOutDir: true,
  },
  server: {
    port: 5173,
    // During `vite dev`, proxy API + WebSocket to the running mock backend.
    proxy: {
      "/api": {
        target: "http://localhost:4000",
        changeOrigin: true,
        ws: true,
        // The backend only accepts same-origin WebSockets; present the dev
        // server's requests as coming from the backend's own origin.
        configure: (proxy) => {
          proxy.on("proxyReqWs", (proxyReq) => proxyReq.setHeader("origin", "http://localhost:4000"));
        },
      },
    },
  },
});
