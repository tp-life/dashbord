import { api } from '../../api'

export type AIProvider = 'anthropic' | 'openai'

export interface AISettings {
  provider: AIProvider
  base_url: string
  model: string
  effort: 'low' | 'medium' | 'high'
  via_proxy: boolean
  has_key: boolean
  /** Optional speech-to-text (OpenAI-compatible /audio/transcriptions); '' = not configured. */
  asr_base_url?: string
  asr_model?: string
  has_asr_key?: boolean
}

export interface AIMessage {
  role: 'user' | 'assistant'
  content: string
}

export const aiApi = {
  settings: () => api<AISettings>('/api/ai/settings'),
  save: (s: Omit<AISettings, 'has_key' | 'has_asr_key'> & { api_key?: string; clear_key?: boolean; asr_api_key?: string; clear_asr_key?: boolean }) => api<AISettings>('/api/ai/settings', { method: 'PUT', body: JSON.stringify(s) }),
  test: () => api<{ reply: string; model: string; ms: number }>('/api/ai/test', { method: 'POST' }),
}

/**
 * POSTs body to a server-sent-events endpoint of the panel and feeds each text delta to onDelta.
 * Resolves with the model name when the stream finishes; rejects with the server's message.
 */
export async function streamSSE(url: string, body: unknown, onDelta: (text: string) => void, signal?: AbortSignal): Promise<{ model: string }> {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  })
  if (!res.ok || !res.body) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json()).error || msg
    } catch {
      // ignore
    }
    const err = new Error(msg) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  const reader = res.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  let model = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    let i: number
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, i)
      buf = buf.slice(i + 2)
      for (const line of chunk.split('\n')) {
        if (!line.startsWith('data:')) continue
        const ev = JSON.parse(line.slice(5).trim())
        if (ev.error) throw new Error(ev.error)
        if (ev.delta) onDelta(ev.delta)
        if (ev.done) model = ev.model || ''
      }
    }
  }
  return { model }
}

/** POSTs to an SSE endpoint and hands every JSON event to onEvent (an {error} event rejects). */
export async function streamEvents(url: string, onEvent: (ev: any) => void, signal?: AbortSignal): Promise<void> {
  const res = await fetch(url, { method: 'POST', signal })
  if (!res.ok || !res.body) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json()).error || msg
    } catch {
      // ignore
    }
    const err = new Error(msg) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  const reader = res.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    let i: number
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, i)
      buf = buf.slice(i + 2)
      for (const line of chunk.split('\n')) {
        if (!line.startsWith('data:')) continue
        const ev = JSON.parse(line.slice(5).trim())
        if (ev.error) throw new Error(ev.error)
        onEvent(ev)
      }
    }
  }
}

export const MODEL_PRESETS: Record<AIProvider, { base: string; models: string[]; hint: string }> = {
  anthropic: {
    base: '',
    models: ['claude-opus-5-5', 'claude-sonnet-5-5', 'claude-haiku-5-5', 'claude-fable-5-2'],
    hint: '在 platform.claude.com 创建 API Key。接口地址留空即官方地址，用中转服务时再填写。',
  },
  openai: {
    base: 'https://api.deepseek.com/v1',
    models: ['deepseek-chat', 'deepseek-reasoner', 'qwen-plus', 'gpt-5'],
    hint: '任何兼容 OpenAI Chat Completions 的服务：DeepSeek、通义千问（dashscope 兼容模式）、Kimi、本地 Ollama（http://localhost:11434/v1）等。',
  },
}
