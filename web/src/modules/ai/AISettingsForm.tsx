import { useMemo } from 'react'
import type { LiveEventClient } from '@workbench/sdk'
import { AISettingsPane } from '@workbench/shell'
import { emitSettingsChanged, useShell } from '../../shell/context'
import { useLive } from '../../shell/live'
import { previewVoice } from '@workbench-modules/rss/listen/narrator'

const LABELS = {
  asrHint: '视频、播客没有字幕时，用 Whisper 等模型生成带时间轴的文字稿',
  ttsTitle: '朗读声音（听书，可选）',
  ttsHint: '文章和书架「听书」用的真人感声音；不配置时使用浏览器自带的声音',
}

const PROXY = {
  title: '经本机代理（proxyd）请求',
  description: '开启后通过已启用的 proxyd 混合端口访问模型接口；使用国内直连或本地 Ollama 时请保持关闭',
}

/** Shared AI model settings (the kernel AISettingsPane) used across reader, notes, market, hot, practice, codelab, devtools, weekly review and plugins. */
export function AISettingsForm() {
  const { notify, confirm } = useShell()
  const { subscribe } = useLive()
  const events = useMemo<LiveEventClient>(() => ({ subscribe: (cb) => subscribe((m) => cb(m as any)) }), [subscribe])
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
      voicePreview={previewVoice}
      usedBy="阅读、笔记、行情、热点、学习、源码、开发、周报与插件共用"
      labels={LABELS}
    />
  )
}
