/** 英语学习工作区。生词以原句为单位，作答在用户确认后追加，当前设备的朗读、照片、录音和未提交草稿均不持久化。 */
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { errText, newID } from './shared'
import { lockEvent } from './studyWorkspace'
import { listeningCues } from './listeningFeedback'
import { JobVoice } from './JobVoice'
import { EnglishReader } from './EnglishReader'
import { modes, compareLine, languagePath, writingHints, useLanguageSave, type Book, type Entry, type Mode, type Term } from './languageModel'

/** 授权只定位单个已保存的英语记录，录音、照片和其他训练内容留在原页面。 */
export type EnglishQuestion = { scope: string; source: { kind: 'english'; id: string; heads: string[] }; text: string }
type Guidance = { blind?: boolean; ask: (draft: EnglishQuestion) => void }

const scenes = {
  技术面试: 'Explain a design choice you made. What would you change if traffic doubled?',
  团队会议: 'Tell the team what changed this week. What help do you need?',
  旅行: 'Your train is delayed. Ask for an alternative and explain your schedule.',
  日常交流: 'Describe a small problem you solved today. How did you feel afterwards?',
}

/** EnglishView 接收同步刷新序号、盲听入口和导师草稿回调，返回当前工作区。锁定清除本机草稿和录音，过期查询不能重新挂载旧工作区。 */
export function EnglishView({ rev, blind, ask }: { rev: number } & Guidance) {
  const [book, show] = useState<Book>()
  const [error, warn] = useState('')
  const [locked, lock] = useState(false)
  const [version, reload] = useState(0)
  useEffect(() => {
    /** clear 无参数，撤下当前生词本并阻止后台刷新，无返回值。 */
    function clear() { lock(true); show(undefined); warn('') }
    window.addEventListener(lockEvent,clear)
    window.addEventListener('dashbord:logout',clear)
    return () => { window.removeEventListener(lockEvent,clear); window.removeEventListener('dashbord:logout',clear) }
  },[])
  useEffect(() => {
    if (locked) return
    const ctl = new AbortController()
    api<Book>(languagePath,{ cache: 'no-store', signal: ctl.signal }).then(b => {
      if (!ctl.signal.aborted) { show(b); warn('') }
    }).catch(e => {
      if (ctl.signal.aborted) return
      if ([401,403].includes(e?.status)) { lock(true); show(undefined) }
      else warn(errText(e,'生词本暂不可用'))
    })
    return () => ctl.abort()
  },[rev,locked,version])
  /** append 接收服务端确认的词条或作答，先按操作号去重再刷新。即使同步事件先到，页面也只显示一份。 */
  function append(entry: Entry) {
    show(b => b && { ...b, rows: [entry,...(b.rows || []).filter(r => r.id !== entry.id)] })
    reload(n => n + 1)
  }
  return <Page>
    <PageHeader title="英语学习" description="从原句取词，在新场景中练习表达。保存后的文字可在其他设备继续使用。"
      actions={<button className="ui-btn" onClick={() => { lock(false); reload(n => n+1) }}>刷新生词本</button>} />
    {error && <Notice tone="warn">{error}</Notice>}
    {locked ? <Notice>工作区已锁定，请返回原账号刷新。</Notice> : book ? <Notebook key={book.scope} book={book} append={append} blind={blind} ask={ask} /> : !error && <Notice>正在读取生词本…</Notice>}
  </Page>
}

/** Notebook 接收工作区快照、盲听标志和写入及指导回调，返回取词、筛选与练习视图。同步时保持已选词和当前输入，归档后仅开放历史。 */
function Notebook({ book, append, blind, ask }: { book: Book; append: (e: Entry) => void } & Guidance) {
  const rows = [...(book.rows || [])].sort((a,b) => b.at-a.at || a.id.localeCompare(b.id))
  const terms = rows.filter((e): e is Term => e.kind === 'word')
  const archived = new Set(rows.filter(e => e.kind === 'archive').map(e => e.root))
  const available = terms.filter(t => !archived.has(t.id))
  /** draw 无参数，返回听写次数最少的未归档词条号，同次数随机抽取。没有词条时退回取词页面，不生成虚构练习。 */
  function draw() {
    if (!available.length) return ''
    const counts = new Map<string,number>()
    for (const row of rows) if (row.kind === 'dictation') counts.set(row.root,(counts.get(row.root) || 0)+1)
    const minimum = available.reduce((min,t) => Math.min(min, counts.get(t.id) || 0), Infinity)
    const pool = available.filter(t => (counts.get(t.id) || 0) === minimum)
    return pool[Math.floor(Math.random() * pool.length)].id
  }
  const [id, select] = useState(() => blind ? draw() : available[0]?.id || '')
  const [reading, read] = useState(!id)
  const [old, toggle] = useState(false)
  const [query, search] = useState('')
  const [message, tell] = useState('')
  const term = terms.find(t => t.id === id)
  const options = terms.filter(t => archived.has(t.id) === old && [t.word,t.source,t.meaning,t.sentence].join(' ').toLowerCase().includes(query.toLowerCase().trim()))
  const [mode, switchTo] = useState<Mode | undefined>(blind && id ? 'dictation' : undefined)
  const { save, error, busy } = useLanguageSave(book.scope,append)
  const history = rows.filter(e => e.root === id && e.kind !== 'word' && e.kind !== 'archive')
  /** finish 接收已提交的作答或词条，无返回值。卸载练习区时停止麦克风和朗读，试答不会出现在下一次练习里。 */
  function finish(entry: Entry) {
    append(entry); select(entry.root); switchTo(undefined); read(false); search(''); toggle(false)
    tell(entry.kind === 'word' ? '已保存到生词本。' : '本次文字已保存，可在练习历史回看。')
  }
  /** analyze 接收选中的记录 entry 和预填文字 text，打开待核对草稿，无返回值。切词或已归档时不会继续。 */
  function analyze(entry: Entry, text: string) {
    if (!term || entry.root !== term.id || archived.has(term.id)) return
    ask({ scope: book.scope, source: { kind: 'english', id: term.id, heads: [entry.id] }, text })
  }
  if (term && mode && !archived.has(id)) return <Practice key={id + mode} scope={book.scope} term={term} mode={mode} close={() => switchTo(undefined)} saved={finish} />
  return <div className="min-w-0 space-y-4 text-sm">
    <div className="flex flex-wrap gap-2">
      <button className={'ui-btn ' + (reading ? 'ui-btn-primary' : '')} onClick={() => { read(true); tell('') }}>文章取词</button>
      <button className={'ui-btn ' + (!reading ? 'ui-btn-primary' : '')} onClick={() => { read(false); tell('') }}>生词本 · {available.length}</button>
      {!reading && available.length > 0 && <button className="ui-btn" onClick={() => { select(draw()); switchTo('dictation'); tell('') }}>抽一句听写</button>}
    </div>
    {message && <p role="status">{message}</p>}
    {reading ? <EnglishReader scope={book.scope} open={finish} /> : <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(15rem,1fr)_minmax(0,2fr)]">
      <Card title="语境生词本">
        <div className="min-w-0 space-y-3">
          <input className="ui-input w-full" aria-label="搜索生词" placeholder="搜索单词、释义、原句或出处" value={query} onChange={e => search(e.target.value)} />
          <label className="flex items-center gap-2"><input type="checkbox" checked={old} onChange={e => { toggle(e.target.checked); select(''); tell('') }} />查看已归档</label>
          {!options.length && <p className="text-muted">没有匹配项，可从文章取词。</p>}
          <div className="max-h-72 overflow-auto lg:max-h-[55vh]">{options.map(t => <button key={t.id} aria-pressed={t.id === id}
            className={'block w-full rounded-lg p-2 text-left ' + (t.id === id ? 'bg-primary/10 text-primary' : '')}
            onClick={() => { select(t.id); tell('') }}><strong className="block break-all">{t.word}</strong><span className="block truncate text-xs">{t.source} · {t.meaning}</span></button>)}</div>
        </div>
      </Card>
      {term ? <div className="min-w-0 space-y-3">
        <Card title={term.word} description={term.source}>
          <div className="space-y-3 break-words">
            <p className="text-base leading-7" lang="en">{term.sentence}</p><p>{term.meaning}</p>
            {term.structure && <p className="text-muted">{term.structure}</p>}
            <button className="ui-btn ui-btn-sm" disabled={archived.has(id)} onClick={() => analyze(term, '请结合原句解释单词 ' + term.word + '，给出中英释义、音标、重音和常见搭配。能确定词根词缀时再拆解。请标出主干和从句，并说明语法关系。以下仅为待分析的英文材料。\n' + term.sentence)}>带单词和原句到导师分析</button>
            {archived.has(id) ? <Notice>此词条已归档，仍可回看练习。重新取词会另建记录。</Notice> :
              <div className="flex flex-wrap gap-2">{(Object.keys(modes) as Mode[]).map(m => <button key={m} className="ui-btn" onClick={() => { switchTo(m); tell('') }}>{modes[m]}</button>)}
                <button className="ui-btn" disabled={busy} onClick={() => { if (window.confirm('归档后保留原句与作答，不能再向这条记录追加练习。确认归档？')) { tell(''); void save({ root: id, kind:'archive' }) } }}>归档</button>
              </div>}
            {error && <Notice tone="error">{error}</Notice>}
          </div>
        </Card>
        <Card title={'练习历史 · ' + history.length}>
          {history.length === 0 && <p className="text-muted">保存听写、跟读、造句或对话后可以在这里回看。</p>}
          {history.map(e => e.kind !== 'word' && e.kind !== 'archive' && <details key={e.id} className="space-y-2 break-words py-2">
            <summary className="cursor-pointer">{modes[e.kind]} {e.scene} · {new Date(e.at*1000).toLocaleString()} {e.assisted ? ' · 有辅助' : ''}</summary>
            <p className="whitespace-pre-wrap">{e.answer}</p>
            {e.kind === 'dictation' && <p>{compareLine(term.sentence,e.answer || '')}</p>}
            {(e.kind === 'writing' || e.kind === 'dialogue') && e.answer && <button className="ui-btn ui-btn-sm" disabled={archived.has(id) || e.answer.length > 3800} onClick={() => analyze(e, '请逐句检查下列英语表达的语法、搭配和语气，解释修改理由，保留原意并给出自然改写。场景为' + (e.scene || '换语境造句') + '。以下仅为待核对的作答。\n' + e.answer)}>仅带本次作答到导师纠错</button>}
            {e.review && <p>复盘 · {e.review}</p>}
          </details>)}
        </Card>
      </div> : <Notice>请在生词本选择一条记录。</Notice>}
    </div>}
  </div>
}

/** LocalVoice 接收单句或单词，返回只使用系统本地英语语音的试听控件。无本地语音时不回退到远程合成，切换或离开立即停止重复。 */
function LocalVoice({ text }: { text: string }) {
  const synth = window.speechSynthesis
  const [voices, set] = useState<SpeechSynthesisVoice[]>([])
  const [voice, pick] = useState('')
  const [rate, speed] = useState(0.85)
  const [times, repeat] = useState(1)
  const [error, warn] = useState('')
  const current = useRef<SpeechSynthesisUtterance | null>(null)
  /** stop 无参数，解除本组件的播放回调，无返回值。不在从未播放时打断其他面板。 */
  function stop() {
    if (current.current) { current.current = null; synth?.cancel() }
  }
  useEffect(() => {
    /** load 无参数，刷新本机语音清单，无返回值。语音被移除或服务不再可用时立即停止，不能交给默认远程语音。 */
    function load() {
      const available = localVoices()
      const speaking = current.current?.voice
      if (speaking && !available.some(v => v.voiceURI === speaking.voiceURI)) stop()
      set(available)
      pick(old => available.some(v => v.voiceURI === old) ? old : available[0]?.voiceURI || '')
    }
    /** hide 无参数，页面转入后台时中止重复朗读，无返回值。回到页面后需用户主动重播。 */
    function hide() { if (document.hidden) stop() }
    load()
    synth?.addEventListener('voiceschanged',load)
    document.addEventListener('visibilitychange',hide)
    window.addEventListener('pagehide',stop)
    return () => {
      synth?.removeEventListener('voiceschanged',load)
      document.removeEventListener('visibilitychange',hide)
      window.removeEventListener('pagehide',stop)
      stop()
    }
  },[synth,text])
  /** localVoices 无参数，返回系统声明为本地服务的英文语音。浏览器拒绝访问时返回空列表，不尝试网络服务。 */
  function localVoices() {
    try {
      if (!synth || typeof SpeechSynthesisUtterance === 'undefined') return []
      return synth.getVoices().filter(v => v.localService && /^en(?:-|$)/i.test(v.lang))
    } catch { return [] }
  }
  /** play 接收剩余次数 left（number），无返回值。每次重新检查选中的语音，播放失败或停止后不继续排队。 */
  function play(left: number) {
    if (document.hidden) return
    const selected = localVoices().find(v => v.voiceURI === voice)
    if (!selected || !synth) { warn('所选本机语音已不可用，请重新选择。'); return }
    try {
      const u = new SpeechSynthesisUtterance(text)
      current.current = u
      u.lang = selected.lang; u.voice = selected; u.rate = rate
      u.onend = () => { if (current.current === u) { current.current = null; if (left > 1) play(left-1) } }
      u.onerror = () => { if (current.current === u) { current.current = null; warn('本机朗读失败，可改用文字核对。') } }
      synth.speak(u)
    } catch {
      current.current = null
      warn('本机朗读失败，可改用文字核对。')
    }
  }
  if (!voices.length) return <Notice>未找到本地英语语音。可请他人朗读、凭记忆输入或自行核对原句。</Notice>
  return <div className="flex flex-wrap items-center gap-2">
    <select aria-label="本机英语语音" className="ui-select max-w-full" value={voice || voices[0].voiceURI} onChange={e => { stop(); pick(e.target.value) }}>
      {voices.map((v,i) => <option value={v.voiceURI} key={i}>{v.name} · {v.lang}</option>)}
    </select>
    <select aria-label="朗读速度" className="ui-select" value={rate} onChange={e => { stop(); speed(Number(e.target.value)) }}>{[0.65,0.85,1,1.2].map(n => <option key={n} value={n}>{n} 倍速</option>)}</select>
    <select aria-label="重复次数" className="ui-select" value={times} onChange={e => { stop(); repeat(Number(e.target.value)) }}>{[1,2,3,5].map(n => <option key={n} value={n}>{n} 遍</option>)}</select>
    <button className="ui-btn" onClick={() => { stop(); warn(''); play(times) }}>本机朗读</button>
    <button className="ui-btn" onClick={stop}>停止朗读</button>
    {error && <p>{error}</p>}
  </div>
}

/** Practice 接收工作区、已选词条、训练类型、返回与保存回调，返回一次临时练习。查看原句后的改写带辅助标记，不产生掌握度或发音分。 */
function Practice({ scope, term, mode, close, saved }: { scope: string; term: Term; mode: Mode; close: () => void; saved: (entry: Entry) => void }) {
  const [session] = useState(() => newID())
  const [scene, setScene] = useState<keyof typeof scenes>('技术面试')
  const [answer, write] = useState('')
  const [review, comment] = useState('')
  const [peek, reveal] = useState(false)
  const [assisted, assist] = useState(false)
  const [checked, check] = useState<string>()
  const [single, pick] = useState(false)
  const [excerpt, select] = useState('')
  const cues = useMemo(() => checked && (mode === 'shadow' || mode === 'dictation') ? listeningCues(term.sentence, checked) : [], [term.sentence, checked, mode])
  const { save, busy, error } = useLanguageSave(scope,saved)
  const shadow = mode === 'shadow', oral = shadow || mode === 'dialogue'
  const prompt = mode === 'dialogue' ? scenes[scene] : term.sentence
  /** change 接收用户文字，无返回值。对照后改答视为有辅助，避免用答案反向修饰第一次听写。 */
  function change(value: string) {
    if (checked !== undefined || peek) assist(true)
    select(''); check(undefined); write(value)
  }
  return <Card title={modes[mode]} description="只保存确认后的文字与辅助标记。识别失败不计错，随时可以改用键盘。">
    <fieldset disabled={busy} className="min-w-0 space-y-4 break-words text-sm">
      {mode === 'dialogue' && <><select aria-label="对话场景" className="ui-select" value={scene} onChange={e => {
        if ((answer || review) && !window.confirm('切换场景会清除本次作答与录音，继续？')) return
        setScene(e.target.value as keyof typeof scenes); write(''); comment(''); check(undefined); assist(false)
      }}>{Object.keys(scenes).map(k => <option key={k}>{k}</option>)}</select><p lang="en">{prompt}</p></>}
      {mode === 'writing' && <p>用 <strong>{term.word}</strong> 描述一个不同的情境。试着改变人物、目的或因果关系。</p>}
      {shadow && <><p lang="en">{term.sentence}</p><p>{term.structure || '先慢读，再按意群连读。回放时对照重音、词尾和停顿。'}</p>
        <label><input type="checkbox" checked={single} onChange={e => { select(''); pick(e.target.checked) }} /> 单独听 {term.word}</label></>}
      {mode !== 'writing' && <>
        {excerpt && <p>正在复听 · <span lang="en">{excerpt}</span> <button className="ui-btn ui-btn-sm" onClick={() => select('')}>恢复整句</button></p>}
        <LocalVoice text={excerpt || (single ? term.word : prompt)} />
      </>}
      {!oral && <button className="ui-btn ui-btn-sm" onClick={() => { if (!peek) assist(true); reveal(!peek) }}>{peek ? '遮住原句' : '查看原句并标记辅助'}</button>}
      {peek && <p lang="en">{term.sentence}</p>}
      {oral && <JobVoice key={scene} english session={session} turn={1} scope={scope} allowed={() => !document.hidden}
        answer={answer} write={v => { assist(true); change(v) }} />}
      <label className="block">{shadow ? '跟读文字或自评' : modes[mode] + '作答'}
        <textarea aria-label="英语作答" className="ui-textarea block w-full" rows={4} autoComplete="off" autoCapitalize="off" spellCheck={false} maxLength={4000}
          value={answer} onChange={e => change(e.target.value)} placeholder={shadow ? '可手写朗读内容，或记录重音、元音、词尾和停顿的差异' : '输入英文作答'} /></label>
      <button className="ui-btn" disabled={!answer.trim()} onClick={() => check(answer.trim())}>核对本次作答</button>
      {checked && <div className="space-y-2 rounded-lg border border-hairline p-3">
        {(shadow || mode === 'dictation') ? <>
          <p>原句 · {term.sentence}</p>
          {(!shadow || /[a-z]/i.test(checked)) && <p>{compareLine(term.sentence,checked)}</p>}
          {!!cues.length && <div className="max-h-64 space-y-2 overflow-y-auto" aria-label="逐词回听">
            <p>共 {cues.length} 处文字差异。选中后用上方本机朗读复听，也可以手动对照。</p>
            {cues.map((c,i) => <section className="space-y-1 border-t border-hairline pt-2" key={i}>
              <p>第 {c.position} 词附近 · 原句 {c.expected || '此处无词'} · 作答 {c.heard || '此处缺词'}</p>
              <p>{c.hint}</p>
              <div className="flex flex-wrap gap-2">
                {c.expected && <button className="ui-btn ui-btn-sm" onClick={() => { pick(false); select(c.expected) }}>选词 · {c.expected}</button>}
                <button className="ui-btn ui-btn-sm" onClick={() => { pick(false); select(c.phrase) }}>选词组 · {c.phrase}</button>
                <button className="ui-btn ui-btn-sm" disabled={review.length + c.phrase.length + c.hint.length + 10 > 2048}
                  onClick={() => comment([review, '复听 ' + c.phrase + ' · ' + c.hint].filter(Boolean).join('\n'))}>加入本次复盘</button>
              </div>
            </section>)}
          </div>}
          {shadow && <p>对照只比较文字。先听目标词，再回放录音，留意重音、漏读和连读。转写差异可能来自识别误差。</p>}
        </> : <>
          {writingHints(checked).map(note => <p key={note}>{note}</p>)}
          <p>自查 · 主语和动词是否一致？时态和语境是否匹配？{mode === 'writing' ? '目标词是否表达了新的意思或用法？' : '有没有直接回答问题并补充一个例子？'}</p>
        </>}
      </div>}
      <label className="block">自评与改进<textarea aria-label="英语复盘" className="ui-textarea block w-full" rows={2} maxLength={2048} value={review} onChange={e => comment(e.target.value)} /></label>
      {assisted && <p>本次练习将注明使用了辅助。</p>}
      {error && <Notice tone="error">{error}</Notice>}
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn" onClick={close}>返回生词本</button>
        <button className="ui-btn ui-btn-primary" disabled={!checked} onClick={() => save({ kind: mode, root: term.id, answer: checked, review: review.trim(), assisted, scene: mode === 'dialogue' ? scene : undefined })}>保存本次练习</button>
      </div>
    </fieldset>
  </Card>
}
