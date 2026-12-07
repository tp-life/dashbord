import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api } from '../api'
import { useLiveEvent } from './live'
import { BUILTIN_BY_ID } from './builtinModules'

export interface FeatureState {
  id: string
  title: string
  group: string
  desc: string
  locked: boolean
  default_enabled: boolean
  enabled: boolean
  affects?: string[]
  is_new?: boolean
  has_widgets?: boolean
}

interface FeaturesContextValue {
  features: FeatureState[]
  loaded: boolean
  enabled: (id: string) => boolean
  setFeature: (id: string, on: boolean) => Promise<FeatureState | undefined>
  reload: () => Promise<void>
}

const FeaturesContext = createContext<FeaturesContextValue | null>(null)

export function FeaturesProvider({ children }: { children: ReactNode }) {
  const [features, setFeatures] = useState<FeatureState[]>([])
  const [loaded, setLoaded] = useState(false)

  const reload = useCallback(async () => {
    try {
      const list = await api<FeatureState[]>('/api/features')
      setFeatures(Array.isArray(list) ? list : [])
      setLoaded(true)
    } catch {
      // Keep previous list if session expired
    }
  }, [])

  useEffect(() => {
    reload()
  }, [reload])

  useLiveEvent((m) => {
    if (m.type === 'features.changed' || m.type === 'reset') {
      reload()
    }
  })

  const byId = useMemo(() => new Map(features.map((f) => [f.id, f])), [features])

  const enabled = useCallback(
    (id: string) => {
      const f = byId.get(id)
      if (f) return f.locked || f.enabled
      const def = BUILTIN_BY_ID[id]
      if (def) return def.locked || def.defaultEnabled
      return true
    },
    [byId],
  )

  const setFeature = useCallback(async (id: string, on: boolean) => {
    const res = await api<{ ok: boolean; features?: FeatureState[] }>(`/api/features/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify({ enabled: on }),
    })
    if (Array.isArray(res.features)) {
      setFeatures(res.features)
      setLoaded(true)
      return res.features.find((f) => f.id === id)
    }
    await reload()
    return undefined
  }, [reload])

  const value = useMemo<FeaturesContextValue>(
    () => ({ features, loaded, enabled, setFeature, reload }),
    [features, loaded, enabled, setFeature, reload],
  )

  return <FeaturesContext.Provider value={value}>{children}</FeaturesContext.Provider>
}

export function useFeatures(): FeaturesContextValue {
  const ctx = useContext(FeaturesContext)
  if (!ctx) {
    return {
      features: [],
      loaded: false,
      enabled: (id: string) => BUILTIN_BY_ID[id]?.defaultEnabled ?? true,
      setFeature: async () => undefined,
      reload: async () => {},
    }
  }
  return ctx
}
