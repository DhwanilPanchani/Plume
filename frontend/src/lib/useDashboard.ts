import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, getLatest, getSites } from './api'
import type { Site, SiteForecast } from './api'

export interface DashState {
  status: 'loading' | 'ready' | 'error'
  sites: Site[]
  forecasts: Map<number, SiteForecast>
  updatedAt: Date | null
  /** the last refresh failed but earlier data is still shown */
  stale: ApiError | null
  error: ApiError | null
  refreshing: boolean
}

const REFRESH_MS = 5 * 60_000

export function useDashboard() {
  const [s, setS] = useState<DashState>({ status: 'loading', sites: [], forecasts: new Map(), updatedAt: null, stale: null, error: null, refreshing: false })
  const have = useRef(false)

  const load = useCallback(async () => {
    setS((p) => ({ ...p, refreshing: true }))
    try {
      const [sites, latest] = await Promise.all([getSites(), getLatest()])
      have.current = true
      setS({ status: 'ready', sites, forecasts: new Map(latest.map((f) => [f.site_id, f])), updatedAt: new Date(), stale: null, error: null, refreshing: false })
    } catch (e) {
      const err = e instanceof ApiError ? e : new ApiError('server', (e as Error).message)
      // keep showing earlier data if we have it; a full-screen error only when we never loaded anything
      setS((p) => (have.current ? { ...p, stale: err, refreshing: false } : { ...p, status: 'error', error: err, refreshing: false }))
    }
  }, [])

  useEffect(() => {
    void load()
    const t = setInterval(() => void load(), REFRESH_MS)
    const vis = () => !document.hidden && void load()
    document.addEventListener('visibilitychange', vis)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', vis)
    }
  }, [load])

  const retry = useCallback(() => {
    setS((p) => (p.status === 'error' ? { ...p, status: 'loading', error: null } : p))
    void load()
  }, [load])

  return { state: s, reload: load, retry }
}
