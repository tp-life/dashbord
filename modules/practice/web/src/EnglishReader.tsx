/** 阅读选词与本机照片对照。只在点击保存时发送所选句子和本人核对的字段，文章、原图和设备地址不会存入工作区。 */
import { useMemo, useState } from 'react'
import { Card, Notice } from './runtime'
import { LocalVoice } from './LocalVoice'
import { useLocalURL } from './SpeechRequest'
import { gloss, tokens, useLanguageSave, type Entry } from './languageModel'

const sample = 'A cache keeps frequently used data close to the application. When a network is unreliable, a reusable local copy can prevent temporary failures. Check each update carefully before replacing the original.'

/** EnglishReader 接收工作区与打开新词条的回调，返回可粘贴文章、按句定位或拍照手录的阅读区。不调用相机接口，不解析照片元数据。 */
export function EnglishReader({ scope, open }: { scope: string; open: (entry: Entry) => void }) {
  const [text, edit] = useState(sample)
  const [source, cite] = useState('示例 · 缓存与网络')
  const [photo, show] = useState<File>()
  const [photoError, reportPhoto] = useState('')

  /** choosePhoto 接收用户选择的本机文件 file（可为空），无返回值。取消选择、格式错误或解码失败均保留手录内容。
   * 仅在第一次替换未编辑的示例时腾空输入区。更换图片无需清空已经录入的句子或用户填写的来源。
   */
  function choosePhoto(file?: File) {
    if (!file) return
    if (!/^image\/(png|jpeg|webp)$/.test(file.type)) {
      reportPhoto('请选择 PNG、JPEG 或 WebP 图片。已输入的文字不会改变。')
      return
    }
    reportPhoto('')
    show(file)
    if (text === sample && source === '示例 · 缓存与网络') { edit(''); cite('') }
  }

  /** unreadable 接收当前图片地址 failed（string），仅移除无法显示的本机文件，无返回值。忽略旧图片的迟到错误。 */
  function unreadable(failed: string) {
    if (url !== failed) return
    show(undefined)
    reportPhoto('浏览器无法打开这张照片，请换一张或继续手动输入。')
  }
  const url = useLocalURL(photo)
  return <Card title="文章取词" description="可以先用示例试一遍。点「逐句精听」听原句，点下方单词查看或填写释义，再保存到生词本。">
    <div className="min-w-0 space-y-3 text-sm">
      <label className="block">文章标题或出处<input aria-label="文章出处" className="ui-input block w-full" value={source} maxLength={480} onChange={e => cite(e.target.value)} /></label>
      <details><summary className="cursor-pointer">拍照或选图对照录入</summary>
        <p>仅在本机对照照片，请手动输入要学习的句子。不会上传图片。</p>
        <input className="max-w-full" aria-label="拍照对照" type="file" accept="image/png,image/jpeg,image/webp" capture="environment" onChange={e => {
          choosePhoto(e.target.files?.[0])
          e.target.value = ''
        }} />
        {photoError && <Notice tone="warn">{photoError}</Notice>}
        {url && <><img key={url} onError={e => unreadable(e.currentTarget.src)} alt="本机对照原图" className="max-h-72 max-w-full object-contain" src={url} /><button className="ui-btn" onClick={() => show(undefined)}>移除照片</button></>}
      </details>
      <textarea aria-label="英文文章" className="ui-textarea w-full" rows={5} maxLength={24000} value={text} onChange={e => {
        if (text === sample && source === '示例 · 缓存与网络') cite('')
        edit(e.target.value)
      }} />
      <WordPicker key={text} scope={scope} text={text} source={source} open={open} />
    </div>
  </Card>
}

/** ReadingWord 接收已解锁的阅读行、书目定位文字及当前工作区，返回按需打开的取词入口。切换行号后由调用方卸载旧节选。 */
export function ReadingWord({ scope, text, source }: { scope: string; text: string; source: string }) {
  const [visible, toggle] = useState(false)
  const [saved, done] = useState('')
  if (!/[A-Za-z]/.test(text)) return null
  return <div className="min-w-0 space-y-2">
    <button className="ui-btn ui-btn-sm" aria-expanded={visible} onClick={() => toggle(!visible)}>{visible ? '收起取词' : '从当前行取英文生词'}</button>
    {saved && <p role="status">已保存 {saved} · <a className="text-primary" href="#practice/english">进入英语学习</a></p>}
    {visible && <WordPicker scope={scope} text={text} source={source} open={e => { if (e.kind === 'word') { done(e.word); toggle(false) } }} />}
  </div>
}

/** WordPicker 接收文章、出处与保存回调，返回句子选择和词条编辑区。本人可修正缩写导致的错误断句，保存前明确展示同步范围。 */
function WordPicker({ text, source, scope, open }: { text: string; source: string; scope: string; open: (entry: Entry) => void }) {
  const sentences = useMemo(() => text.split(/(?<=[.!?])\s+|\n+/).map(s => s.trim()).filter(Boolean), [text])
  const [listening, toggleListening] = useState(false)
  const [index, move] = useState(0)
  const [sentence, edit] = useState(sentences[0] || '')
  const [word, choose] = useState('')
  const [meaning, explain] = useState('')
  const [structure, analyse] = useState('')
  const { save, busy, error } = useLanguageSave(scope, open)
  const words = [...new Set(tokens(sentence))]
  const clauses = sentence.split(/,\s+|\s+(?=(?:although|unless|because|which|when|while|that|if|before|after)\b)/i)
  /** chooseWord 接收原文单词，返回空。先清空前一词的注释，避免把旧释义错误挂到新语境。 */
  function chooseWord(value: string) {
    const key = value.toLowerCase()
    const hint = Object.hasOwn(gloss,key) ? gloss[key] : undefined
    choose(value); explain(hint?.[0] || ''); analyse(hint?.[1] || '')
  }
  return <fieldset disabled={busy} className="min-w-0 space-y-3">
    {sentences.length > 1 && <select aria-label="选择英文原句" className="ui-select w-full" value={index} onChange={e => {
      const n = Number(e.target.value)
      move(n); edit(sentences[n]); chooseWord('')
    }}>{sentences.map((s,i) => <option key={i} value={i}>{i+1} · {s.slice(0,80)}</option>)}</select>}
    <label className="block">核对原句<textarea className="ui-textarea w-full" aria-label="核对原句" value={sentence} maxLength={2048} rows={2}
      onChange={e => { edit(e.target.value); if (!tokens(e.target.value).includes(word)) chooseWord('') }} /></label>
    {sentences.length > 0 && <div className="space-y-2">
      <button type="button" className="ui-btn" aria-expanded={listening} onClick={() => toggleListening(!listening)}>
        {listening ? '关闭精听' : '逐句精听'}
      </button>
      {listening && <>
        <p className="text-xs text-muted">有可用的 NeuTTS 英语音色时优先选用。连续精听从本句开始，逐句朗读，不会改动笔记。</p>
        <LocalVoice text={sentence} article={sentences} index={index} />
      </>}
    </div>}
    {clauses.length > 1 && <p className="break-words text-muted">按连接词试读 · {clauses.join(' ／ ')}<br />先找主句的主语和谓语，再判断各段表达条件、时间还是原因。</p>}
    {words.length ? <div className="flex flex-wrap gap-2">{words.map(w => <button key={w} aria-pressed={word === w}
      className={'ui-btn ui-btn-sm max-w-full break-all ' + (word === w ? 'ui-btn-primary' : '')} onClick={() => chooseWord(w)}>{w}</button>)}</div> : <p>输入至少一个英文单词后可点选。</p>}
    {word && <>
      <label className="block">{word} 的语境释义<input className="ui-input block w-full" aria-label="语境释义" maxLength={1024} value={meaning} onChange={e => explain(e.target.value)} placeholder="中文含义与英文解释" /></label>
      <label className="block">构词、读音或句法笔记<textarea className="ui-textarea w-full" maxLength={1024} rows={2} value={structure} onChange={e => analyse(e.target.value)} /></label>
      <p className="break-words text-xs text-muted">保存后，单词、原句、释义、笔记和出处「{source.trim() || '请填写出处'}」随学习数据同步与备份。请确认有权保存。</p>
      {error && <Notice tone="error">{error}</Notice>}
      <button className="ui-btn ui-btn-primary" disabled={!meaning.trim() || !source.trim()} onClick={() => save({ kind: 'word', word, sentence: sentence.trim(), meaning: meaning.trim(), source: source.trim(), structure: structure.trim() })}>保存到生词本</button>
    </>}
  </fieldset>
}
