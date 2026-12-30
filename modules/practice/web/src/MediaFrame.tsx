// 视频截图属于用户按次请求的本机导出。只在授权后读取当前视频帧，不采集页面、字幕或文件信息，预览和下载均不进入学习同步或备份。
import { useEffect, useRef, useState } from 'react'
import { Dialog, Notice } from './runtime'
import { clockText, type Interval } from './mediaTimeline'

type FrameRequest = { video: HTMLVideoElement; at: number; bounds: Interval; url: string; close: () => void }

/** MediaFrame 接收已暂停的视频、申请时间、登记区间、本次原件地址和关闭回调，返回单张图片的授权与预览窗口。
 * 用户拒绝、录像受保护、切换文件或解码失败时均不产生下载。导出后由浏览器管理用户选择保存的副本。
 */
export function MediaFrame({ video, at, bounds, url, close }: FrameRequest) {
  const current = useRef<AbortController | null>(null)
  const address = useRef('')
  const [preview, show] = useState('')
  const [busy, wait] = useState(false)
  const [error, warn] = useState('')
  // 关闭、退出或撤权时立即作废待完成的编码。对象地址不能留到下一次打开窗口后继续使用。
  useEffect(() => () => {
    current.current?.abort()
    if (address.current) URL.revokeObjectURL(address.current)
  }, [])

  /** available 无参数，返回授权时刻是否仍在同一份可解码文件的登记范围内。末端为开区间，防止截取下一段首帧。 */
  function available() {
    return video.isConnected && video.currentSrc === url && video.paused && !video.seeking && !video.error &&
      !video.mediaKeys && video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA && video.videoWidth > 0 && video.videoHeight > 0 &&
      at >= bounds.start_ms && at < bounds.end_ms && Math.round(video.currentTime * 1000) === at
  }

  /** capture 无参数，单次授权后将当前视频帧异步编码为 PNG，返回空。浏览器拒绝解码、资源已改变或内存不足时提示重新选择。 */
  function capture() {
    if (current.current) return
    const controller = new AbortController()
    current.current = controller
    wait(true)
    const canvas = document.createElement('canvas')
    /** finish 接收可空的编码结果，返回空。编码期间再次检查权限和时间，丢弃已撤销的结果，及时释放大画布。 */
    function finish(blob: Blob | null) {
      canvas.width = canvas.height = 0
      if (controller.signal.aborted) return
      wait(false)
      if (!blob || !available()) {
        warn('当前画面已变化或无法截取，请关闭窗口并重新选择可用画面。')
        return
      }
      address.current = URL.createObjectURL(blob)
      show(address.current)
    }
    try {
      if (!available()) return finish(null)
      // 长边限制在 3840 像素，限制一次性解码与 PNG 编码占用，保持视频宽高比且不放大小尺寸画面。
      const ratio = Math.min(1,3840 / Math.max(video.videoWidth,video.videoHeight))
      canvas.width = Math.max(1,Math.round(video.videoWidth * ratio))
      canvas.height = Math.max(1,Math.round(video.videoHeight * ratio))
      const context = canvas.getContext('2d')
      if (!context) return finish(null)
      context.drawImage(video,0,0,canvas.width,canvas.height)
      canvas.toBlob(finish,'image/png')
    } catch { finish(null) }
  }

  return <Dialog open title="视频截图" onClose={close}>
    <div className="space-y-3 text-sm">
      <p>当前画面 · {clockText(at)}</p>
      <p className="text-muted">请确认你有权保存这一帧。仅在本机生成 PNG，长边最多 3840 像素。外置字幕和笔记不会进入图片，画面本身包含的文字会保留。</p>
      {preview && <img src={preview} className="mx-auto max-h-[45vh] max-w-full object-contain" alt="当前视频截图预览" />}
      {error && <Notice tone="warn">{error}</Notice>}
      <div className="flex flex-wrap justify-end gap-2">
        <button className="ui-btn" onClick={close}>{preview || error ? '关闭截图' : '取消截图'}</button>
        {preview ? <a className="ui-btn ui-btn-primary" href={preview} download={'frame-' + at + '.png'}>下载 PNG</a>
          : !error && <button className="ui-btn ui-btn-primary" disabled={busy} onClick={capture}>{busy ? '正在生成…' : '我有权保存，截取这一帧'}</button>}
      </div>
    </div>
  </Dialog>
}
