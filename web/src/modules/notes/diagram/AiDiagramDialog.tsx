import { useState } from 'react'
import { createPortal } from 'react-dom'
import { Loader2, Sparkles, Wand2, X } from 'lucide-react'
import { diagramApi } from './api'
import { renderMermaidSvg } from './mermaidEngine'
import type { AiDiagramGenerateInput, AiDiagramGenerateResult, DiagramIR } from './types'

export interface AiDiagramDialogProps {
  noteId?: string
  initialContext?: string
  defaultTarget?: 'excalidraw' | 'mermaid'
  lockTarget?: 'excalidraw' | 'mermaid'
  darkMode?: boolean
  onClose: () => void
  onInsertBoard?: (ir: DiagramIR) => void
  onInsertMermaid?: (code: string, title?: string) => void
}

const DIAGRAM_TYPES: { id: NonNullable<AiDiagramGenerateInput['diagram_type']>; label: string }[] = [
  { id: 'auto', label: '自动判断' },
  { id: 'flowchart', label: '流程图' },
  { id: 'architecture', label: '系统架构图' },
  { id: 'swimlane', label: '泳道协作图' },
  { id: 'er', label: 'ER 关系图' },
  { id: 'sequence', label: '时序图' },
]

export function AiDiagramDialog({
  noteId = '',
  initialContext = '',
  defaultTarget = 'excalidraw',
  lockTarget,
  darkMode = false,
  onClose,
  onInsertBoard,
  onInsertMermaid,
}: AiDiagramDialogProps) {
  const [prompt, setPrompt] = useState(initialContext ? '根据选中的笔记内容梳理成清晰的图表' : '')
  const [target, setTarget] = useState<'excalidraw' | 'mermaid'>(lockTarget || defaultTarget)
  const [diagramType, setDiagramType] = useState<NonNullable<AiDiagramGenerateInput['diagram_type']>>('auto')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [result, setResult] = useState<AiDiagramGenerateResult | null>(null)
  const [previewSvg, setPreviewSvg] = useState('')
  const [mermaidErr, setMermaidErr] = useState('')

  const runGenerate = async (fixError?: string) => {
    const q = prompt.trim()
    if (!q && !initialContext.trim()) {
      setErr('请输入你想要生成的图表描述')
      return
    }
    setBusy(true)
    setErr('')
    setMermaidErr('')
    try {
      const effectiveTarget = diagramType === 'sequence' && !lockTarget ? 'mermaid' : target
      const res = await diagramApi.aiGenerate({
        prompt: fixError ? `${q}\n\n请修复以下 Mermaid 语法错误并返回合法代码：${fixError}` : q,
        context_text: initialContext || undefined,
        target: effectiveTarget,
        diagram_type: diagramType,
        current_source: fixError && result?.mermaid ? result.mermaid : undefined,
        note_id: noteId || undefined,
      })
      setResult(res)
      if (res.target === 'mermaid' && res.mermaid) {
        const rendered = await renderMermaidSvg(res.mermaid, darkMode)
        if ('svg' in rendered) {
          setPreviewSvg(rendered.svg)
        } else {
          setPreviewSvg('')
          setMermaidErr(rendered.error)
        }
      } else {
        setPreviewSvg('')
      }
    } catch (e: any) {
      setErr(e?.message || 'AI 生成失败')
    } finally {
      setBusy(false)
    }
  }

  return createPortal(
    <div
      className="fixed inset-0 z-[1220] flex items-center justify-center bg-black/50 p-4 backdrop-blur-[1px]"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose()
      }}
    >
      <div className="flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas text-ink shadow-2xl">
        <div className="flex items-center justify-between border-b border-hairline px-4 py-3">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <Sparkles className="h-4 w-4 text-primary" />
            AI 智能绘图
          </div>
          <button type="button" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex-1 space-y-3 overflow-y-auto p-4">
          {initialContext && (
            <div className="rounded-lg border border-hairline bg-surface p-2.5 text-xs text-body">
              <div className="mb-1 text-[11px] font-medium text-muted">已引用选中笔记段落（{initialContext.length} 字）</div>
              <div className="line-clamp-3 whitespace-pre-wrap">{initialContext}</div>
            </div>
          )}

          <div>
            <label className="mb-1 block text-xs font-medium text-body">描述你想画的流程图、架构图或关系图</label>
            <textarea
              autoFocus
              rows={3}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              placeholder="例如：电商下单到支付回调、库存扣减、异步发货通知的微服务架构图（包含网关、订单服务、库存服务、MySQL、Redis、MQ）"
              className="w-full rounded-lg border border-hairline bg-surface px-3 py-2 text-sm text-ink outline-none focus:border-primary"
            />
          </div>

          <div className="flex flex-wrap items-center gap-3">
            {!lockTarget && (
              <div className="flex items-center gap-1 rounded-lg border border-hairline bg-surface p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => setTarget('excalidraw')}
                  className={`rounded-md px-2.5 py-1 font-medium ${target === 'excalidraw' ? 'bg-primary text-white' : 'text-body hover:text-ink'}`}
                >
                  Excalidraw 画板
                </button>
                <button
                  type="button"
                  onClick={() => setTarget('mermaid')}
                  className={`rounded-md px-2.5 py-1 font-medium ${target === 'mermaid' ? 'bg-primary text-white' : 'text-body hover:text-ink'}`}
                >
                  Mermaid 代码块
                </button>
              </div>
            )}

            <div className="flex flex-wrap items-center gap-1">
              {DIAGRAM_TYPES.map((dt) => (
                <button
                  key={dt.id}
                  type="button"
                  onClick={() => setDiagramType(dt.id)}
                  className={`rounded-md border px-2 py-1 text-xs ${
                    diagramType === dt.id
                      ? 'border-primary bg-primary-soft text-primary-ink'
                      : 'border-hairline text-body hover:bg-surface-strong'
                  }`}
                >
                  {dt.label}
                </button>
              ))}
            </div>
          </div>

          {err && <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400">{err}</div>}

          {result && (
            <div className="rounded-xl border border-hairline bg-surface p-3">
              <div className="mb-2 flex items-center justify-between text-xs">
                <span className="font-medium text-ink">
                  已生成：{result.title || 'AI 图表'} {result.model ? `· ${result.model}` : ''}
                </span>
                {result.target === 'excalidraw' && result.ir && (
                  <span className="text-muted">
                    {result.ir.groups?.length || 0} 分组 · {result.ir.nodes?.length || 0} 节点 · {result.ir.edges?.length || 0} 连线
                  </span>
                )}
              </div>

              {result.target === 'excalidraw' && result.ir && (
                <div className="space-y-1.5 text-xs text-body">
                  <div className="flex flex-wrap gap-1.5">
                    {result.ir.nodes.slice(0, 16).map((n) => (
                      <span key={n.id} className="rounded-md border border-hairline bg-canvas px-2 py-0.5">
                        {n.label}
                      </span>
                    ))}
                    {result.ir.nodes.length > 16 && <span className="text-muted">+{result.ir.nodes.length - 16} 个节点</span>}
                  </div>
                </div>
              )}

              {result.target === 'mermaid' && result.mermaid && (
                <div className="space-y-2">
                  {previewSvg ? (
                    <div
                      className="flex max-h-60 items-center justify-center overflow-auto rounded-lg border border-hairline bg-canvas p-3"
                      dangerouslySetInnerHTML={{ __html: previewSvg }}
                    />
                  ) : mermaidErr ? (
                    <div className="flex items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
                      <span className="truncate">语法预览报错：{mermaidErr}</span>
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void runGenerate(mermaidErr)}
                        className="shrink-0 rounded bg-amber-600 px-2 py-1 text-white hover:bg-amber-700"
                      >
                        AI 自动修复
                      </button>
                    </div>
                  ) : null}
                  <pre className="max-h-32 overflow-auto rounded-lg bg-canvas p-2.5 text-[11px] text-body">{result.mermaid}</pre>
                </div>
              )}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between border-t border-hairline px-4 py-3">
          <button
            type="button"
            disabled={busy}
            onClick={() => void runGenerate()}
            className="flex h-8 items-center gap-1.5 rounded-lg border border-primary bg-primary-soft px-3 text-xs font-medium text-primary-ink hover:bg-primary/15 disabled:opacity-50"
          >
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Wand2 className="h-3.5 w-3.5" />}
            {result ? '重新生成' : '开始生成'}
          </button>

          <div className="flex items-center gap-2">
            <button type="button" onClick={onClose} className="h-8 rounded-lg px-3 text-xs text-body hover:bg-surface-strong">
              取消
            </button>
            {result?.target === 'excalidraw' && result.ir && onInsertBoard && (
              <button
                type="button"
                onClick={() => onInsertBoard(result.ir!)}
                className="h-8 rounded-lg bg-primary px-3.5 text-xs font-medium text-white hover:opacity-90"
              >
                导入画板并编辑
              </button>
            )}
            {result?.target === 'mermaid' && result.mermaid && onInsertMermaid && (
              <button
                type="button"
                onClick={() => onInsertMermaid(result.mermaid!, result.title)}
                className="h-8 rounded-lg bg-primary px-3.5 text-xs font-medium text-white hover:opacity-90"
              >
                插入 Mermaid 块
              </button>
            )}
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
