import type { PaletteKey } from './types'

export interface PaletteSwatch {
  key: PaletteKey
  label: string
  fill: string
  stroke: string
  text: string
  subtext: string
  headerFill: string
  groupFill: string
}

/** Feishu-inspired 8-color modern business palette (light semantic source). */
export const FEISHU_PALETTES: Record<PaletteKey, PaletteSwatch> = {
  blue: {
    key: 'blue',
    label: '飞书蓝',
    fill: '#eff5ff',
    stroke: '#3370ff',
    text: '#143066',
    subtext: '#4768a8',
    headerFill: '#dbe8ff',
    groupFill: 'rgba(239, 245, 255, 0.55)',
  },
  green: {
    key: 'green',
    label: '青翠绿',
    fill: '#ecfdf3',
    stroke: '#16a34a',
    text: '#14532d',
    subtext: '#3f7a56',
    headerFill: '#d1fae5',
    groupFill: 'rgba(236, 253, 243, 0.55)',
  },
  teal: {
    key: 'teal',
    label: '薄荷青',
    fill: '#ecfeff',
    stroke: '#0891b2',
    text: '#164e63',
    subtext: '#3b7488',
    headerFill: '#cffafe',
    groupFill: 'rgba(236, 254, 255, 0.55)',
  },
  amber: {
    key: 'amber',
    label: '暖阳橙',
    fill: '#fffbeb',
    stroke: '#d97706',
    text: '#78350f',
    subtext: '#9a5b25',
    headerFill: '#fef3c7',
    groupFill: 'rgba(255, 251, 235, 0.55)',
  },
  rose: {
    key: 'rose',
    label: '珊瑚红',
    fill: '#fff1f2',
    stroke: '#e11d48',
    text: '#881337',
    subtext: '#a6445f',
    headerFill: '#ffe4e6',
    groupFill: 'rgba(255, 241, 242, 0.55)',
  },
  purple: {
    key: 'purple',
    label: '优雅紫',
    fill: '#f5f3ff',
    stroke: '#7c3aed',
    text: '#4c1d95',
    subtext: '#6d47ab',
    headerFill: '#ede9fe',
    groupFill: 'rgba(245, 243, 255, 0.55)',
  },
  slate: {
    key: 'slate',
    label: '石板灰',
    fill: '#f8fafc',
    stroke: '#64748b',
    text: '#1e293b',
    subtext: '#475569',
    headerFill: '#e2e8f0',
    groupFill: 'rgba(248, 250, 252, 0.65)',
  },
  neutral: {
    key: 'neutral',
    label: '纯白线框',
    fill: '#ffffff',
    stroke: '#cbd5e1',
    text: '#1f2329',
    subtext: '#646a73',
    headerFill: '#f2f3f5',
    groupFill: 'rgba(255, 255, 255, 0.7)',
  },
}

export const PALETTE_LIST: PaletteSwatch[] = [
  FEISHU_PALETTES.blue,
  FEISHU_PALETTES.green,
  FEISHU_PALETTES.teal,
  FEISHU_PALETTES.amber,
  FEISHU_PALETTES.rose,
  FEISHU_PALETTES.purple,
  FEISHU_PALETTES.slate,
  FEISHU_PALETTES.neutral,
]

export function getPalette(key?: string): PaletteSwatch {
  if (key && key in FEISHU_PALETTES) return FEISHU_PALETTES[key as PaletteKey]
  return FEISHU_PALETTES.blue
}

export const EDGE_STROKE_DEFAULT = '#64748b'
export const EDGE_LABEL_FILL = '#334155'
export const CANVAS_FONT_FAMILY = '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif'

/** Detects whether the current note view / document is in dark theme. */
export function isDarkThemeActive(noteTheme?: string): boolean {
  if (noteTheme === 'dark') return true
  if (noteTheme && noteTheme !== 'default') return false
  if (typeof document === 'undefined') return false
  const root = document.documentElement
  return root.classList.contains('dark') || root.dataset.theme === 'dark'
}
