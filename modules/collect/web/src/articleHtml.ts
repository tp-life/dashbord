import DOMPurify from 'dompurify'

const EMBED_SRC = /^https:\/\/(www\.youtube(-nocookie)?\.com\/embed\/|player\.bilibili\.com\/|player\.vimeo\.com\/video\/)/

/** Sanitizes article HTML and adapts it for reading: no referrer on images (hotlink protection),
 * lazy images, links open in a new tab, only known video embeds. */
export function articleFragment(html: string): DocumentFragment {
  const frag = DOMPurify.sanitize(html, {
    ADD_TAGS: ['iframe'],
    ADD_ATTR: ['allowfullscreen', 'frameborder', 'target'],
    RETURN_DOM_FRAGMENT: true,
  }) as unknown as DocumentFragment
  frag.querySelectorAll('img').forEach((img) => {
    img.setAttribute('referrerpolicy', 'no-referrer')
    img.setAttribute('loading', 'lazy')
    img.removeAttribute('width')
    img.removeAttribute('height')
  })
  frag.querySelectorAll('a[href]').forEach((a) => {
    if (!a.getAttribute('href')!.startsWith('#')) {
      a.setAttribute('target', '_blank')
      a.setAttribute('rel', 'noopener noreferrer')
    }
  })
  frag.querySelectorAll('iframe').forEach((f) => {
    if (!EMBED_SRC.test(f.getAttribute('src') || '')) f.remove()
    else {
      f.setAttribute('referrerpolicy', 'no-referrer')
      f.setAttribute('sandbox', 'allow-scripts allow-same-origin allow-presentation')
      f.className = 'rss-embed'
    }
  })
  return frag
}
