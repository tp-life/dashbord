import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Excalidraw, getCommonBounds, getSceneVersion, MainMenu, MIME_TYPES, restoreElements, sceneCoordsToViewportCoords, Sidebar } from '@excalidraw/excalidraw'
import '@excalidraw/excalidraw/index.css'
import './ExcalidrawEditorModal.css'
import type { ExcalidrawElement } from '@excalidraw/excalidraw/element/types'
import type { BinaryFileData, BinaryFiles, ExcalidrawImperativeAPI, ExcalidrawInitialDataState } from '@excalidraw/excalidraw/types'
import { LayoutGrid, Loader2, Sparkles, X } from 'lucide-react'
import { AiDiagramDialog } from './AiDiagramDialog'
import { diagramApi } from './api'
import { convertSkeletons } from './convert'
import { boardFromX6, layoutIR, type Board } from './converters'
import { LibraryPanel, libraryPayload } from './LibraryPanel'
import { previewSVG, sceneJSON, usedFiles } from './sceneIO'
import { boardToSkeleton } from './skeleton'
import type { DiagramIR, DiagramSeed, NoteDiagramDTO } from './types'

const SIDEBAR = 'dashbord-library'
/** Excalidraw's shape properties panel on the left and its toolbar on top. */
const PANEL_WIDTH = 220
const TOOLBAR_HEIGHT = 70

export interface ExcalidrawEditorModalProps {
  /** Existing diagram ID to load & update, or null when creating a new diagram. */
  diagramId?: string | null
  noteId?: string
  initialTitle?: string
  /** What a brand-new board starts from (AI result, Mermaid source). */
  seed?: DiagramSeed | null
  darkMode: boolean
  onSaved: (dto: NoteDiagramDTO) => void
  onClose: () => void
  notify?: (msg: string, err?: boolean) => void
}

interface StartScene {
  elements: readonly ExcalidrawElement[]
  files: BinaryFileData[]
  appState?: ExcalidrawInitialDataState['appState']
  /** The content is not saved in this form yet (new from a seed, or converted from X6). */
  unsaved?: boolean
}

async function boardScene(board: Board): Promise<StartScene> {
  const { elements, files } = boardToSkeleton(board)
  return { elements: (await convertSkeletons([elements]))[0], files }
}

async function seedScene(seed: DiagramSeed): Promise<StartScene> {
  if (seed.ir) return { ...(await boardScene(layoutIR(seed.ir))), unsaved: true }
  if (seed.mermaid) {
    const { parseMermaidToExcalidraw } = await import('@excalidraw/mermaid-to-excalidraw')
    const { elements, files } = await parseMermaidToExcalidraw(seed.mermaid)
    return { elements: (await convertSkeletons([elements as any]))[0], files: Object.values(files || {}) as BinaryFileData[], unsaved: true }
  }
  return { elements: [], files: [] }
}

async function storedScene(dto: NoteDiagramDTO): Promise<StartScene> {
  if (dto.kind === 'x6') return { ...(await boardScene(boardFromX6(dto.scene || '{}'))), unsaved: true }
  const doc = JSON.parse(dto.scene || '{}')
  return {
    elements: Array.isArray(doc.elements) ? doc.elements : [],
    files: Object.values((doc.files || {}) as BinaryFiles),
    appState: doc.appState,
  }
}

/** Full-screen Excalidraw editor of one note diagram. */
export default function ExcalidrawEditorModal({ diagramId, noteId = '', initialTitle = '', seed = null, darkMode, onSaved, onClose, notify }: ExcalidrawEditorModalProps) {
  const [title, setTitle] = useState(initialTitle || '未命名图表')
  const [start, setStart] = useState<StartScene | null>(null)
  const [loadErr, setLoadErr] = useState('')
  const [converted, setConverted] = useState(false)
  const [dirty, setDirty] = useState(false)
  const [saving, setSaving] = useState(false)
  const [askClose, setAskClose] = useState(false)
  const [aiOpen, setAiOpen] = useState(false)
  const [docked, setDocked] = useState(() => window.innerWidth >= 1024)

  const rootRef = useRef<HTMLDivElement | null>(null)
  const apiRef = useRef<ExcalidrawImperativeAPI | null>(null)
  const activeId = useRef(diagramId || '')
  const updatedAt = useRef<string | undefined>(undefined)
  const savedState = useRef('')
  const seedRef = useRef(seed)
  const inserts = useRef(0)

  useEffect(() => {
    let alive = true
    const load = async (): Promise<StartScene> => {
      if (!diagramId) return seedRef.current ? seedScene(seedRef.current) : { elements: [], files: [] }
      const dto = await diagramApi.get(diagramId, noteId)
      if (alive) {
        setTitle(dto.title || '未命名图表')
        setConverted(dto.kind === 'x6')
        updatedAt.current = dto.updated_at
      }
      return storedScene(dto)
    }
    load().then(
      (s) => {
        if (!alive) return
        setStart({ ...s, elements: restoreElements(s.elements as ExcalidrawElement[], null, { repairBindings: true }) })
        if (s.unsaved) setDirty(true)
      },
      (e) => alive && setLoadErr(String(e?.message || e)),
    )
    return () => {
      alive = false
    }
  }, [diagramId, noteId])

  const stateKey = (elements: readonly ExcalidrawElement[], background: string) => `${getSceneVersion(elements)}|${background}`

  const save = useCallback(
    async (closeAfter: boolean) => {
      const api = apiRef.current
      if (!api || saving) return
      setSaving(true)
      try {
        const elements = api.getSceneElements()
        const appState = api.getAppState()
        const key = stateKey(api.getSceneElementsIncludingDeleted(), appState.viewBackgroundColor)
        const files = await usedFiles(elements, api.getFiles())
        const preview = await previewSVG(elements, appState, files)
        const payload = {
          note_id: noteId,
          title: title.trim() || '未命名图表',
          kind: 'excalidraw' as const,
          scene: sceneJSON(elements, appState, files),
          preview_svg: preview.svg,
          width: preview.width,
          height: preview.height,
          expected_updated_at: updatedAt.current,
        }
        const saved = activeId.current ? await diagramApi.update(activeId.current, payload) : await diagramApi.create(payload)
        activeId.current = saved.id
        updatedAt.current = saved.updated_at
        savedState.current = key
        setConverted(false)
        setDirty(stateKey(api.getSceneElementsIncludingDeleted(), api.getAppState().viewBackgroundColor) !== key)
        onSaved(saved)
        if (closeAfter) onClose()
      } catch (e: any) {
        notify?.('保存画板失败：' + (e?.message || e), true)
      } finally {
        setSaving(false)
      }
    },
    [noteId, notify, onClose, onSaved, saving, title],
  )

  // Ctrl/Cmd+S saves to the note instead of Excalidraw's "save to disk".
  const saveRef = useRef(save)
  saveRef.current = save
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 's') {
        e.preventDefault()
        e.stopPropagation()
        void saveRef.current(false)
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [])

  const sidebarWidth = () => (docked ? rootRef.current?.querySelector('.sidebar')?.getBoundingClientRect().width || 0 : 0)

  /** Shows the whole board in the part of the canvas no panel covers, without magnifying small boards. */
  const fitBoard = (animate = false) =>
    apiRef.current?.scrollToContent(undefined, {
      fitToViewport: true,
      viewportZoomFactor: 0.9,
      maxZoom: 1,
      animate,
      canvasOffsets: { top: TOOLBAR_HEIGHT, left: PANEL_WIDTH, right: sidebarWidth() + 16, bottom: TOOLBAR_HEIGHT },
    })

  /** Adds elements through Excalidraw's own drop handling, which gives them fresh IDs, keeps groups and
   *  bindings, selects them and makes the insert one undo step. at is the center, in client coordinates;
   *  by default the middle of the visible canvas, a little further for each shape so they do not stack. */
  const insert = (elements: readonly ExcalidrawElement[], at?: { x: number; y: number }) => {
    const canvas = rootRef.current?.querySelector('canvas.interactive')
    if (!canvas) return
    const data = new DataTransfer()
    data.setData(MIME_TYPES.excalidrawlib, libraryPayload(elements as any))
    const r = canvas.getBoundingClientRect()
    const step = (inserts.current++ % 8) * 24
    const center = at || { x: (r.left + r.right - sidebarWidth()) / 2 + step, y: r.top + r.height / 2 + step }
    canvas.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: data, clientX: center.x, clientY: center.y }))
  }

  /** Adds a whole board below what is already drawn. */
  const insertIR = async (ir: DiagramIR) => {
    const { elements } = await boardScene(layoutIR(ir))
    const api = apiRef.current
    if (!api) return
    const existing = api.getSceneElements()
    let at: { x: number; y: number } | undefined
    if (existing.length) {
      const [minX, , , maxY] = getCommonBounds(existing)
      const [x1, y1, x2, y2] = getCommonBounds(elements)
      at = sceneCoordsToViewportCoords({ sceneX: minX + (x2 - x1) / 2, sceneY: maxY + 80 + (y2 - y1) / 2 }, api.getAppState())
    }
    insert(elements, at)
    setTimeout(() => fitBoard(true), 80)
  }

  const requestClose = () => {
    if (dirty && !saving) setAskClose(true)
    else if (!saving) onClose()
  }

  return createPortal(
    <div ref={rootRef} className="dgm-editor fixed inset-0 z-[1150] flex flex-col bg-canvas text-ink" role="dialog" aria-modal="true" aria-label="编辑画板">
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-hairline bg-surface px-3">
        <input
          value={title}
          onChange={(e) => {
            setTitle(e.target.value)
            setDirty(true)
          }}
          placeholder="图表标题"
          aria-label="图表标题"
          className="h-8 w-56 min-w-0 rounded-md border border-transparent bg-transparent px-2 text-sm font-medium outline-none hover:border-hairline focus:border-primary"
        />
        <span className="truncate text-[11px] text-muted">
          {saving ? '保存中…' : converted ? '旧版画板已转换为新格式，保存后生效' : dirty ? '有未保存修改' : activeId.current ? '已保存' : ''}
        </span>
        <div className="ml-auto flex items-center gap-2">
          <button type="button" disabled={!start} onClick={() => setAiOpen(true)} className="flex h-8 items-center gap-1 rounded-lg px-2.5 text-xs text-body hover:bg-surface-strong disabled:opacity-50">
            <Sparkles className="h-3.5 w-3.5" />
            AI 绘图
          </button>
          <button
            type="button"
            disabled={saving || !start}
            onClick={() => void save(true)}
            className="flex h-8 items-center gap-1 rounded-lg bg-primary px-3.5 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
          >
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存并关闭
          </button>
          <button type="button" title="关闭" onClick={requestClose} className="flex h-8 w-8 items-center justify-center rounded-lg text-muted hover:bg-surface-strong hover:text-ink">
            <X className="h-4 w-4" />
          </button>
        </div>
      </header>

      <div className="relative min-h-0 flex-1">
        {loadErr ? (
          <div className="flex h-full items-center justify-center text-sm text-rose-500">加载画板失败：{loadErr}</div>
        ) : !start ? (
          <div className="flex h-full items-center justify-center gap-2 text-sm text-muted">
            <Loader2 className="h-4 w-4 animate-spin" />
            加载画板…
          </div>
        ) : (
          <Excalidraw
            langCode="zh-CN"
            autoFocus
            aiEnabled={false}
            name={title}
            excalidrawAPI={(api) => {
              apiRef.current = api
              if (start.elements.length) setTimeout(fitBoard, 50) // after the sidebar is laid out
            }}
            initialData={{
              elements: start.elements,
              files: Object.fromEntries(start.files.map((f) => [f.id, f])),
              appState: {
                ...start.appState,
                theme: darkMode ? 'dark' : 'light',
                openSidebar: window.innerWidth >= 1024 ? { name: SIDEBAR } : null,
              },
              scrollToContent: true,
            }}
            onChange={(elements, appState) => {
              const key = stateKey(elements, appState.viewBackgroundColor)
              if (!savedState.current) savedState.current = key
              else if (key !== savedState.current) setDirty(true)
            }}
            UIOptions={{ canvasActions: { saveToActiveFile: false, toggleTheme: true } }}
            renderTopRightUI={() => (
              <Sidebar.Trigger name={SIDEBAR} title="图形库" icon={<LayoutGrid className="h-4 w-4" />}>
                图形库
              </Sidebar.Trigger>
            )}
          >
            <MainMenu>
              <MainMenu.DefaultItems.LoadScene />
              <MainMenu.DefaultItems.Export />
              <MainMenu.DefaultItems.SaveAsImage />
              <MainMenu.DefaultItems.SearchMenu />
              <MainMenu.DefaultItems.Help />
              <MainMenu.DefaultItems.ClearCanvas />
              <MainMenu.Separator />
              <MainMenu.DefaultItems.ToggleTheme />
              <MainMenu.DefaultItems.ChangeCanvasBackground />
            </MainMenu>
            <Sidebar name={SIDEBAR} docked={docked} onDock={setDocked}>
              <Sidebar.Header>图形库</Sidebar.Header>
              <LibraryPanel onInsert={insert} onTemplate={(ir) => void insertIR(ir)} />
            </Sidebar>
          </Excalidraw>
        )}

        {askClose && (
          <div className="absolute inset-0 z-[1190] flex items-center justify-center bg-black/40">
            <div className="w-80 rounded-xl border border-hairline bg-canvas p-4 shadow-2xl">
              <div className="text-sm font-medium">画板还没有保存</div>
              <div className="mt-4 flex justify-end gap-2 text-xs">
                <button type="button" onClick={onClose} className="h-8 rounded-lg px-3 text-rose-500 hover:bg-rose-500/10">
                  放弃修改
                </button>
                <button type="button" onClick={() => setAskClose(false)} className="h-8 rounded-lg px-3 text-body hover:bg-surface-strong">
                  继续编辑
                </button>
                <button
                  type="button"
                  autoFocus
                  onClick={() => {
                    setAskClose(false)
                    void save(true)
                  }}
                  className="h-8 rounded-lg bg-primary px-3 font-medium text-white hover:opacity-90"
                >
                  保存并关闭
                </button>
              </div>
            </div>
          </div>
        )}
      </div>

      {aiOpen && (
        <AiDiagramDialog
          noteId={noteId}
          lockTarget="excalidraw"
          darkMode={darkMode}
          onClose={() => setAiOpen(false)}
          onInsertBoard={(ir) => {
            setAiOpen(false)
            void insertIR(ir)
          }}
        />
      )}
    </div>,
    document.body,
  )
}
