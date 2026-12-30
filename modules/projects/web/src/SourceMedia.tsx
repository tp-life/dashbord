/** 项目源码和比较共用的本机行号定位与栅格图展示，选择仅存于组件内存。 */
import { useLayoutEffect, useState, type CSSProperties } from 'react'
import { openApi, type Opener } from './api'
import { CAP, useCapability } from './runtime'

export type SourceImage = { width: number; height: number; format: string; data: string }

/** 无参数。返回当前宿主支持定位的编辑器标识和选择控件，权限缺失或探测失败时隐藏定位入口。 */
export function useLineEditors() {
  const canLaunch = useCapability(CAP.projectScripts).available
  const [editors, setEditors] = useState<Opener[]>([])
  const [editor, setEditor] = useState('')
  useLayoutEffect(() => {
    if (!canLaunch) { setEditors([]); setEditor(''); return }
    const ctl = new AbortController()
    void openApi.openers(ctl.signal).then(({ openers, display }) => {
      if (ctl.signal.aborted) return
      const choices = (display && Array.isArray(openers) ? openers : []).filter(item => item.kind === 'editor' && ['code', 'cursor', 'zed', 'subl', 'idea', 'goland', 'webstorm'].includes(item.id))
      setEditors(choices)
      setEditor(choices[0]?.id ?? '')
    }).catch(() => { if (!ctl.signal.aborted) { setEditors([]); setEditor('') } })
    return () => ctl.abort()
  }, [canLaunch])
  const current = canLaunch ? editor : ''
  return {
    editor: current,
    chooser: current && <select aria-label="定位编辑器" className="ui-input" value={current} onChange={e => setEditor(e.target.value)}>
      {editors.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
    </select>,
  }
}

/** 接收 image（栅格数据）、label（来源）、className（样式类）和 style（可选的叠加尺寸）。
 * 返回本地预览。文件头可能有效但图像正文损坏，解码失败时保留元信息并提示，不向外部地址发起补读。 */
function PreviewImage({ image, label, className, style }: { image: SourceImage; label: string; className: string; style?: CSSProperties }) {
  const [failed, setFailed] = useState(false)
  const inline = ['png', 'gif', 'jpeg', 'webp'].includes(image.format) &&
    typeof image.data === 'string' && image.data.startsWith('data:image/' + image.format + ';base64,')
  if (!inline || failed) return <span role="status" className="relative z-10 bg-surface text-tone-warn">{label} 无法解码，请在本机查看</span>
  return <img className={className} style={style} alt={label} src={image.data} onError={() => setFailed(true)} />
}

/** 接收 image（可选的服务端栅格图）和 label（图像来源），返回带尺寸的预览。无图时保留空侧，防止新增与删除方向混淆。 */
export function Raster({ image, label }: { image?: SourceImage; label: string }) {
  return <figure className="min-w-0 space-y-2 rounded-lg border border-hairline p-2">
    <figcaption className="break-all text-xs text-muted">{label} · {image ? image.format.toUpperCase() + ' ' + image.width + ' × ' + image.height : '无图片'}</figcaption>
    {image && <PreviewImage image={image} label={label} className="mx-auto max-h-[60vh] max-w-full object-contain" />}
  </figure>
}

/** 接收 left（基准图）和 right（目标图）。返回并排或透明叠加视图，不拉伸任一侧；尺寸不同按同一缩放比例从左上对齐。 */
export function CompareImages({ left, right }: { left?: SourceImage; right?: SourceImage }) {
  const [overlay, setOverlay] = useState(false)
  const [opacity, setOpacity] = useState(50)
  const width = Math.max(left?.width ?? 0, right?.width ?? 0)
  const height = Math.max(left?.height ?? 0, right?.height ?? 0)
  return <div role="region" aria-label="图片差异" className="space-y-3">
    {left && right && <div className="flex flex-wrap items-center gap-3">
      <button type="button" className="ui-btn ui-btn-sm" aria-pressed={!overlay} onClick={() => setOverlay(false)}>图片并排</button>
      <button type="button" className="ui-btn ui-btn-sm" aria-pressed={overlay} onClick={() => setOverlay(true)}>透明叠加</button>
      {overlay && <label className="flex items-center gap-2">目标不透明度
        <input type="range" min="0" max="100" value={opacity} onChange={event => setOpacity(Number(event.target.value))} />{opacity}%
      </label>}
    </div>}
    {overlay && left && right ? <div className="max-h-[65vh] overflow-auto">
      <div className="relative mx-auto max-w-full bg-surface-sunken" style={{ width, aspectRatio: width + ' / ' + height }}>
        <PreviewImage label="基准" image={left} className="absolute left-0 top-0" style={{ width: 100 * left.width / width + '%' }} />
        <PreviewImage label="目标" image={right} className="absolute left-0 top-0" style={{ width: 100 * right.width / width + '%', opacity: opacity / 100 }} />
      </div>
    </div> : <div className="grid grid-cols-2 gap-2"><Raster label="基准" image={left} /><Raster label="目标" image={right} /></div>}
  </div>
}
