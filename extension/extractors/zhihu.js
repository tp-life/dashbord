// Zhihu answers (zhihu.com/question/…/answer/…) and columns (zhuanlan.zhihu.com/p/…): the rich text
// only, with full-size images (data-original / data-actualsrc) and no <noscript> duplicates.
;(() => {
  const D = globalThis.__dashbord
  if (!D || D.extractors.some((x) => x.name === 'zhihu')) return

  const imgAttrs = ['data-original', 'data-actualsrc', 'data-src']

  D.registerExtractor({
    name: 'zhihu',
    match: (u) => (u.hostname === 'www.zhihu.com' && /^\/question\/\d+\/answer\/\d+/.test(u.pathname)) || (u.hostname === 'zhuanlan.zhihu.com' && /^\/p\/\d+/.test(u.pathname)),
    extract(doc, u) {
      const text = (el) => (el?.textContent || '').trim()
      if (u.hostname === 'zhuanlan.zhihu.com') {
        const body = doc.querySelector('.Post-RichTextContainer .RichText') || doc.querySelector('.Post-RichTextContainer')
        if (!body) return null
        return {
          title: text(doc.querySelector('.Post-Title')) || doc.title,
          author: text(doc.querySelector('.AuthorInfo-name')),
          published_at: text(doc.querySelector('.ContentItem-time')).replace(/^(发布于|编辑于)\s*/, ''),
          cover: doc.querySelector('.TitleImage')?.getAttribute('src') || '',
          extracted_html: D.cleanClone(body, { imgAttrs }).innerHTML,
        }
      }
      const id = u.pathname.split('/')[4]
      const answer = doc.querySelector(`.AnswerItem[name="${id}"]`) || doc.querySelector('.Question-mainColumn .AnswerItem')
      const body = answer && (answer.querySelector('.RichContent-inner .RichText') || answer.querySelector('.RichContent-inner'))
      if (!body) return null
      const question = text(doc.querySelector('.QuestionHeader-title'))
      const author = text(answer.querySelector('.AuthorInfo-name'))
      return {
        title: question ? `${question}${author ? ' - ' + author + '的回答' : ''}` : doc.title,
        author,
        published_at: text(answer.querySelector('.ContentItem-time')).replace(/^(发布于|编辑于)\s*/, ''),
        extracted_html: D.cleanClone(body, { imgAttrs }).innerHTML,
      }
    },
  })
})()
