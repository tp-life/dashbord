// GitHub issues / pull requests / discussions: the title, the opening post and the accepted answer
// (discussions), keeping language-* classes on code blocks; sidebars and timeline noise are left out.
;(() => {
  const D = globalThis.__dashbord
  if (!D || D.extractors.some((x) => x.name === 'github')) return

  const bodySel = '.comment-body, [data-testid="markdown-body"] .markdown-body, [data-testid="markdown-body"], .markdown-body'

  function section(el, label) {
    const box = D.cleanClone(el)
    // GitHub wraps highlighted code in <div class="highlight highlight-source-go"><pre>…: carry the
    // language over to a <code class="language-go"> so the server keeps it.
    for (const wrap of box.querySelectorAll('div[class*="highlight-source-"]')) {
      const lang = (wrap.className.match(/highlight-source-([\w-]+)/) || [])[1]
      const pre = wrap.querySelector('pre')
      if (!pre || !lang) continue
      const code = document.createElement('code')
      code.className = 'language-' + lang
      code.textContent = pre.textContent
      const p = document.createElement('pre')
      p.append(code)
      wrap.replaceWith(p)
    }
    return (label ? `<h2>${D.escapeHTML(label)}</h2>` : '') + box.innerHTML
  }

  D.registerExtractor({
    name: 'github',
    match: (u) => u.hostname === 'github.com' && /^\/[^/]+\/[^/]+\/(issues|pull|discussions)\/\d+/.test(u.pathname),
    extract(doc) {
      const title = (doc.querySelector('[data-testid="issue-title"], .js-issue-title, bdi.markdown-title, h1 .markdown-title')?.textContent || doc.title).trim()
      const bodies = [...doc.querySelectorAll(bodySel)].filter((el) => !el.parentElement?.closest(bodySel))
      if (!bodies.length) return null
      let html = section(bodies[0])
      const answer = doc.querySelector('.discussion-timeline .timeline-comment--chosen-answer, [aria-label="Marked as answer"]')
      const answerBody = answer && (answer.closest('.timeline-comment, [data-testid="answer"]') || answer).querySelector(bodySel)
      if (answerBody && answerBody !== bodies[0]) html += section(answerBody, '已采纳的回答')
      const author = (doc.querySelector('.timeline-comment-header .author, [data-testid="issue-body-header-author"]')?.textContent || '').trim()
      return { title, author, extracted_html: html }
    },
  })
})()
