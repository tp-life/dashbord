/**
 * Tiny shell-level coordination bus so Podcast (audio) and Video players never play over each other.
 * Whenever one starts playing, it claims playback and the other pauses/suspends automatically.
 */

export type MediaOwner = 'audio' | 'video' | 'listen'

const MEDIA_PLAY_EVENT = 'dashbord:media-play'

export function claimMediaPlayback(owner: MediaOwner) {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new CustomEvent<{ owner: MediaOwner }>(MEDIA_PLAY_EVENT, { detail: { owner } }))
}

export function onOtherMediaPlay(self: MediaOwner, onYield: () => void): () => void {
  if (typeof window === 'undefined') return () => {}
  const handler = (ev: Event) => {
    const detail = (ev as CustomEvent<{ owner?: MediaOwner }>).detail
    if (detail?.owner && detail.owner !== self) {
      onYield()
    }
  }
  window.addEventListener(MEDIA_PLAY_EVENT, handler)
  return () => window.removeEventListener(MEDIA_PLAY_EVENT, handler)
}
