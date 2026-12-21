// Re-export the shared Workbench UI Kit primitives so flagship Dashbord and standalone
// modules/shells share one single component implementation.
export {
  Card,
  EmptyState,
  MeterBar,
  MeterStat,
  Notice,
  Page,
  PageHeader,
  Pill,
  RowMenu,
  SearchField,
  Segmented,
  Sparkline,
  StatGrid,
  StatTile,
  StatusDot,
  Tag,
  Toolbar,
  useSamples,
  type MenuEntry,
} from '@workbench/ui'

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'
