import { api } from '../api'

/** Scoped API tokens (接入令牌): machine-local, never synced; the secret is returned once on create. */
export interface APIToken {
  id: string
  name: string
  hint: string
  scopes: string[]
  created_at: string
  last_used_at?: string
}

export const tokenApi = {
  list: () => api<{ tokens: APIToken[] }>('/api/api-tokens').then((r) => r.tokens),
  create: (name: string, scopes: string[]) => api<{ token: APIToken; secret: string }>('/api/api-tokens', { method: 'POST', body: JSON.stringify({ name, scopes }) }),
  remove: (id: string) => api('/api/api-tokens/' + id, { method: 'DELETE' }),
}
