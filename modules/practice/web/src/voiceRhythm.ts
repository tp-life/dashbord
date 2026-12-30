/** 英语和岗位口语回听。只在浏览器分析当前单声道采样的响度，不转写、提取声纹或推断发音分数。 */
type Pause = { start: number; end: number }

/** voiceRhythm 接收 16 kHz 小端有符号 16 位音频 Uint8Array，返回音量概览和句中低音量区间（秒）。
 * 录音太轻或没有可用采样时不建议停顿位置。忽略末尾不足 20 毫秒的残片，不抛出越界错误。
 */
export function voiceRhythm(samples: Uint8Array) {
  const view = new DataView(samples.buffer, samples.byteOffset, samples.byteLength)
  const frames: number[] = []
  let clipped = 0
  for (let offset = 0; offset + 640 <= view.byteLength; offset += 640) {
    let energy = 0
    for (let i = offset; i < offset + 640; i += 2) {
      const level = view.getInt16(i, true) / 32768
      energy += level * level
      if (Math.abs(level) > 0.995) clipped++
    }
    frames.push(Math.sqrt(energy / 320))
  }
  // 用较响的常见帧作为参考，避免一个碰麦尖峰让整句看起来像停顿。低于噪声下限时只提示检查设备。
  const sorted = [...frames].sort((a,b) => a - b)
  const reference = sorted[Math.floor(sorted.length * 0.9)] ?? 0
  const quiet = reference < 0.008
  const threshold = Math.max(0.003, reference * 0.12)
  const pauses: Pause[] = []
  let previous = -1
  let voiced = 0
  for (let i = 0; !quiet && i < frames.length; i++) {
    if (frames[i] < threshold) continue
    // 连续 60 毫秒超过门限才作为有效片段，忽略孤立脉冲。只有两侧都有声音的 400 毫秒以上间隔才供回听。
    const start = i
    while (i + 1 < frames.length && frames[i + 1] >= threshold) i++
    if (i - start < 2) continue
    if (previous >= 0 && start - previous >= 20) pauses.push({ start: previous / 50, end: start / 50 })
    previous = i + 1
    voiced += previous - start
  }
  const bars: number[] = []
  const step = Math.max(1, Math.ceil(frames.length / 96))
  for (let i = 0; i < frames.length; i += step) {
    bars.push(Math.min(1, Math.max(...frames.slice(i, i + step)) / Math.max(0.02, reference * 1.5)))
  }
  return { quiet: quiet || !voiced, saturated: clipped > frames.length * 3.2, bars, pauses }
}
