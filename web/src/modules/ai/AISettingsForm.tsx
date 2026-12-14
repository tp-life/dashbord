import { useEffect, useState } from 'react'
import { AlertTriangle, CheckCircle2, Loader2, Sparkles, Trash2 } from 'lucide-react'
import { Field, Switch } from '../../ui/forms'
import { emitSettingsChanged, useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { aiApi, MODEL_PRESETS, type AIProvider, type AISettings } from './api'

/** Shared AI model settings used across reader, notes, market, hot, practice, codelab, devtools, weekly review and plugins. */
export function AISettingsForm() {
  const { notify, confirm } = useShell()
  const [s, setS] = useState<AISettings | null>(null)
  const [key, setKey] = useState('')
  const [asrKey, setAsrKey] = useState('')
  const [busy, setBusy] = useState<'' | 'save' | 'test' | 'clear'>('')
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)

  const load = () => {
    aiApi.settings().then(setS, (e) => notify('读取 AI 设置失败：' + e.message, true))
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useLiveEvent((ev) => {
    if (ev.type === 'preferences.changed') load()
  })

  if (!s) return <div className="ui-skeleton h-32 rounded-lg" />

  const preset = MODEL_PRESETS[s.provider]
  const set = <K extends keyof AISettings>(k: K, v: AISettings[K]) => setS({ ...s, [k]: v })
  const switchProvider = (p: AIProvider) =>
    setS({ ...s, provider: p, base_url: MODEL_PRESETS[p].base, model: MODEL_PRESETS[p].models[0] })

  const fields = () => ({
    provider: s.provider,
    base_url: s.base_url,
    model: s.model,
    effort: s.effort,
    via_proxy: Boolean(s.via_proxy),
    asr_base_url: s.asr_base_url || '',
    asr_model: s.asr_model || '',
  })

  const save = async (andTest: boolean) => {
    setBusy(andTest ? 'test' : 'save')
    setResult(null)
    try {
      const saved = await aiApi.save({ ...fields(), api_key: key, asr_api_key: asrKey })
      setS(saved)
      setKey('')
      setAsrKey('')
      emitSettingsChanged('ai')
      if (andTest) {
        const r = await aiApi.test()
        setResult({ ok: true, text: `连接正常（${r.model}，${(r.ms / 1000).toFixed(1)} 秒）：${r.reply}` })
      } else {
        notify('AI 模型设置已保存')
      }
    } catch (e: any) {
      setResult({ ok: false, text: e.message })
    } finally {
      setBusy('')
    }
  }

  const clearKey = () => {
    confirm({
      title: '清除已保存的 AI API Key？',
      description: '清除后所有模块的 AI 伴读、摘要、分析与周报生成将暂停，直到重新填写 API Key。',
      confirmLabel: '确认清除',
      danger: true,
      onConfirm: async () => {
        setBusy('clear')
        setResult(null)
        try {
          const saved = await aiApi.save({ ...fields(), clear_key: true })
          setS(saved)
          setKey('')
          emitSettingsChanged('ai')
          notify('已清除 AI API Key')
        } catch (e: any) {
          setResult({ ok: false, text: e.message })
        } finally {
          setBusy('')
        }
      },
    })
  }

  return (
    <div className="space-y-4 rounded-xl border border-hairline-soft bg-surface p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
          <Sparkles className="h-4 w-4 text-primary" />
          <span>语言模型连接</span>
        </div>
        <span className="text-[12px] text-muted">阅读、笔记、行情、热点、学习、源码、开发、周报与插件共用</span>
      </div>

      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="模型服务">
          <select className="ui-select" value={s.provider} onChange={(e) => switchProvider(e.target.value as AIProvider)}>
            <option value="anthropic">Claude（Anthropic API）</option>
            <option value="openai">OpenAI 兼容接口</option>
          </select>
        </Field>
        <Field label="模型">
          <input className="ui-input font-mono" value={s.model} onChange={(e) => set('model', e.target.value)} list="ai-models" />
          <datalist id="ai-models">
            {preset.models.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        </Field>
      </div>

      <Field label="接口地址" hint={preset.hint}>
        <input
          className="ui-input font-mono"
          value={s.base_url}
          onChange={(e) => set('base_url', e.target.value)}
          placeholder={s.provider === 'anthropic' ? '留空使用 https://api.anthropic.com' : 'https://api.deepseek.com/v1'}
        />
      </Field>

      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="API Key" hint={s.has_key ? '已加密保存（不会回传到浏览器）。留空保持不变。' : '使用本机主密钥 AES-256-GCM 加密保存。'}>
          <input
            className="ui-input font-mono"
            type="password"
            autoComplete="off"
            value={key}
            onChange={(e) => setKey(e.target.value)}
            placeholder={s.has_key ? '••••••••（已保存）' : 'sk-…'}
          />
        </Field>
        {s.provider === 'anthropic' && (
          <Field label="思考力度" hint="越高回答越周到，但更慢、更贵。">
            <select className="ui-select" value={s.effort} onChange={(e) => set('effort', e.target.value as AISettings['effort'])}>
              <option value="low">低（快）</option>
              <option value="medium">中（推荐）</option>
              <option value="high">高</option>
            </select>
          </Field>
        )}
      </div>

      <div className="flex items-center justify-between gap-3 rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5">
        <div>
          <div className="text-[13px] font-medium text-ink">经本机代理（proxyd）请求</div>
          <div className="text-[12px] text-muted">开启后通过已启用的 proxyd 混合端口访问模型接口；使用国内直连或本地 Ollama 时请保持关闭</div>
        </div>
        <Switch checked={Boolean(s.via_proxy)} onChange={(v) => set('via_proxy', v)} label="经 proxyd 代理请求" />
      </div>

      <details className="group rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5" open={Boolean(s.asr_base_url)}>
        <summary className="cursor-pointer list-none text-[13px] font-medium text-ink">
          语音转写（可选）
          <span className="ml-2 text-[12px] font-normal text-muted">
            {s.asr_base_url ? `已配置 · ${s.asr_model || 'whisper-1'}` : '视频、播客没有字幕时，用 Whisper 等模型生成带时间轴的文字稿'}
          </span>
        </summary>
        <div className="mt-3 space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="转写接口地址" hint="OpenAI 兼容的 /audio/transcriptions，例如 https://api.openai.com/v1 、https://api.groq.com/openai/v1 或本地 faster-whisper 服务。">
              <input
                className="ui-input font-mono"
                value={s.asr_base_url || ''}
                onChange={(e) => set('asr_base_url', e.target.value)}
                placeholder="留空不启用"
              />
            </Field>
            <Field label="转写模型">
              <input
                className="ui-input font-mono"
                value={s.asr_model || ''}
                onChange={(e) => set('asr_model', e.target.value)}
                placeholder="whisper-1"
                list="asr-models"
              />
              <datalist id="asr-models">
                {['whisper-1', 'whisper-large-v3', 'whisper-large-v3-turbo', 'FunAudioLLM/SenseVoiceSmall'].map((m) => (
                  <option key={m} value={m} />
                ))}
              </datalist>
            </Field>
          </div>
          <Field label="转写 API Key" hint={s.has_asr_key ? '已加密保存，留空保持不变。' : '留空则沿用上面的 API Key。'}>
            <div className="flex gap-2">
              <input
                className="ui-input font-mono"
                type="password"
                autoComplete="off"
                value={asrKey}
                onChange={(e) => setAsrKey(e.target.value)}
                placeholder={s.has_asr_key ? '••••••••（已保存）' : '与模型共用'}
              />
              {s.has_asr_key && (
                <button
                  type="button"
                  className="ui-btn ui-btn-ghost shrink-0 text-tone-error"
                  disabled={!!busy}
                  onClick={async () => {
                    try {
                      setS(await aiApi.save({ ...fields(), clear_asr_key: true }))
                      notify('已清除语音转写 API Key')
                    } catch (e: any) {
                      setResult({ ok: false, text: e.message })
                    }
                  }}
                >
                  清除
                </button>
              )}
            </div>
          </Field>
          <p className="text-[12px] leading-relaxed text-muted">
            只在你点「转写」时调用：音频交给上面的接口识别，单个文件最多 25 MB。视频需要本机装好 yt-dlp 才能取音频。
          </p>
        </div>
      </details>

      {result && (
        <div className={`flex items-start gap-2 rounded-md px-3 py-2 text-[12px] ${result.ok ? 'bg-tone-ok-soft text-tone-ok' : 'bg-tone-error-soft text-tone-error'}`}>
          {result.ok ? <CheckCircle2 className="mt-px h-3.5 w-3.5 shrink-0" /> : <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />}
          <span className="break-all">{result.text}</span>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <div>
          {s.has_key && (
            <button type="button" className="ui-btn ui-btn-ghost text-tone-error" disabled={!!busy} onClick={clearKey}>
              {busy === 'clear' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              清除 API Key
            </button>
          )}
        </div>
        <div className="flex gap-2">
          <button type="button" className="ui-btn" disabled={!!busy} onClick={() => save(false)}>
            {busy === 'save' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy || (!s.has_key && !key)} onClick={() => save(true)}>
            {busy === 'test' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存并测试
          </button>
        </div>
      </div>
    </div>
  )
}
