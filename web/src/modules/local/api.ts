import { api } from '../../api'
import type { LocalAction, LocalService, LocalSnapshot } from './types'

export const localApi = {
  control: (id: string, action: LocalAction) =>
    api<LocalSnapshot>(`/api/local/services/${id}/control`, { method: 'POST', body: JSON.stringify({ action }) }),
  create: (svc: Partial<LocalService>) => api<LocalSnapshot>('/api/local/services', { method: 'POST', body: JSON.stringify(svc) }),
  update: (id: string, svc: Partial<LocalService>) =>
    api<LocalSnapshot>(`/api/local/services/${id}`, { method: 'PUT', body: JSON.stringify(svc) }),
  /** Builds (spec.build), then restarts or starts the process; a failed build leaves it running. */
  rebuild: (id: string) => api<LocalSnapshot>(`/api/local/services/${id}/rebuild`, { method: 'POST' }),
  remove: (id: string, stop: boolean) => api(`/api/local/services/${id}${stop ? '?stop=1' : ''}`, { method: 'DELETE' }),
}

export const ACTION_LABEL: Record<LocalAction, string> = {
  start: '启动',
  stop: '停止',
  restart: '重启',
  enable: '设为开机自启',
  disable: '取消开机自启',
}
