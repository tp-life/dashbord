export const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent)
/** Name of the main modifier key on this platform. */
export const MOD_LABEL = IS_MAC ? '⌘' : 'Ctrl'
