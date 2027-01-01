import { createReadStream, stat } from "node:fs";
import { resolve, sep } from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react(), povVideos(process.env.POV_VIDEOS)],
  // Relative base so a built bundle works from a subdirectory or straight off
  // disk, not only from a server root. Note this is why routing is by query
  // parameter rather than path — see src/route.ts.
  base: "./",
  server: {
    proxy: {
      // Mirrors what the Cloudflare Worker does in production: strip /api and
      // forward to the Go server. Same relative URLs work in both, so nothing
      // in the app needs to know where it is running. Point this at a local
      // `go run ./cmd/api` on 8080, or export VITE_API_TARGET to reach a
      // deployed one.
      "/api": {
        target: process.env.VITE_API_TARGET ?? "http://localhost:8080",
        changeOrigin: true,
        rewrite: (p) => p.replace(/^\/api/, ""),
      },
    },
  },
  test: {
    environment: "node",
    include: ["src/**/*.test.ts", "worker/**/*.test.ts", "scripts/**/*.test.mjs"],
  },
});

/**
 * Serves a folder of recorded POV clips at /pov-videos/ for the Rounds tab's
 * preview (ProRounds.tsx), when POV_VIDEOS names it. Dev only, and only when
 * set: a build never sees it.
 *
 * Not vite's own /@fs/ route: on Windows that looks for every path on the
 * drive vite runs from, so clips on another disk answer with the app's HTML.
 * Ranges are answered, because a browser will not seek a video without them.
 */
function povVideos(dir?: string): Plugin {
  return {
    name: "pov-videos",
    apply: "serve",
    configureServer(server) {
      if (!dir) return;
      const root = resolve(dir);
      server.middlewares.use("/pov-videos", (req, res, next) => {
        const file = resolve(root, "." + decodeURIComponent((req.url ?? "").split("?")[0]));
        if (!file.startsWith(root + sep)) {
          res.statusCode = 403;
          res.end();
          return;
        }
        stat(file, (err, st) => {
          if (err || !st.isFile()) return next();
          const m = /^bytes=(\d*)-(\d*)$/.exec(req.headers.range ?? "");
          let start = 0;
          let end = st.size - 1;
          if (m && m[1]) {
            start = Number(m[1]);
            if (m[2]) end = Math.min(Number(m[2]), end);
          } else if (m && m[2]) {
            start = Math.max(0, st.size - Number(m[2]));
          }
          res.statusCode = m ? 206 : 200;
          res.setHeader("Content-Type", "video/mp4");
          res.setHeader("Accept-Ranges", "bytes");
          res.setHeader("Content-Length", String(end - start + 1));
          if (m) res.setHeader("Content-Range", `bytes ${start}-${end}/${st.size}`);
          createReadStream(file, { start, end }).pipe(res);
        });
      });
    },
  };
}
