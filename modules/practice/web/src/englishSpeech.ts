/** 英语学习只消费宿主的本机朗读接口。音色、临时音频与播放进度依赖当前设备，不写入学习记录、同步或备份。 */
import { api } from './runtime'

/** 只读取选择英语声音必需的公开字段。模型管理、安装路径与默认偏好仍由宿主负责。 */
interface SpeechStatus {
  ready: boolean
  installed: boolean
  enabled: boolean
  state: string
  voice: string
  voices?: { id: string; name: string; language: string }[]
}

export interface EnglishSpeech {
  voices: { id: string; name: string }[]
  hint: string
}

/** englishSpeech 接收页面取消信号 signal（AbortSignal），异步返回可用英文音色及不可用原因。请求失败向调用方抛错，绝不自行安装或开启模型。 */
export async function englishSpeech(signal: AbortSignal): Promise<EnglishSpeech> {
  const status = await api<SpeechStatus>('/api/local-models/tts/status', { signal, cache: 'no-store', timeoutMs: 5000 })
  if (!status.ready) {
    const hint = !status.installed ? '尚未安装 NeuTTS' : !status.enabled ? 'NeuTTS 未启用'
      : status.state === 'starting' ? 'NeuTTS 正在启动' : 'NeuTTS 暂不可用'
    return { voices: [], hint }
  }
  // 允许宿主按需启动。默认音色可能是中文，只在它属于英语清单时才优先选用。
  const voices = (status.voices ?? []).filter(v => v.id && /^en(?:-|$)/i.test(v.language))
  voices.sort((a, b) => Number(b.id === status.voice) - Number(a.id === status.voice))
  return { voices, hint: voices.length ? '' : 'NeuTTS 没有可用的英语音色' }
}

/** synthesizeEnglish 接收单句 text、英文音色标识 voice（均为 string）和取消信号 signal（AbortSignal）。
 * 返回 Promise<Blob> 供本次播放。只发送当前要读的文本，合成被拒绝、取消或响应不是音频时抛错，不转交其他服务。
 */
export async function synthesizeEnglish(text: string, voice: string, signal: AbortSignal): Promise<Blob> {
  const response = await fetch('/api/local-models/tts/speech', {
    method: 'POST', credentials: 'same-origin', signal,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text, voice, priority: 'high' }),
  })
  if (!response.ok || !response.headers.get('Content-Type')?.startsWith('audio/')) {
    throw new Error('NeuTTS 合成失败')
  }
  return response.blob()
}
