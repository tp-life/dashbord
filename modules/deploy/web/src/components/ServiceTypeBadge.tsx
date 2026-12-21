import { Tag } from '../runtime'

export function ServiceTypeBadge({ type }: { type: string }) {
  const label: Record<string, string> = { binary: '二进制', frontend: '前端静态', script: 'Python / Node', docker: 'Docker', legacy: '存量纳管' }
  return <Tag>{label[type] || type}</Tag>
}
