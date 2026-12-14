// X / Twitter: a status page's tweet plus the same author's thread around it (stops at the first
// tweet by someone else). Images are upgraded to name=large; a quoted tweet becomes a blockquote.
;(() => {
  const D = globalThis.__dashbord
  if (!D || D.extractors.some((x) => x.name === 'twitter')) return

  const handleOf = (article) => {
    const a = article.querySelector('[data-testid="User-Name"] a[href^="/"]')
    return a ? a.getAttribute('href').replace(/^\//, '').split('/')[0].toLowerCase() : ''
  }

  const largeImage = (src) => {
    try {
      const u = new URL(src)
      if (u.hostname === 'pbs.twimg.com' && u.pathname.startsWith('/media/')) u.searchParams.set('name', 'large')
      return u.href
    } catch {
      return src
    }
  }

  function tweetHTML(article) {
    const texts = [...article.querySelectorAll('[data-testid="tweetText"]')]
    const parts = []
    if (texts[0]) parts.push('<p>' + D.cleanClone(texts[0]).innerHTML.replace(/\n/g, '<br>') + '</p>')
    const imgs = [...article.querySelectorAll('[data-testid="tweetPhoto"] img')]
    for (const img of imgs) {
      // Photos of a quoted tweet are rendered inside the quote below.
      if (texts[1] && texts[1].closest('[role="link"]')?.contains(img)) continue
      parts.push(`<p><img src="${D.escapeHTML(largeImage(img.src))}" alt="${D.escapeHTML(img.alt || '')}"></p>`)
    }
    for (const v of article.querySelectorAll('video[poster]')) parts.push(`<p><img src="${D.escapeHTML(v.getAttribute('poster'))}" alt="视频"></p>`)
    for (const q of texts.slice(1)) {
      const box = q.closest('[role="link"]')
      const who = box ? (box.querySelector('[data-testid="User-Name"]')?.textContent || '').trim() : ''
      parts.push('<blockquote>' + (who ? `<p><strong>${D.escapeHTML(who)}</strong></p>` : '') + '<p>' + D.cleanClone(q).innerHTML.replace(/\n/g, '<br>') + '</p></blockquote>')
    }
    return parts.join('')
  }

  D.registerExtractor({
    name: 'twitter',
    match: (u) => /(^|\.)(x|twitter)\.com$/.test(u.hostname) && /^\/[^/]+\/status\/\d+/.test(u.pathname),
    extract(doc, u) {
      const id = u.pathname.split('/')[3]
      const articles = [...doc.querySelectorAll('article[data-testid="tweet"]')]
      if (!articles.length) return null
      let main = articles.findIndex((a) => a.querySelector(`a[href*="/status/${id}"] time`))
      if (main < 0) main = 0
      const author = handleOf(articles[main])
      let from = main
      let to = main
      while (from > 0 && handleOf(articles[from - 1]) === author) from--
      while (to + 1 < articles.length && handleOf(articles[to + 1]) === author) to++
      const thread = articles.slice(from, to + 1)
      const html = thread.map(tweetHTML).filter(Boolean).join('<hr>')
      const first = (thread[0].querySelector('[data-testid="tweetText"]')?.textContent || '').replace(/\s+/g, ' ').trim()
      const time = articles[main].querySelector('time')
      const name = (articles[main].querySelector('[data-testid="User-Name"]')?.textContent || '').split('@')[0].trim()
      const img = articles[main].querySelector('[data-testid="tweetPhoto"] img')
      return {
        title: `@${author}: ${first.slice(0, 60)}${first.length > 60 ? '…' : ''}`,
        author: name ? `${name} (@${author})` : '@' + author,
        published_at: time ? time.getAttribute('datetime') || '' : '',
        cover: img ? largeImage(img.src) : '',
        description: first.slice(0, 300),
        extracted_html: html,
      }
    },
  })
})()
