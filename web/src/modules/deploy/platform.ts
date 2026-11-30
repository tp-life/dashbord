import type { Host } from '../../types'

/** OS families reported by the host probe (see internal/store/platform.go). */
export const OS_FAMILY_LABEL: Record<string, string> = {
  debian: 'Debian / Ubuntu',
  rhel: 'RHEL / CentOS / Fedora',
  arch: 'Arch',
  suse: 'SUSE',
  alpine: 'Alpine',
  linux: 'Linux',
  darwin: 'macOS',
}

/** Platform tags selectable on an init script; "" (none ticked) means any system. */
export const SCRIPT_PLATFORM_OPTIONS = [
  { value: 'linux', label: '任意 Linux' },
  { value: 'debian', label: 'Debian / Ubuntu' },
  { value: 'rhel', label: 'RHEL 系' },
  { value: 'darwin', label: 'macOS' },
]

export const isDarwin = (h?: Host | null) => h?.os_family === 'darwin'

export function platformsLabel(platforms: string): string {
  const list = splitPlatforms(platforms)
  if (list.length === 0) return '通用'
  return list.map((p) => (p === 'linux' ? 'Linux' : OS_FAMILY_LABEL[p] || p)).join(' / ')
}

export function splitPlatforms(platforms: string): string[] {
  return (platforms || '')
    .split(',')
    .map((p) => p.trim().toLowerCase())
    .filter(Boolean)
}

/** Mirrors store.PlatformMatches on the backend. */
export function scriptMatchesHost(platforms: string, family: string | undefined): boolean {
  const list = splitPlatforms(platforms)
  if (list.length === 0) return true
  const f = family || ''
  return list.some((p) => (f !== '' && p === f) || (p === 'linux' && f !== 'darwin') || (f === '' && p === 'debian'))
}
