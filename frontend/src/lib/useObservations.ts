import { useCallback, useEffect, useState } from 'react'
import { ApiError, getObservations, type ObsPoint } from './api'

export interface ObsState {
  status: 'loading' | 'ready' | 'error'
  data: ObsPoint[]
  err?: string
}

/** Observed PM2.5 around a forecast issue time (24 h before to 12 h after), fetched by site id. */
export function useObservations(siteId: number, issue: string | undefined) {
  const [obs, setObs] = useState<ObsState>({ status: 'loading', data: [] })
  const load = useCallback(() => {
    if (!issue) return () => {}
    const ac = new AbortController()
    setObs((o) => ({ ...o, status: 'loading' }))
    const until = new Date(new Date(issue).getTime() + 12 * 3_600_000).toISOString()
    getObservations(siteId, until, 36, ac.signal)
      .then((data) => setObs({ status: 'ready', data }))
      .catch((e) => e.name !== 'AbortError' && setObs({ status: 'error', data: [], err: e instanceof ApiError ? e.message : 'Could not load observations.' }))
    return () => ac.abort()
  }, [siteId, issue])
  useEffect(() => load(), [load])
  return { obs, reload: load }
}
