// Dashbord: PDFs are rendered by our own pdfjs-dist viewer (web/src/modules/rss/books/PdfView.tsx),
// so foliate's PDF adapter (which bundles a second copy of pdf.js) is replaced by this stub.
export const makePDF = async () => {
    throw new Error('PDF is handled by the Dashbord PDF viewer')
}
