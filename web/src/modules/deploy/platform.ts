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

export type ScriptGroup = 'linux' | 'darwin' | 'any'

/** Sections of the init-script library, in display order. */
export const SCRIPT_GROUPS: { id: ScriptGroup; label: string; hint: string }[] = [
  { id: 'linux', label: 'Linux', hint: 'Debian / Ubuntu、RHEL 系等' },
  { id: 'darwin', label: 'macOS', hint: '通过 Homebrew 与 launchd' },
  { id: 'any', label: '通用', hint: '不限系统，或同时适用 Linux 与 macOS' },
]

/** Which section a script belongs to, from its platform tags. */
export function scriptGroup(platforms: string): ScriptGroup {
  const list = splitPlatforms(platforms)
  if (list.length === 0) return 'any'
  const mac = list.includes('darwin')
  const linux = list.some((p) => p !== 'darwin')
  if (mac && linux) return 'any'
  return mac ? 'darwin' : 'linux'
}

/** The host's SSH address is a Tailscale address (100.64.0.0/10, fd7a:115c:a1e0::/48, *.ts.net). */
export function isTailnetAddress(addr: string): boolean {
  const a = addr.trim().toLowerCase().replace(/\.$/, '')
  const m = /^100\.(\d+)\.\d+\.\d+$/.exec(a)
  if (m && Number(m[1]) >= 64 && Number(m[1]) <= 127) return true
  return a.startsWith('fd7a:115c:a1e0:') || a.endsWith('.ts.net')
}

/** Already on the tailnet: added through its Tailscale address, or the probe found Tailscale IPs. */
export function inTailnet(h: Host): boolean {
  return (h.tailscale_ips || []).length > 0 || isTailnetAddress(h.host)
}
