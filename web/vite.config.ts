import { cpSync, createReadStream, existsSync, statSync } from "node:fs";
import { join, normalize, resolve } from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// pdf.js needs its CMaps (CJK text), standard fonts, image-decoder wasm and ICC profiles at runtime:
// serve them from node_modules in dev and copy them to dist/pdfjs/ on build (阅读 · 书架 PDF reader).
const PDFJS_DIRS = ["cmaps", "standard_fonts", "wasm", "iccs"];
function pdfjsAssets(): Plugin {
  const root = resolve(__dirname, "node_modules/pdfjs-dist");
  return {
    name: "dashbord-pdfjs-assets",
    configureServer(server) {
      server.middlewares.use("/pdfjs", (req, res, next) => {
        const rel = normalize(decodeURIComponent((req.url || "").split("?")[0])).replace(/^(\.\.[/\\])+/, "");
        const file = join(root, rel);
        if (!file.startsWith(root) || !PDFJS_DIRS.some((d) => file.startsWith(join(root, d))) || !existsSync(file) || !statSync(file).isFile()) return next();
        createReadStream(file).pipe(res);
      });
    },
    closeBundle() {
      for (const d of PDFJS_DIRS) cpSync(join(root, d), resolve(__dirname, "dist/pdfjs", d), { recursive: true });
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), pdfjsAssets()],
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: "/",
        changeOrigin: true,
        ws: true,
      },
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    // pdf.js is a single ~500 kB library module that only loads when a PDF is opened; it cannot be split further.
    chunkSizeWarningLimit: 520,
    rollupOptions: {
      output: {
        // React rarely changes between releases: its own chunk stays cached across app rebuilds.
        manualChunks(id) {
          if (/node_modules\/(react|react-dom|scheduler)\//.test(id)) return "react-vendor";
          if (/node_modules\/lucide-react\//.test(id)) return "icons";
          if (/node_modules\/(@antv\/x6|@dagrejs\/)/.test(id)) return "diagram-x6-vendor";
          if (/node_modules\/(mermaid|cytoscape|dagre|elkjs|khroma|stylis)\//.test(id)) return "mermaid-vendor";
        },
      },
    },
  },
});
