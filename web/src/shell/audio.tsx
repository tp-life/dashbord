/*
 * The shell's audio player (main track, ambient soundscapes, chimes, positions, palette commands)
 * moved to @workbench/shell (kernel v0.4 C3 media services). Forwarder until C8; the article
 * source link comes from shell/hostConfig.ts.
 */
export {
  AUTO_DUCK_RATIO,
  AudioPlayerProvider,
  PLAYBACK_RATES,
  canOpenAudioTrackSource,
  formatAudioTime,
  getAudioMediaApi as getShellMediaApi,
  getAudioMediaSnapshot as getShellMediaSnapshot,
  getSavedAudioPosition,
  openAudioTrackSource,
  subscribeAudioMedia as subscribeShellMedia,
  useAudioPlayer,
  useAudioProgress,
  type AudioMediaTrack as MediaTrack,
  type AudioPlayerApi,
  type AudioProgress,
  type AudioStatus,
  type AudioTrack,
  type SavedAudioPosition,
  type SfxPreset,
  type ShellMediaSnapshot,
  type SynthPreset,
} from '@workbench/shell'
