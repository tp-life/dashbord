# foliate-js (vendored)

- Source: https://github.com/johnfactotum/foliate-js @ 78914aef4466eb960965702401634c2cb348e9b1 (2026-05-01)
- License: MIT (see LICENSE)
- Used for: EPUB (plus MOBI / AZW3 / FB2 / CBZ, which foliate supports for free) rendering, CFI, highlights overlay, search, TOC.
- Local changes: `pdf.js` is a stub (PDFs use pdfjs-dist in `modules/rss/books/PdfView.tsx`); `ui/`, `reader.*`, `opds.js`, `dict.js`, `footnotes.js`, `quote-image.js`, tests and `vendor/pdfjs` are not copied. Every other file is unmodified.
- Security: EPUB sections run in same-origin iframes (`sandbox="allow-same-origin allow-scripts"`). Our reader sanitizes every (X)HTML / SVG resource in the `book.transformTarget` `data` event (scripts, event handlers, `javascript:` URLs and frames removed) and injects a `script-src 'none'` CSP meta tag. Do not load books without that hook.
