import fs from "node:fs";
import path from "node:path";
import { defineConfig, type Plugin } from "vite";

function cleanDistPreservingGitkeep(): Plugin {
  return {
    name: "clean-dist-preserving-gitkeep",
    buildStart() {
      const distDir = path.resolve(import.meta.dirname, "dist");
      if (!fs.existsSync(distDir)) return;
      for (const entry of fs.readdirSync(distDir)) {
        if (entry !== ".gitkeep") {
          fs.rmSync(path.join(distDir, entry), { recursive: true, force: true });
        }
      }
    },
  };
}

export default defineConfig({
  plugins: [cleanDistPreservingGitkeep()],
  build: {
    emptyOutDir: false,
  },
  server: {
    // The app loads this address during `mygo dev` (devUrl in mygo.json).
    port: 5173,
    strictPort: true,
    proxy: {
      "/api": "http://127.0.0.1:7335",
    },
    // The development app and the packaged builds are not the page's.
    watch: { ignored: ["**/.mygo/**", "**/build/**"] },
  },
});
