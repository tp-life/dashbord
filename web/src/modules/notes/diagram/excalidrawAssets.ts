// Excalidraw loads its fonts (including the Chinese handwriting one) from here instead of a CDN. Must run
// before the library is imported; the files are copied by vite.config.ts.
;(window as any).EXCALIDRAW_ASSET_PATH = '/excalidraw/'
export {}
