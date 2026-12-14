// Site extractors (docs/plans/clipper.md §3.1): pull a clean body out of the rendered page for sites
// where server-side readability fails (X threads, WeChat lazy images, Zhihu, GitHub). Classic
// script: content scripts cannot be ES modules. Load order: index.js, the site files, content.js.
;(() => {
  const D = (globalThis.__dashbord = globalThis.__dashbord || {})
  if (D.extractors) return
  D.extractors = []

  /** Registers a site extractor: { name, match(url: URL): boolean, extract(doc, url: URL) }. */
  D.registerExtractor = (x) => D.extractors.push(x)

  D.absURL = (u, base) => {
    try {
      return u ? new URL(u, base || location.href).href : ''
    } catch {
      return ''
    }
  }

  /** Clones el without scripts, buttons and inline styles; links and images become absolute. */
  D.cleanClone = (el, { imgAttrs = ['data-src', 'data-original', 'data-actualsrc'] } = {}) => {
    const box = el.cloneNode(true)
    for (const n of box.querySelectorAll('script,style,noscript,button,svg,iframe,form,input,textarea,select,[aria-hidden="true"]')) n.remove()
    for (const n of box.querySelectorAll('[href]')) n.setAttribute('href', D.absURL(n.getAttribute('href')))
    for (const img of box.querySelectorAll('img')) {
      let src = ''
      for (const a of imgAttrs) if (!src) src = img.getAttribute(a) || ''
      src = src || img.currentSrc || img.getAttribute('src') || ''
      if (!src || src.startsWith('data:')) {
        img.remove()
        continue
      }
      img.setAttribute('src', D.absURL(src))
      img.removeAttribute('srcset')
      img.removeAttribute('loading')
    }
    for (const n of box.querySelectorAll('[style]')) n.removeAttribute('style')
    return box
  }

  D.textOf = (html) => {
    const d = document.createElement('div')
    d.innerHTML = html
    return (d.textContent || '').replace(/\s+/g, ' ').trim()
  }

  const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c])
  D.escapeHTML = esc

  /**
   * Runs the extractor matching url on doc. Returns { adapter, title, author, published_at, cover,
   * description, extracted_html } or null (no match, or too little content: the caller falls back
   * to the whole page and server-side readability).
   */
  D.runSiteExtractor = (doc, href) => {
    let url
    try {
      url = new URL(href)
    } catch {
      return null
    }
    for (const x of D.extractors) {
      if (!x.match(url)) continue
      try {
        const r = x.extract(doc, url)
        if (!r || !r.extracted_html) return null
        const hasMedia = /<(img|video)\b/i.test(r.extracted_html)
        if (D.textOf(r.extracted_html).length < 20 && !hasMedia) return null
        return { adapter: x.name, ...r }
      } catch (e) {
        console.warn('[dashbord] extractor', x.name, 'failed', e)
        return null
      }
    }
    return null
  }
})()
