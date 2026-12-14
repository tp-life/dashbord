// Video on the page (docs/plans/clipper.md §3.4): the side panel's 视频 tab asks for the current
// time, a frame of the playing video and the subtitles the page itself can see (B 站 with the
// user's login, YouTube caption tracks), to record time points and send the video to 视频学习.
// Classic script, injected with the others; everything is read only when the panel asks.
;(() => {
  const D = (globalThis.__dashbord = globalThis.__dashbord || {})
  if (D.mediaLoaded) return
  D.mediaLoaded = true

  const MAX_FRAME_W = 1280

  /** The video the user most likely means: playing first, then the largest visible one. */
  function mainVideo() {
    const vids = [...document.querySelectorAll('video')].filter((v) => v.readyState > 0 || v.currentSrc)
    if (!vids.length) return null
    const area = (v) => {
      const r = v.getBoundingClientRect()
      return Math.max(0, r.width) * Math.max(0, r.height)
    }
    vids.sort((a, b) => Number(!b.paused) - Number(!a.paused) || area(b) - area(a))
    return vids[0]
  }

  function platformRef() {
    const h = location.hostname.replace(/^(www|m)\./, '')
    if (h === 'bilibili.com') {
      const m = location.pathname.match(/\/video\/(BV[0-9A-Za-z]{10})/)
      if (m) return { platform: 'bilibili', id: m[1], page: Number(new URLSearchParams(location.search).get('p')) || 1 }
    }
    if (h === 'youtube.com' || h === 'music.youtube.com') {
      const v = new URLSearchParams(location.search).get('v') || (location.pathname.match(/^\/(?:shorts|live)\/([\w-]{11})/) || [])[1]
      if (v) return { platform: 'youtube', id: v }
    }
    return null
  }

  function videoState() {
    const v = mainVideo()
    const ref = platformRef()
    if (!v) return { found: false, platform: ref && ref.platform }
    return {
      found: true,
      t: v.currentTime || 0,
      duration: Number.isFinite(v.duration) ? v.duration : 0,
      paused: v.paused,
      width: v.videoWidth,
      height: v.videoHeight,
      platform: ref && ref.platform,
      id: ref && ref.id,
    }
  }

  /** A frame of the main video as a data URL; cross-origin / DRM video taints the canvas. */
  function frame() {
    const v = mainVideo()
    if (!v || !v.videoWidth) return { error: '没有正在显示的视频画面' }
    const scale = Math.min(1, MAX_FRAME_W / v.videoWidth)
    const c = document.createElement('canvas')
    c.width = Math.round(v.videoWidth * scale)
    c.height = Math.round(v.videoHeight * scale)
    try {
      c.getContext('2d').drawImage(v, 0, 0, c.width, c.height)
      let url = c.toDataURL('image/webp', 0.85)
      if (!url.startsWith('data:image/webp')) url = c.toDataURL('image/jpeg', 0.85)
      return { dataURL: url, t: v.currentTime || 0 }
    } catch (e) {
      return { error: e && e.name === 'SecurityError' ? '这个视频受版权保护或跨域，浏览器不允许截取画面' : '截取画面失败' }
    }
  }

  function seek(t) {
    const v = mainVideo()
    if (!v) return { ok: false }
    v.currentTime = Math.max(0, Number(t) || 0)
    if (v.paused) v.play().catch(() => {})
    return { ok: true }
  }

  // ------------------------------------------------------------ subtitles the page can see

  const clean = (s) =>
    String(s || '')
      .replace(/<[^>]+>/g, '')
      .replace(/\s+/g, ' ')
      .trim()

  async function getJSON(url, opts) {
    const res = await fetch(url, opts)
    if (!res.ok) throw new Error('HTTP ' + res.status)
    return res.json()
  }

  const biliRank = (lan) => (/^ai-zh|^zh-(cn|hans)$|^zh$/i.test(lan) ? 0 : /^zh/i.test(lan) ? 1 : /^ai-/i.test(lan) ? 3 : 2)

  async function bilibiliSubtitles(ref) {
    // The page's own API, with the user's login (many AI subtitles need it).
    const view = await getJSON('https://api.bilibili.com/x/web-interface/view?bvid=' + ref.id, { credentials: 'include' })
    if (view.code !== 0 || !view.data) throw new Error(view.message || '读取视频信息失败')
    const pages = view.data.pages || []
    const p = pages.find((x) => x.page === ref.page) || pages[0] || { cid: view.data.cid }
    const player = await getJSON(`https://api.bilibili.com/x/player/wbi/v2?bvid=${ref.id}&cid=${p.cid}`, { credentials: 'include' })
    const subs = ((player.data && player.data.subtitle && player.data.subtitle.subtitles) || []).filter((s) => s.subtitle_url)
    if (!subs.length) return { lang: '', segments: [], login: !(player.data && player.data.login_mid) }
    subs.sort((a, b) => biliRank(a.lan) - biliRank(b.lan))
    let url = subs[0].subtitle_url
    if (url.startsWith('//')) url = 'https:' + url
    const body = await getJSON(url.replace(/^http:/, 'https:'))
    const segments = (body.body || []).map((c) => ({ start: c.from, end: c.to, text: clean(c.content) })).filter((s) => s.text)
    return { lang: subs[0].lan.replace(/^ai-/, ''), segments }
  }

  const ytRank = (t) => (t.kind === 'asr' ? 1 : 0) + (/^zh/.test(t.languageCode) ? 0 : /^en/.test(t.languageCode) ? 2 : 4)

  async function youtubeSubtitles(ref) {
    // Best effort: caption tracks from the watch page (fresh copy: the SPA's inline data may be stale).
    const html = await (await fetch('/watch?v=' + ref.id, { credentials: 'include' })).text()
    const m = html.match(/"captionTracks":(\[.*?\])/)
    if (!m) return { lang: '', segments: [] }
    let tracks
    try {
      tracks = JSON.parse(m[1])
    } catch {
      return { lang: '', segments: [] }
    }
    tracks.sort((a, b) => ytRank(a) - ytRank(b))
    const tr = tracks[0]
    if (!tr || !tr.baseUrl) return { lang: '', segments: [] }
    const res = await fetch(tr.baseUrl + '&fmt=json3', { credentials: 'include' })
    const text = res.ok ? await res.text() : ''
    if (!text) return { lang: tr.languageCode || '', segments: [] }
    const data = JSON.parse(text)
    const segments = (data.events || [])
      .filter((e) => e.segs)
      .map((e) => ({ start: (e.tStartMs || 0) / 1000, end: ((e.tStartMs || 0) + (e.dDurationMs || 0)) / 1000, text: clean(e.segs.map((s) => s.utf8 || '').join('')) }))
      .filter((s) => s.text)
    return { lang: tr.languageCode || '', segments }
  }

  /** Cues of a <track> subtitle of the main video (other sites). A disabled track starts loading
   *  when set to hidden, so the first call may come back empty. */
  function trackSubtitles() {
    const v = mainVideo()
    if (!v || !v.textTracks) return null
    for (const tr of Array.from(v.textTracks)) {
      if (tr.kind !== 'subtitles' && tr.kind !== 'captions') continue
      if (tr.mode === 'disabled') tr.mode = 'hidden'
      const cues = tr.cues ? Array.from(tr.cues) : []
      const segments = cues
        .map((c) => ({ start: c.startTime, end: c.endTime, text: String(c.text || '').replace(/<[^>]+>/g, '').replace(/\s+/g, ' ').trim() }))
        .filter((x) => x.text)
      if (segments.length) return { lang: tr.language || '', segments }
    }
    return null
  }

  async function subtitles() {
    const ref = platformRef()
    if (!ref) return trackSubtitles() || { error: '这个视频没有可读的字幕（B 站、YouTube 和带字幕轨的网页视频可以读取）' }
    try {
      const r = ref.platform === 'bilibili' ? await bilibiliSubtitles(ref) : await youtubeSubtitles(ref)
      return { platform: ref.platform, id: ref.id, ...r }
    } catch (e) {
      return { platform: ref.platform, id: ref.id, error: '读取页面字幕失败：' + ((e && e.message) || e) }
    }
  }

  chrome.runtime.onMessage.addListener((msg, _sender, reply) => {
    if (!msg || typeof msg.type !== 'string') return
    switch (msg.type) {
      case 'dbd:video':
        reply(videoState())
        return
      case 'dbd:video-frame':
        reply(frame())
        return
      case 'dbd:video-seek':
        reply(seek(msg.t))
        return
      case 'dbd:video-subtitles':
        subtitles().then(reply)
        return true
    }
  })
})()
