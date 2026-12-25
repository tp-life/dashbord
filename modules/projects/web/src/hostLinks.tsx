import { useEffect, useRef } from 'react'
import { useCapabilityAvailable } from '@workbench/shell'
import type { DeployFrontendCapabilities } from '@workbench-modules/deploy/contract'
import { Tag } from './runtime'
import { getProjectsContext } from './setup'

/*
 * What projects shows of 部署 without importing it (Phase 3D): machine links, the server-side folder
 * picker and the new-service editor go through deploy's capabilities; without 部署 a machine is plain
 * text and paths are typed in.
 */

type C<K extends keyof DeployFrontendCapabilities> = DeployFrontendCapabilities[K]

function call<K extends keyof DeployFrontendCapabilities>(id: K, req: C<K>['req']): Promise<C<K>['res']> {
  const ctx = getProjectsContext()
  if (!ctx) return Promise.reject(new Error('部署未开启'))
  return ctx.capabilities.call<C<K>['req'], C<K>['res']>(id, req, { timeoutMs: 24 * 3600_000 })
}

/** A machine name that opens it in 项目 · 机器 (deploy.show_host.v1). */
export function HostLink({ hostId, name, className }: { hostId?: string; name?: string; className?: string }) {
  const linked = useCapabilityAvailable('deploy.show_host.v1')
  if (!hostId || !name) return <span className={className}>{name || '（机器已删除）'}</span>
  if (!linked) return <span className={className}>{name}</span>
  return (
    <button
      type="button"
      title="在 项目 · 机器 中查看"
      onClick={(e) => {
        e.stopPropagation()
        void call('deploy.show_host.v1', { host_id: hostId, name }).catch(() => {})
      }}
      className={`text-left hover:text-tone-info hover:underline ${className || ''}`}
    >
      {name}
    </button>
  )
}

/**
 * The folder picker for when the desktop's native one is not there (chooseDirectory's fallback): opens
 * deploy's picker (deploy.pick_path.v1) while `open`; closes without a path when 部署 is off.
 */
export function FolderPickerModal({ open, initialPath, allowFile, title, onClose, onSelect }: { open: boolean; initialPath?: string; allowFile?: boolean; title?: string; onClose: () => void; onSelect: (path: string) => void }) {
  const cb = useRef({ onClose, onSelect })
  cb.current = { onClose, onSelect }
  useEffect(() => {
    if (!open) return
    let alive = true
    call('deploy.pick_path.v1', { initial_path: initialPath, allow_file: allowFile, title }).then(
      (r) => {
        if (!alive) return
        if (r.path) cb.current.onSelect(r.path)
        else cb.current.onClose()
      },
      () => alive && cb.current.onClose(),
    )
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  return null
}

/** Opens 部署's editor for a new service; the created project's id (null when cancelled or 部署 is off). */
export function createService(): Promise<string | null> {
  return call('deploy.open_service_editor.v1', { mode: 'create' }).then(
    (r) => r.project_id,
    () => null,
  )
}

const SERVICE_TYPES: Record<string, string> = { binary: '二进制', frontend: '前端静态', script: 'Python / Node', docker: 'Docker', legacy: '存量纳管' }

/** The service type of a deploy project (二进制, Docker…). */
export function ServiceTypeBadge({ type }: { type?: string }) {
  return <Tag>{SERVICE_TYPES[type || ''] || type || '部署'}</Tag>
}
