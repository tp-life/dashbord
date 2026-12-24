// Typings for foliate-js overlayer (see VENDOR.md).
type Rects = DOMRectList | DOMRect[]
export class Overlayer {
  static highlight(rects: Rects, options?: { color?: string }): SVGElement
  static underline(rects: Rects, options?: { color?: string; width?: number; writingMode?: string }): SVGElement
  static squiggly(rects: Rects, options?: { color?: string; width?: number; writingMode?: string }): SVGElement
  static outline(rects: Rects, options?: { color?: string; width?: number; radius?: number }): SVGElement
}
