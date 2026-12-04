import {
  Activity,
  BarChart3,
  Bell,
  BookOpen,
  Bot,
  Calendar,
  Clock,
  Code2,
  Compass,
  FileText,
  Gamepad2,
  Github,
  Globe,
  Headphones,
  Heart,
  Home,
  Image,
  LayoutGrid,
  List,
  Mail,
  Music,
  Puzzle,
  Radio,
  Settings,
  Star,
  Tag,
  Target,
  Terminal,
  Timer,
  TrendingUp,
  Wallet,
  Zap,
} from 'lucide-react'
import { assetURL } from './runtime'
import type { PluginInfo } from './types'

/** lucide icons a manifest / setPageNav may name (kebab-case); anything else falls back to a puzzle piece. */
const ICONS: Record<string, any> = {
  activity: Activity,
  'bar-chart': BarChart3,
  bell: Bell,
  'book-open': BookOpen,
  bot: Bot,
  calendar: Calendar,
  clock: Clock,
  code: Code2,
  compass: Compass,
  'file-text': FileText,
  gamepad: Gamepad2,
  github: Github,
  globe: Globe,
  headphones: Headphones,
  heart: Heart,
  home: Home,
  image: Image,
  'layout-grid': LayoutGrid,
  list: List,
  mail: Mail,
  music: Music,
  puzzle: Puzzle,
  radio: Radio,
  settings: Settings,
  star: Star,
  tag: Tag,
  target: Target,
  terminal: Terminal,
  timer: Timer,
  'trending-up': TrendingUp,
  wallet: Wallet,
  zap: Zap,
}

/** Icon component for a manifest icon: a lucide name, or a package image path ("icon.svg"). */
export function pluginIcon(p: PluginInfo | undefined, name?: string): any {
  const n = name ?? p?.manifest.contributes?.page?.icon ?? p?.manifest.icon
  if (!n) return Puzzle
  if (p && /\.(svg|png|webp)$/i.test(n)) {
    const src = assetURL(p, n)
    const Img = ({ className }: { className?: string }) => <img src={src} alt="" className={className} draggable={false} />
    return Img
  }
  return ICONS[n] || Puzzle
}
