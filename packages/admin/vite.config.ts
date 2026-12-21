import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  // Relative asset URLs, like the site's build: see src/route.ts.
  base: "./",
  server: {
    // Fixed, because the API is told this origin (ADMIN_ORIGIN) and refuses
    // admin requests from any other: a vite that drifted to 5181 because
    // 5180 was busy would be refused with nothing obvious to say why.
    port: 5180,
    strictPort: true,
    proxy: {
      // What the Worker does in production: strip /api and forward to the
      // Go server. Locally there is no Cloudflare Access, so the API stands
      // in an address of your choosing for it (ADMIN_DEV_EMAIL).
      "/api": {
        target: process.env.VITE_API_TARGET ?? "http://localhost:8080",
        changeOrigin: true,
        rewrite: (p) => p.replace(/^\/api/, ""),
      },
    },
  },
  test: {
    environment: "node",
    include: ["src/**/*.test.ts", "worker/**/*.test.ts"],
  },
});
