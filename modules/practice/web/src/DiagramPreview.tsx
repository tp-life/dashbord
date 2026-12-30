// 设计方案可能来自其他设备，渲染需要与宿主身份和其他编辑器的全局配置隔离。只在用户主动预览时加载本地渲染器。
import { useState } from 'react'
import engine from 'mermaid/dist/mermaid.min.js?url'
import { Notice } from './runtime'

/** previewPage 接收 Mermaid 原稿（string），返回一次性沙箱文档。脚本地址、图形类型或指令越界时抛出可展示的错误。 */
function previewPage(source: string): string {
  const url = new URL(engine, location.href)
  if (url.origin !== location.origin || !['http:', 'https:'].includes(url.protocol)) throw new Error('当前环境缺少本地 Mermaid 资源。')
  const code = source.trim()
  if (code.length > 8000 || !/^(?:flowchart|graph|sequenceDiagram|classDiagram|stateDiagram(?:-v2)?|erDiagram|architecture-beta|mindmap|C4(?:Context|Container|Component|Deployment|Dynamic))\b/.test(code)) {
    throw new Error('请从流程图、时序图、类图、状态图、实体关系图、架构图、思维导图或 C4 声明开始。')
  }
  if (/%%\s*\{|\b(?:click|href|links?|callback|image)\b\s*[:\s]|(?:https?|data|javascript):|<(?:\/?[a-z!])/i.test(code)) {
    throw new Error('预览不支持初始化指令、外部资源、HTML 或交互链接，请移除后再试。')
  }
  // 原稿只作为脚本中的字符串值传入。转义小于号，避免源文本提前结束脚本。沙箱没有宿主同源权限，且策略禁止联网和嵌入子页面。
  const literal = JSON.stringify(code).replaceAll('<', '\\u003c')
  const nonce = Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
  return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-${nonce}'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'">
<style>body{margin:12px;background:white;color:#263449;font:14px system-ui}img{display:block;min-width:100%}</style></head>
<body><p id="status" role="status">正在打开本机绘图资源…</p>
<script nonce="${nonce}" src="${url.href.replaceAll('&','&amp;').replaceAll('"','&quot;')}"></script>
<script nonce="${nonce}">
// draw 无参数，返回异步绘图任务。语法错误与资源加载失败只报告到沙箱内，图形只作为静态图片展示。
async function draw(){
  const status=document.getElementById('status')
  try {
    mermaid.initialize({startOnLoad:false,securityLevel:'strict',htmlLabels:false,maxEdges:150,maxTextSize:8000,suppressErrorRendering:true})
    const result=await mermaid.render('plan',${literal})
    const img=document.createElement('img')
    img.alt='架构方案的 Mermaid 预览'
    img.src='data:image/svg+xml;charset=utf-8,'+encodeURIComponent(result.svg)
    await img.decode()
    document.body.replaceChildren(img)
  }catch{status.textContent='无法生成预览，请检查 Mermaid 语法、连线数量或本地绘图资源。'}
}
draw()
</script></body></html>`
}

/** DiagramPreview 接收当前图文 source（string），返回预览开关和只读沙箱。调用方以原稿为键重置旧图，绘图失败保留用户原文。 */
export function DiagramPreview({ source }: { source: string }) {
  const [page, show] = useState('')
  const [error, warn] = useState('')
  /** toggle 无参数和返回值。收起即卸载渲染器，阻止后台预览占用资源，校验失败只显示提示。 */
  function toggle() {
    try { warn(''); show(page ? '' : previewPage(source)) }
    catch (e) { warn(e instanceof Error ? e.message : '当前环境暂不支持隔离预览。') }
  }
  return <section className="space-y-2">
    <button className="ui-btn ui-btn-sm" type="button" aria-expanded={!!page} onClick={toggle}>{page ? '收起 Mermaid 预览' : '打开 Mermaid 预览'}</button>
    {error && <Notice tone="warn">{error}</Notice>}
    {page && <iframe title="Mermaid 静态图" sandbox="allow-scripts" referrerPolicy="no-referrer" className="block h-96 w-full resize-y rounded-lg border border-hairline" srcDoc={page} />}
  </section>
}
