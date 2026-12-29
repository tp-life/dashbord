/** 宿主的 AI 设置入口。朗读区复用内核接口表单，本机模型由宿主独立管理。 */
import { useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { Cloud, Cpu } from 'lucide-react'
import type { LiveEventClient } from '@workbench/sdk'
import { AISettingsPane } from '@workbench/shell/settings'
import { emitSettingsChanged, useLive, useShell } from './runtime'
import { previewVoice } from './voicePreview'
import { LocalModelsPanel } from './LocalModelsPanel'

const LABELS = {
  asrHint: '视频、播客没有字幕时，用 Whisper 等模型生成带时间轴的文字稿',
}

const PROXY = {
  title: '经本机代理（proxyd）请求',
  description: '开启后通过已启用的 proxyd 混合端口访问模型接口；使用国内直连或本地 Ollama 时请保持关闭',
}

const VOICE_GROUPS = [
  { id: 'local', label: '本机 NeuTTS', icon: Cpu },
  { id: 'cloud', label: '云端与自定义', icon: Cloud },
] as const

/** 仅记录本次打开设置页时展开的分组，不改变听书模式，也不写入偏好、同步或备份。 */
type VoiceGroup = typeof VOICE_GROUPS[number]['id'] | 'closed'

/**
 * 组合内核表单 children（ReactNode）和本机设置。configured 是首次加载时的接口状态，
 * onLeaveCloud 在离开云端时作废本次试听。返回朗读设置区，请求异常由各自表单处理。
 */
function VoiceSettings({ children, configured, onLeaveCloud }: {
  children: ReactNode
  configured: boolean
  onLeaveCloud: () => void
}) {
  const groupId = useId()
  // 仅初始化时跟随已有云端配置。编辑地址时即使暂时清空输入，也不能折叠分组或丢失焦点。
  const [expanded, setExpanded] = useState<VoiceGroup>(configured ? 'cloud' : 'closed')

  /** 点击分组标识 id 时展开对应内容，再次点击则收起。仅切换视图，无返回值或保存请求。 */
  function toggle(id: Exclude<VoiceGroup, 'closed'>) {
    if (expanded === 'cloud') onLeaveCloud()
    setExpanded(expanded === id ? 'closed' : id)
  }

  // 两组内容保持挂载，切换时保留接口草稿、本机下载凭据和任务进度。
  return (
    <section aria-labelledby={groupId} className="rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 id={groupId} className="text-[13px] font-medium text-ink">朗读声音</h3>
        <div role="group" aria-label="朗读声音设置" className="flex flex-wrap gap-1 rounded-lg bg-surface-sunken p-1">
          {VOICE_GROUPS.map(({ id, label, icon: Icon }) => (
            <button
              key={id}
              type="button"
              aria-controls={`${groupId}-${id}`}
              aria-expanded={expanded === id}
              onClick={() => toggle(id)}
              className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-[12px] font-medium transition-colors ${expanded === id ? 'bg-surface text-primary shadow-sm' : 'text-ink-soft hover:text-ink'}`}
            >
              <Icon className="h-3.5 w-3.5" aria-hidden="true" />
              {label}
            </button>
          ))}
        </div>
      </div>
      <div id={`${groupId}-local`} hidden={expanded !== 'local'}>
        <LocalModelsPanel visible={expanded === 'local'} />
      </div>
      <div id={`${groupId}-cloud`} hidden={expanded !== 'cloud'}>{children}</div>
    </section>
  )
}

/**
 * 无参数，创建一次云端试听会话。内核会先保存再试听，离开分组后旧保存回调必须失效。
 * 创建过程无副作用，播放错误仍由内核提示。
 */
function createPreview() {
  const session = {
    active: true,
    stop: previewVoice.stop,
    /** 接收试听文本和开始播放回调，返回完成信号。已离开的分组直接结束，其他错误交给内核。 */
    async play(text: string, onStart: () => void) {
      if (session.active) await previewVoice.play(text, onStart)
    },
  }
  return session
}

/** 无参数，返回设置视图。内核负责接口的保存与错误提示，本机操作独立生效。 */
export function AISettingsForm() {
  const { notify, confirm } = useShell()
  const { subscribe } = useLive()
  const events = useMemo<LiveEventClient>(() => ({ subscribe: (cb) => subscribe((m) => cb(m as any)) }), [subscribe])
  const [preview, setPreview] = useState(createPreview)

  // 会话替换或设置页卸载时，取消已发出的合成请求并释放播放资源。
  useEffect(() => {
    preview.active = true
    return () => {
      preview.active = false
      preview.stop()
    }
  }, [preview])

  return (
    <AISettingsPane
      onNotify={(msg, isError) => notify(msg, isError)}
      confirm={(o) =>
        new Promise<boolean>((resolve) =>
          confirm({ title: o.title, description: o.description || '', confirmLabel: o.confirmLabel, danger: o.danger, onConfirm: () => resolve(true), onCancel: () => resolve(false) }),
        )
      }
      events={events}
      onSaved={() => emitSettingsChanged('ai')}
      proxy={PROXY}
      voicePreview={preview}
      renderTTS={(fields, configured) => (
        <VoiceSettings configured={configured} onLeaveCloud={() => setPreview(createPreview())}>
          {fields}
        </VoiceSettings>
      )}
      usedBy="阅读、笔记、行情、热点、学习、源码、开发、周报与插件共用"
      labels={LABELS}
    />
  )
}
