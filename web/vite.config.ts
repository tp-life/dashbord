import { featuredPlugins } from "./featuredPlugins";
import { cpSync, createReadStream, existsSync, readFileSync, statSync } from "node:fs";
import { join, normalize, relative, resolve } from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// pdf.js needs its CMaps (CJK text), standard fonts, image-decoder wasm and ICC profiles at runtime:
// serve them from node_modules in dev and copy them to dist/pdfjs/ on build (阅读 · 书架 PDF reader).
const PDFJS_DIRS = ["cmaps", "standard_fonts", "wasm", "iccs"];
// Not shipped: the sandbox for scripts in PDF forms (the reader never enables it) and the decoders for
// browsers without WebAssembly.
const PDFJS_SKIP = /quickjs-eval\.|_nowasm_fallback\.js$/;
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
      for (const d of PDFJS_DIRS) cpSync(join(root, d), resolve(__dirname, "dist/pdfjs", d), { recursive: true, filter: (src) => !PDFJS_SKIP.test(src) });
    },
  };
}

const EXCALIDRAW_DIST = resolve(__dirname, "node_modules/@excalidraw/excalidraw/dist/prod");

// Simplified Chinese: every character of GB 2312 (6763 hanzi plus punctuation, kana, full-width forms).
function gb2312(): Set<number> {
  const decoder = new TextDecoder("gb2312");
  const out = new Set<number>();
  for (let hi = 0xa1; hi <= 0xf7; hi++) {
    for (let lo = 0xa1; lo <= 0xfe; lo++) {
      const ch = decoder.decode(new Uint8Array([hi, lo])).codePointAt(0)!;
      if (ch !== 0xfffd && !(ch >= 0xe000 && ch <= 0xf8ff)) out.add(ch);
    }
  }
  return out;
}

const coversAny = (unicodeRange: string, chars: Set<number>) =>
  unicodeRange.split(",").some((r) => {
    const [from, to = from] = r.trim().slice(2).split("-").map((h) => parseInt(h, 16));
    for (let c = from; c <= to; c++) if (chars.has(c)) return true;
    return false;
  });

// Excalidraw's fonts (笔记 · 画板) are served by the app itself; without them the library falls back to a
// public CDN. The build leaves out what this app never or hardly uses:
// - the Chinese handwriting font is 209 files by character range (12.7 MB); only those with GB 2312 characters
//   are kept. The others (rare and traditional hanzi, hangul…) are also removed from the library's font list, so
//   it uses a system font for them instead of asking the CDN.
// - UI translations other than zh-CN (the editor's fixed language) and the built-in English.
// `vite dev` keeps everything.
function excalidrawAssets(): Plugin {
  const fonts = join(EXCALIDRAW_DIST, "fonts");
  const dropped = new Set<string>();
  let slimmed = 0;
  return {
    name: "dashbord-excalidraw-assets",
    configureServer(server) {
      server.middlewares.use("/excalidraw/fonts", (req, res, next) => {
        const file = join(fonts, normalize(decodeURIComponent((req.url || "").split("?")[0])));
        if (!file.startsWith(fonts) || !existsSync(file) || !statSync(file).isFile()) return next();
        createReadStream(file).pipe(res);
      });
    },
    transform(code, id) {
      if (this.environment.mode !== "build" || !id.includes("/@excalidraw/excalidraw/dist/prod/")) return;
      let out = code;
      if (code.includes('"./fonts/Xiaolai/')) {
        const files = new Map([...code.matchAll(/([\w$]+)="\.\/fonts\/(Xiaolai\/[^"]+)"/g)].map((m) => [m[1], m[2]]));
        const keep = gb2312();
        out = out.replace(/\{uri:([\w$]+),descriptors:\{unicodeRange:"([^"]+)"\}\},?/g, (entry, name, range) => {
          const file = files.get(name);
          if (!file || coversAny(range, keep)) return entry;
          dropped.add(file);
          return "";
        });
      }
      out = out.replace(/"\.\/locales\/([\w-]+)\.json":\(\)=>import\("[^"]+"\),?/g, (entry, lang) =>
        ["en", "zh-CN", "percentages"].includes(lang) ? entry : "",
      );
      if (out === code) return;
      slimmed++;
      return { code: out, map: null };
    },
    closeBundle() {
      // Two library files are rewritten; a different count means an upgrade changed their format.
      if (slimmed !== 2 || !dropped.size) this.error("Excalidraw's font or locale list was not found: update excalidrawAssets() in vite.config.ts");
      cpSync(fonts, resolve(__dirname, "dist/excalidraw/fonts"), { recursive: true, filter: (src) => !dropped.has(relative(fonts, src).replaceAll("\\", "/")) });
    },
  };
}

// Mermaid registers the ELK layouts (`flowchart-elk`, `layout: elk`) as a lazy chunk holding elkjs (~1.6 MB).
// The build leaves them out the way mermaid's own tiny build does: such diagrams then fall back to the default
// dagre layout (mermaid logs a warning). `vite dev` keeps them.
function mermaidWithoutElk(): Plugin {
  let stripped = 0;
  return {
    name: "dashbord-mermaid-without-elk",
    transform(code, id) {
      if (this.environment.mode !== "build" || !id.includes("/mermaid/dist/") || !code.includes("...elkLayoutLoaders()")) return;
      stripped++;
      return { code: code.replace("...elkLayoutLoaders()", ""), map: null };
    },
    buildEnd() {
      if (stripped !== 1) this.error("Mermaid's ELK layout registration was not found: update mermaidWithoutElk() in vite.config.ts");
    },
  };
}

// The files Excalidraw's font-subsetting worker imports (their names carry a hash per release).
const excalidrawWorkerFiles = [
  ...readFileSync(join(EXCALIDRAW_DIST, "subset-worker.chunk.js"), "utf8").matchAll(/["']\.\/([\w.-]+\.js)["']/g),
].map((m) => m[1]);

// Allow standalone modules outside web/ (e.g. ../modules/*/web/src, ../packages/*/src) to resolve
// shared bare npm dependencies (@tiptap/*, @excalidraw/*, mermaid, marked, etc.) from web/node_modules.
function resolveFromWebNodeModules(): Plugin {
  const webRoot = resolve(__dirname);
  const webEntry = resolve(__dirname, "src/main.tsx");
  return {
    name: "dashbord-resolve-external-module-deps",
    async resolveId(source, importer, options) {
      if (!importer || importer.startsWith(webRoot)) return null;
      if (source.startsWith(".") || source.startsWith("/") || source.startsWith("\0") || source.startsWith("@workbench-modules/")) {
        return null;
      }
      return this.resolve(source, webEntry, { ...options, skipSelf: true });
    },
  };
}

export default defineConfig({
  plugins: [featuredPlugins(), resolveFromWebNodeModules(), react(), tailwindcss(), pdfjsAssets(), excalidrawAssets(), mermaidWithoutElk()],
  resolve: {
    dedupe: ["react", "react-dom", "lucide-react"],
    alias: [
      // @workbench/shell imports the kernel's Tailwind entry (@workbench/ui/styles.css). src/index.css is a superset of it
      // (same tokens plus flagship styles) and scans every module: a second Tailwind build appended after it re-emits
      // plain utilities such as `.hidden` after our responsive / container-query variants and silently overrides them.
      { find: /^@workbench\/ui\/styles\.css$/, replacement: resolve(__dirname, "src/kernel-styles-stub.css") },
      { find: /^@workbench-modules\/schedule\/(.+)$/, replacement: resolve(__dirname, "../modules/schedule/web/src/$1") },
      { find: "@workbench-modules/schedule", replacement: resolve(__dirname, "../modules/schedule/web/src/index.tsx") },
      { find: /^@workbench-modules\/notes\/(.+)$/, replacement: resolve(__dirname, "../modules/notes/web/src/$1") },
      { find: "@workbench-modules/notes", replacement: resolve(__dirname, "../modules/notes/web/src/index.tsx") },
      { find: /^@workbench-modules\/projects\/(.+)$/, replacement: resolve(__dirname, "../modules/projects/web/src/$1") },
      { find: "@workbench-modules/projects", replacement: resolve(__dirname, "../modules/projects/web/src/index.tsx") },
      { find: /^@workbench-modules\/devtools\/(.+)$/, replacement: resolve(__dirname, "../modules/devtools/web/src/$1") },
      { find: "@workbench-modules/devtools", replacement: resolve(__dirname, "../modules/devtools/web/src/index.tsx") },
      { find: /^@workbench-modules\/github\/(.+)$/, replacement: resolve(__dirname, "../modules/github/web/src/$1") },
      { find: "@workbench-modules/github", replacement: resolve(__dirname, "../modules/github/web/src/index.tsx") },
      { find: /^@workbench-modules\/hot\/(.+)$/, replacement: resolve(__dirname, "../modules/hot/web/src/$1") },
      { find: "@workbench-modules/hot", replacement: resolve(__dirname, "../modules/hot/web/src/index.tsx") },
      { find: /^@workbench-modules\/collect\/(.+)$/, replacement: resolve(__dirname, "../modules/collect/web/src/$1") },
      { find: "@workbench-modules/collect", replacement: resolve(__dirname, "../modules/collect/web/src/index.tsx") },
      { find: /^@workbench-modules\/assets\/(.+)$/, replacement: resolve(__dirname, "../modules/assets/web/src/$1") },
      { find: "@workbench-modules/assets", replacement: resolve(__dirname, "../modules/assets/web/src/index.tsx") },
      { find: /^@workbench-modules\/portfolio\/(.+)$/, replacement: resolve(__dirname, "../modules/portfolio/web/src/$1") },
      { find: "@workbench-modules/portfolio", replacement: resolve(__dirname, "../modules/portfolio/web/src/index.tsx") },
      { find: /^@workbench-modules\/practice\/(.+)$/, replacement: resolve(__dirname, "../modules/practice/web/src/$1") },
      { find: "@workbench-modules/practice", replacement: resolve(__dirname, "../modules/practice/web/src/index.tsx") },
      { find: /^@workbench-modules\/codelab\/(.+)$/, replacement: resolve(__dirname, "../modules/codelab/web/src/$1") },
      { find: "@workbench-modules/codelab", replacement: resolve(__dirname, "../modules/codelab/web/src/index.tsx") },
      { find: /^@workbench-modules\/rss\/(.+)$/, replacement: resolve(__dirname, "../modules/rss/web/src/$1") },
      { find: "@workbench-modules/rss", replacement: resolve(__dirname, "../modules/rss/web/src/index.tsx") },
      { find: /^@workbench-modules\/deploy\/(.+)$/, replacement: resolve(__dirname, "../modules/deploy/web/src/$1") },
      { find: "@workbench-modules/deploy", replacement: resolve(__dirname, "../modules/deploy/web/src/index.tsx") },
      { find: /^@workbench-modules\/frp\/(.+)$/, replacement: resolve(__dirname, "../modules/frp/web/src/$1") },
      { find: "@workbench-modules/frp", replacement: resolve(__dirname, "../modules/frp/web/src/index.tsx") },
      { find: /^@workbench-modules\/remoteaccess\/(.+)$/, replacement: resolve(__dirname, "../modules/remoteaccess/web/src/$1") },
      { find: "@workbench-modules/remoteaccess", replacement: resolve(__dirname, "../modules/remoteaccess/web/src/index.tsx") },
      { find: /^@workbench-modules\/localsvc\/(.+)$/, replacement: resolve(__dirname, "../modules/localsvc/web/src/$1") },
      { find: "@workbench-modules/localsvc", replacement: resolve(__dirname, "../modules/localsvc/web/src/index.tsx") },
      { find: /^@workbench-modules\/warnings\/(.+)$/, replacement: resolve(__dirname, "../modules/warnings/web/src/$1") },
      { find: "@workbench-modules/warnings", replacement: resolve(__dirname, "../modules/warnings/web/src/index.tsx") },
    ],
  },
  server: {
    port: 5173,
    fs: {
      allow: [resolve(__dirname, "..")],
    },
    proxy: {
      "/api": {
        target: "/",
        changeOrigin: true,
        ws: true,
      },
    },
  },
  optimizeDeps: {
    esbuildOptions: {
      target: "es2022",
    },
  },
  build: {
    target: "es2022",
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
          // The block editor (笔记 and the note blocks of other modules) loads only with a note or editor.
          if (/node_modules\/(@tiptap|prosemirror-[\w-]+)\//.test(id)) return "tiptap";
          // Excalidraw subsets fonts in a worker; its code must not share a chunk with the app, which needs a window.
          if (excalidrawWorkerFiles.some((f) => id.endsWith(`/excalidraw/dist/prod/${f}`))) return "excalidraw-subset";
        },
      },
    },
  },
});
