// WeChat articles (mp.weixin.qq.com): #js_content with lazy images (data-src) promoted, hidden-style
// tricks removed, the trailing QR / reward widgets dropped.
;(() => {
  const D = globalThis.__dashbord
  if (!D || D.extractors.some((x) => x.name === 'wechat')) return

  D.registerExtractor({
    name: 'wechat',
    match: (u) => u.hostname === 'mp.weixin.qq.com',
    extract(doc) {
      const content = doc.querySelector('#js_content')
      if (!content) return null
      const box = D.cleanClone(content, { imgAttrs: ['data-src', 'data-original'] })
      for (const n of box.querySelectorAll('.qr_code_pc, .reward_area, #js_pc_qr_code, .js_uneditable, mpvoice, mpprofile, .original_primary_card_tips')) n.remove()
      // Code blocks keep their line breaks: WeChat renders each line as <code> inside <pre>.
      for (const pre of box.querySelectorAll('pre')) {
        const lines = [...pre.querySelectorAll('code')]
        if (lines.length > 1) {
          const code = document.createElement('code')
          code.textContent = lines.map((c) => c.textContent).join('\n')
          pre.replaceChildren(code)
        }
      }
      const text = (sel) => (doc.querySelector(sel)?.textContent || '').trim()
      const cover = doc.querySelector('meta[property="og:image"]')?.getAttribute('content') || ''
      return {
        title: text('#activity-name') || doc.title,
        author: text('#js_name') || text('#js_author_name'),
        published_at: text('#publish_time'),
        cover,
        description: doc.querySelector('meta[property="og:description"]')?.getAttribute('content') || '',
        extracted_html: box.innerHTML,
      }
    },
  })
})()
