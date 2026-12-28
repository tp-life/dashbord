import { useCallback, useEffect, useRef, useState } from 'react'
import { FolderOpen, Hammer, Loader2, Pin, Trash2, Upload } from 'lucide-react'
import { api, formatBytes, formatTime, wsUrl } from '../runtime'
import type { ConfirmState } from '../runtime'
import type { Artifact, Project } from '../runtime'
import { Pill, Tag } from '../runtime'
import { FolderPickerModal } from './FolderPickerModal'

/** Versioned local artifacts of a deploy project: build, collect, import, upload, pin, delete. */
export function ArtifactLibrary({
  project: p,
  onNotify,
  onRequestConfirm,
}: {
  project: Project
  onNotify: (msg: string, isError?: boolean) => void
  onRequestConfirm: (state: ConfirmState) => void
}) {
  const [arts, setArts] = useState<Artifact[]>([])
  const [building, setBuilding] = useState(false)
  const [buildPlatform, setBuildPlatform] = useState('amd64')
  const [showLog, setShowLog] = useState(false)
  const [buildLogFailed, setBuildLogFailed] = useState(false)
  const [buildLogs, setBuildLogs] = useState<string[]>([])
  const [picking, setPicking] = useState(false)

  const loadArtifacts = useCallback(async () => {
    try {
      setArts(await api<Artifact[]>(`/api/projects/${p.id}/artifacts`))
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }, [p.id, onNotify])
  useEffect(() => {
    loadArtifacts()
  }, [loadArtifacts])

  const buildWsRef = useRef<WebSocket | null>(null)
  useEffect(() => () => {
    const ws = buildWsRef.current
    if (ws) {
      ws.onclose = null
      ws.onerror = null
      ws.onmessage = null
      ws.close()
      buildWsRef.current = null
    }
  }, [p.id])

  const buildArchiveOnly = (_p: Project, arch: string, skipBuild = false) => {
    if (buildWsRef.current) {
      buildWsRef.current.onclose = null
      buildWsRef.current.close()
      buildWsRef.current = null
    }
    setBuilding(true)
    setShowLog(true)
    setBuildLogFailed(false)
    setBuildLogs([skipBuild ? `开始直接打包 ${p.name} 本机目录入库（跳过构建）...` : `开始为 ${p.name} 执行本地构建并归档 (arch=${arch})...`])
    let settled = false
    const ws = new WebSocket(wsUrl(`/api/projects/${p.id}/ws/build`))
    buildWsRef.current = ws
    ws.onopen = () => ws.send(JSON.stringify({ arch, skip_build: skipBuild, notes: skipBuild ? '跳过构建直接打包入库' : '手动构建入库' }))
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'log') {
          setBuildLogs((prev) => [...prev, `[${msg.stage}] ${msg.message}`])
        } else if (msg.type === 'done') {
          settled = true
          buildWsRef.current = null
          ws.close()
          setBuildLogs((prev) => [...prev, `>>> 归档完成: ${msg.artifact?.version}`])
          setBuilding(false)
          loadArtifacts()
          onNotify(`${p.name} 新产物已入库`)
        } else if (msg.type === 'error') {
          settled = true
          buildWsRef.current = null
          ws.close()
          setBuildLogs((prev) => [...prev, `[ERROR] ${msg.message}`])
          setBuilding(false)
          setBuildLogFailed(true)
          onNotify(msg.message, true)
        }
      } catch {
        // ignore
      }
    }
    ws.onerror = () => {
      if (settled) return
      settled = true
      buildWsRef.current = null
      setBuilding(false)
      setBuildLogFailed(true)
    }
    ws.onclose = () => {
      if (settled) return
      settled = true
      buildWsRef.current = null
      setBuildLogs((prev) => [...prev, '[ERROR] 构建连接意外断开'])
      setBuilding(false)
      setBuildLogFailed(true)
    }
  }

  const importLocalPath = async (chosenPath: string) => {
    try {
      await api(`/api/projects/${p.id}/artifacts/import-local`, {
        method: 'POST',
        body: JSON.stringify({ path: chosenPath, arch: 'any', notes: `导入本机路径: ${chosenPath}` }),
      })
      onNotify(`已直接打包入库（免手动压缩）: ${chosenPath}`)
      loadArtifacts()
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const uploadArtifact = async (file: File) => {
    const fd = new FormData()
    fd.append('file', file)
    fd.append('arch', 'any')
    fd.append('notes', `手动上传: ${file.name}`)
    try {
      await api(`/api/projects/${p.id}/artifacts/upload`, { method: 'POST', body: fd })
      onNotify(`已上传并归档 ${file.name}`)
      loadArtifacts()
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const togglePin = async (a: Artifact) => {
    await api(`/api/artifacts/${a.id}`, { method: 'PUT', body: JSON.stringify({ pinned: !a.pinned, notes: a.notes }) })
    loadArtifacts()
  }

  const deleteArtifact = (a: Artifact) => {
    onRequestConfirm({
      title: `删除归档包 · ${a.version}`,
      description: `确定从本地产物仓库删除版本 ${a.version} (${formatBytes(a.size_bytes)}) 吗？`,
      confirmLabel: '删除产物',
      danger: true,
      onConfirm: async () => {
        await api(`/api/artifacts/${a.id}`, { method: 'DELETE' })
        loadArtifacts()
      },
    })
  }

  return (
    <>
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-end gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {p.service_type !== 'legacy' && (
            <>
              <select
                value={buildPlatform}
                onChange={(e) => setBuildPlatform(e.target.value)}
                className="ui-input h-8 w-auto py-0 text-[12px]"
                title="构建目标平台（注入 TARGET_OS / TARGET_ARCH）"
              >
                <option value="amd64">Linux amd64</option>
                <option value="arm64">Linux arm64</option>
                <option value="darwin/arm64">macOS arm64 (Apple 芯片)</option>
                <option value="darwin/amd64">macOS amd64 (Intel)</option>
              </select>
              <button type="button" disabled={building} onClick={() => buildArchiveOnly(p, buildPlatform, false)} className="ui-btn ui-btn-primary h-8">
                {building ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Hammer className="h-3.5 w-3.5" />}
                构建并入库
              </button>
              <button
                type="button"
                disabled={building}
                onClick={() => buildArchiveOnly(p, 'any', true)}
                className="ui-btn h-8"
                title="不运行构建命令，直接把本机目录按映射规则收集入库"
              >
                跳过构建直接收集
              </button>
            </>
          )}
          <button type="button" onClick={() => setPicking(true)} className="ui-btn h-8">
            <FolderOpen className="h-3.5 w-3.5" /> 选本机目录 / 文件
          </button>
          <label className="ui-btn h-8 cursor-pointer">
            <Upload className="h-3.5 w-3.5" /> 上传文件
            <input
              type="file"
              className="hidden"
              onChange={(e) => {
                const f = e.target.files?.[0]
                if (f) uploadArtifact(f)
                e.target.value = ''
              }}
            />
          </label>
        </div>
      </div>

      {showLog && buildLogs.length > 0 && (
        <div className="ui-code overflow-hidden rounded-md border border-hairline">
          <div className="flex items-center justify-between border-b border-hairline-soft px-3 py-1.5 text-[12px]">
            <span className={buildLogFailed ? 'font-medium text-tone-error' : 'text-muted'}>
              {building ? '正在执行…' : buildLogFailed ? '构建 / 打包失败（完整日志如下）' : '执行日志'}
            </span>
            {!building && (
              <button type="button" onClick={() => setShowLog(false)} className="text-muted hover:text-ink">
                关闭日志
              </button>
            )}
          </div>
          <pre className="max-h-56 overflow-y-auto whitespace-pre-wrap p-3 font-mono text-[12px] leading-relaxed text-body">{buildLogs.join('\n')}</pre>
        </div>
      )}

      {arts.length === 0 ? (
        <div className="rounded-md border border-dashed border-hairline py-6 text-center text-[13px] text-muted">暂无本地归档包</div>
      ) : (
        <ul className="divide-y divide-hairline-soft overflow-hidden rounded-md border border-hairline bg-canvas">
          {arts.map((a) => (
            <li key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="font-mono text-[13px] font-medium text-ink">{a.version}</span>
                  <Tag mono>{a.arch}</Tag>
                  <Tag>{a.source_type}</Tag>
                  {a.pinned && <Pill tone="warn">稳定交付版</Pill>}
                </div>
                <div className="mt-0.5 text-[12px] text-muted">
                  {a.notes || a.git_commit || '无备注'} · {formatBytes(a.size_bytes)} · {formatTime(a.created_at)}
                </div>
              </div>
              <div className="flex items-center gap-1">
                <button type="button" onClick={() => togglePin(a)} className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]">
                  <Pin className="h-3 w-3" /> {a.pinned ? '取消稳定版' : '标为稳定版'}
                </button>
                <button type="button" aria-label="删除产物" onClick={() => deleteArtifact(a)} className="ui-icon-btn h-7 w-7 hover:!text-tone-error">
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
      <FolderPickerModal
        open={picking}
        initialPath=""
        allowFile
        title="选择要直接入库的本机目录或文件（免手动压缩）"
        onClose={() => setPicking(false)}
        onSelect={(chosen) => importLocalPath(chosen)}
      />
    </>
  )
}
