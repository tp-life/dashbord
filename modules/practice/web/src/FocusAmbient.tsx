/** 专注环境音只借用宿主的环境通道，不启动独立播放器。原音轨和临时选择只属于当前页面，排除在学习同步与备份之外。 */
import { useEffect, useRef, useState } from 'react'
import { getAudioMediaApi, getAudioMediaSnapshot, subscribeAudioMedia, type AudioMediaTrack } from '@workbench/shell'

const sounds = { rain: '雨声', waves: '海浪', white: '白噪音', brown: '棕噪音' }

/** FocusAmbient 接收当前会话标识，返回宿主环境音选择器。独立离线页没有播放器时隐藏入口，设备拒绝播放时保留计时。 */
export function FocusAmbient({ session }: { session: string }) {
  const [audio, refresh] = useState(getAudioMediaSnapshot)
  const [error, warn] = useState('')
  const prior = useRef<{ id: string; track: AudioMediaTrack | null } | null>(null)

  /** release 无参数，释放本次选择的音轨，无返回值。其他页面已经更换或停止音轨时让出控制权，绝不重新启动外部声音。 */
  function release() {
    const player = getAudioMediaApi()
    const previous = prior.current
    const state = getAudioMediaSnapshot()
    if (!previous || !player || state.ambientTrack?.id !== previous.id) {
      prior.current = null
      return
    }
    try {
      // 用户在宿主暂停后不可重新发声。播放器没有静默换轨能力，此时释放专注音轨并保持静音。
      if (previous.track && state.ambientPlaying) player.playAmbient(previous.track)
      else player.stopAmbient()
      prior.current = null
      warn('')
    } catch {
      // 音频设备断开不能阻断停点保存。保留原始音轨，页面仍打开时可以手动重试。
      warn('未能恢复原播放状态，请在宿主播放器检查。')
    }
  }

  useEffect(() => {
    const unsubscribe = subscribeAudioMedia(() => refresh(getAudioMediaSnapshot()))
    return () => { unsubscribe(); release() }
  }, [session])

  /** choose 接收本机预设名字符串，无返回值。切换本模块预设时保留最初的宿主音轨，防止退出时恢复到中间选项。 */
  function choose(name: keyof typeof sounds) {
    const player = getAudioMediaApi()
    const state = getAudioMediaSnapshot()
    if (!player || state.muted || !state.ambientVolume) return
    const id = 'practice/focus/' + session + '/' + name
    const previous = prior.current
    if (!previous || state.ambientTrack?.id !== previous.id) {
      // 宿主不能无声地还原一条暂停的音轨，保留暂停状态并提示用户先在原播放器做决定。
      if (state.ambientTrack && !state.ambientPlaying) return
      prior.current = { id, track: state.ambientTrack }
    } else prior.current = { id, track: previous.track }
    warn('')
    try { player.playAmbient({ id, title: sounds[name], synthPreset: name, subtitle: '专注学习' }) }
    catch {
      // 切换失败时原专注音轨可能仍在播放，退出时必须仍能认出它。
      if (getAudioMediaSnapshot().ambientTrack?.id !== id) prior.current = previous
      warn('暂时无法播放，请检查设备声音权限。')
    }
  }

  if (!getAudioMediaApi()) return null
  const owned = !!prior.current && audio.ambientTrack?.id === prior.current.id
  const paused = !owned && !!audio.ambientTrack && !audio.ambientPlaying
  return <details className="text-xs text-muted">
    <summary className="cursor-pointer py-1">环境音 · {audio.ambientTrack?.title || '未播放'}{audio.ducked && ' · 已自动降低音量'}</summary>
    <div className="flex flex-wrap items-center gap-2 py-2">
      {(Object.keys(sounds) as (keyof typeof sounds)[]).map(name => <button key={name} className="ui-btn ui-btn-sm"
        aria-pressed={owned && audio.ambientTrack?.synthPreset === name && audio.ambientPlaying}
        disabled={paused || audio.muted || !audio.ambientVolume} onClick={() => choose(name)}>{sounds[name]}</button>)}
      {owned && <button className="ui-btn ui-btn-sm" onClick={release}>恢复原播放状态</button>}
    </div>
    {audio.muted || !audio.ambientVolume ? '请先在宿主播放器取消静音或调高环境音量。' : paused ?
      '原环境音已暂停，请先在宿主播放器恢复或关闭。' : '沿用宿主音量，退出时恢复原环境音。'}
    {error && <p role="status">{error}</p>}
  </details>
}
