import { useState } from 'react'
import { BookmarkPlus, Check, Headphones, Loader2, RefreshCw, X } from 'lucide-react'
import { openLink, useAudioPlayer, type UiLink } from '@workbench/shell'
import { api } from '../api'

interface BriefingSection {
  key: string
  title: string
  summary: string
  links?: Array<{ label: string; link: UiLink }>
}

interface BriefingData {
  date_key: string
  script: string
  sections: BriefingSection[]
  has_audio: boolean
  audio_url?: string
  generated_at: string
}

/**
 * Compact Morning Briefing trigger + expandable outline drawer (F4).
 * Plays audio straight into the 3-track Media Center without adding any new Home Widget ID.
 */
export function MorningBriefingBar() {
  const audio = useAudioPlayer()
  const [data, setData] = useState<BriefingData | null>(null)
  const [open, setOpen] = useState(false)
  const [loading, setLoading] = useState(false)
  const [savedDaily, setSavedDaily] = useState(false)
  const [err, setErr] = useState('')

  const triggerPlay = async (force = false) => {
    setLoading(true)
    setErr('')
    try {
      const res = await api<{ exists: boolean; briefing?: BriefingData }>('/api/briefing/generate', {
        method: 'POST',
        body: JSON.stringify({ force }),
      })
      if (res.briefing) {
        setData(res.briefing)
        setOpen(true)
        if (res.briefing.has_audio && res.briefing.audio_url) {
          audio.playTrack({
            articleId: `briefing:${res.briefing.date_key}`,
            audioUrl: res.briefing.audio_url,
            title: `晨间简报 · ${res.briefing.date_key}`,
            feedTitle: 'Dashbord 每日播报',
          })
        }
      }
    } catch (e: any) {
      setErr(e?.message || '生成晨间简报失败')
    } finally {
      setLoading(false)
    }
  }

  const saveToDaily = async () => {
    if (!data) return
    await api(`/api/briefing/${data.date_key}/to-daily-note`, { method: 'POST' })
    setSavedDaily(true)
    setTimeout(() => setSavedDaily(false), 2000)
  }

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-canvas/70 px-2.5 py-1.5 text-[12px]">
        <div className="flex items-center gap-1.5 text-ink">
          <Headphones className="h-3.5 w-3.5 text-primary" />
          <span className="font-medium">有声晨间简报</span>
          <span className="text-[11px] text-muted">聚合今日日程 / 闪卡 / 警示 / 行情 / 热点</span>
        </div>
        <div className="flex items-center gap-1">
          <button
            type="button"
            disabled={loading}
            onClick={() => void triggerPlay(false)}
            className="ui-btn ui-btn-primary h-7 px-2.5 text-[11px]"
          >
            {loading ? <Loader2 className="h-3 w-3 animate-spin" /> : <Headphones className="h-3 w-3" />}
            {data ? '播放今日简报' : '生成并收听'}
          </button>
          {data && (
            <button
              type="button"
              disabled={loading}
              onClick={() => void triggerPlay(true)}
              title="重新生成今日简报"
              className="ui-btn ui-btn-ghost h-7 px-1.5 text-[11px]"
            >
              <RefreshCw className="h-3 w-3" />
            </button>
          )}
        </div>
      </div>

      {err && <div className="text-[11px] text-tone-err">{err}</div>}

      {open && data && (
        <div className="space-y-2.5 rounded-lg border border-hairline bg-surface p-3 text-[12px]">
          <div className="flex items-center justify-between">
            <span className="font-medium text-ink">晨间简报大纲 · {data.date_key}</span>
            <div className="flex items-center gap-1">
              <button type="button" onClick={() => void saveToDaily()} className="ui-btn ui-btn-ghost h-6 px-2 text-[11px]">
                {savedDaily ? <Check className="h-3 w-3 text-tone-ok" /> : <BookmarkPlus className="h-3 w-3" />}
                {savedDaily ? '已存入每日笔记' : '存入每日笔记'}
              </button>
              <button type="button" onClick={() => setOpen(false)} className="ui-btn ui-btn-ghost h-6 w-6 p-0">
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
          <div className="space-y-1.5">
            {(data.sections || []).map((sec) => (
              <div key={sec.key} className="rounded-md bg-canvas/80 px-2.5 py-1.5">
                <div className="font-medium text-ink">{sec.title}</div>
                <div className="text-muted">{sec.summary}</div>
                {sec.links && sec.links.length > 0 && (
                  <div className="mt-1 flex flex-wrap gap-1.5">
                    {sec.links.map((lk, idx) => (
                      <button
                        key={idx}
                        type="button"
                        onClick={() => openLink(lk.link)}
                        className="text-[11px] text-tone-info hover:underline"
                      >
                        {lk.label} →
                      </button>
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}
