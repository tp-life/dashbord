import { useEffect, useState } from 'react'
import { CheckCircle2, AlertTriangle, Loader2, Sparkles } from 'lucide-react'
import { Field } from '../../ui/forms'
import { useShell } from '../../shell/context'
import { aiApi, MODEL_PRESETS, type AIProvider, type AISettings } from './api'

/** Shared AI model settings (saved on their own; used by the reader and notes). */
export function AISettingsForm() {
  const { notify } = useShell()
  const [s, setS] = useState<AISettings | null>(null)
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState<'' | 'save' | 'test'>('')
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)
  useEffect(() => {
    aiApi.settings().then(setS, (e) => notify('读取 AI 设置失败：' + e.message, true))
  }, [notify])
  if (!s) return <div className="ui-skeleton h-24 rounded-md" />

  const preset = MODEL_PRESETS[s.provider]
  const set = <K extends keyof AISettings>(k: K, v: AISettings[K]) => setS({ ...s, [k]: v })
  const switchProvider = (p: AIProvider) => setS({ ...s, provider: p, base_url: MODEL_PRESETS[p].base, model: MODEL_PRESETS[p].models[0] })

  const save = async (andTest: boolean) => {
    setBusy(andTest ? 'test' : 'save')
    setResult(null)
    try {
      const saved = await aiApi.save({ provider: s.provider, base_url: s.base_url, model: s.model, effort: s.effort, api_key: key })
      setS(saved)
      setKey('')
      if (andTest) {
        const r = await aiApi.test()
        setResult({ ok: true, text: `连接正常（${r.model}，${(r.ms / 1000).toFixed(1)} 秒）：${r.reply}` })
      } else notify('AI 设置已保存')
    } catch (e: any) {
      setResult({ ok: false, text: e.message })
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="space-y-4 rounded-md border border-hairline p-4">
      <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
        <Sparkles className="h-4 w-4 text-primary" /> AI 模型
        <span className="font-normal text-muted">· 伴读、翻译、摘要，阅读和笔记共用</span>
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
        <input className="ui-input font-mono" value={s.base_url} onChange={(e) => set('base_url', e.target.value)} placeholder={s.provider === 'anthropic' ? '留空使用 https://api.anthropic.com' : 'https://api.deepseek.com/v1'} />
      </Field>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="API Key" hint={s.has_key ? '已保存（加密存储，不会回传到浏览器）。留空则保持不变。' : '加密保存在本机数据库里。'}>
          <input className="ui-input font-mono" type="password" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} placeholder={s.has_key ? '••••••••（已保存）' : 'sk-…'} />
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
      {result && (
        <div className={`flex items-start gap-2 rounded-md px-3 py-2 text-[12px] ${result.ok ? 'bg-tone-ok-soft text-tone-ok' : 'bg-tone-error-soft text-tone-error'}`}>
          {result.ok ? <CheckCircle2 className="mt-px h-3.5 w-3.5 shrink-0" /> : <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />}
          <span className="break-all">{result.text}</span>
        </div>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" className="ui-btn" disabled={!!busy} onClick={() => save(false)}>
          {busy === 'save' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          保存 AI 设置
        </button>
        <button type="button" className="ui-btn" disabled={!!busy || (!s.has_key && !key)} onClick={() => save(true)}>
          {busy === 'test' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          保存并测试
        </button>
      </div>
    </div>
  )
}
