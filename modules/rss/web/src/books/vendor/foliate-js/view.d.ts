// Typings for the parts of foliate-js the book reader uses (see VENDOR.md).
export interface FoliateTocItem {
  label: string
  href: string
  subitems?: FoliateTocItem[]
}
export interface FoliateBook {
  metadata?: { title?: unknown; author?: unknown; language?: string | string[]; publisher?: unknown }
  toc?: FoliateTocItem[]
  sections: { createDocument?: () => Promise<Document>; linear?: string }[]
  dir?: string
  transformTarget?: EventTarget
  getCover?: () => Promise<Blob | null>
  rendition?: { layout?: string }
}
export function makeBook(file: File | string): Promise<FoliateBook>
export class View extends HTMLElement {
  book: FoliateBook
  renderer: HTMLElement & {
    setStyles?: (css: string) => void
    next: () => Promise<void>
    prev: () => Promise<void>
    getContents: () => { doc: Document; index: number; overlayer?: unknown }[]
  }
  lastLocation: any
  open(book: FoliateBook | File): Promise<void>
  close(): void
  init(opts: { lastLocation?: string; showTextStart?: boolean }): Promise<void>
  goTo(target: string | number): Promise<unknown>
  goToFraction(f: number): Promise<void>
  next(): Promise<void>
  prev(): Promise<void>
  goLeft(): Promise<void>
  goRight(): Promise<void>
  getCFI(index: number, range?: Range): string
  getSectionFractions(): number[]
  getProgressOf(index: number, range: Range): { tocItem?: { label?: string }; pageItem?: { label?: string } }
  addAnnotation(a: { value: string }, remove?: boolean): Promise<unknown>
  deleteAnnotation(a: { value: string }): Promise<unknown>
  search(opts: { query: string; matchCase?: boolean; matchDiacritics?: boolean; matchWholeWords?: boolean }): AsyncGenerator<any>
  clearSearch(): void
  deselect(): void
}
