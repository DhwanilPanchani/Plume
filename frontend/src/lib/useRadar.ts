import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import { ApiError } from './api'
import { FrameCache, loadRadarManifest, RadarEngine, type Loaders, type RadarManifest } from './radar'

export type RadarLoad = { status: 'idle' | 'loading' | 'ready' | 'error'; error?: string; manifest?: RadarManifest }

/** The radar's React state. Nothing is fetched until the radar is switched on (then: the small manifest only; frames are lazy). */
export function useRadar(reduced: boolean, loaders?: Loaders) {
  const [enabled, setEnabled] = useState(false)
  const [smokeOn, setSmokeOn] = useState(true)
  const [windOn, setWindOn] = useState(true)
  const [load, setLoad] = useState<RadarLoad>({ status: 'idle' })
  const engineRef = useRef<RadarEngine | null>(null)
  const [, bump] = useReducer((x: number) => x + 1, 0)
  const lastBump = useRef(0)
  const abort = useRef<AbortController | null>(null)

  const fetchManifest = useCallback(() => {
    abort.current?.abort()
    const ac = (abort.current = new AbortController())
    setLoad({ status: 'loading' })
    loadRadarManifest(ac.signal)
      .then((manifest) => {
        const engine = new RadarEngine(manifest, new FrameCache(manifest, loaders), reduced)
        // throttle React renders to ~10 Hz while playing; the map layers read the engine directly and don't depend on React
        let wasPlaying = false
        engine.subscribe(() => {
          const now = performance.now()
          const changed = engine.playing !== wasPlaying // play/pause must always render at once; only per-frame ticks are throttled
          wasPlaying = engine.playing
          if (changed || !engine.playing || now - lastBump.current > 100) { lastBump.current = now; bump() }
        })
        engineRef.current?.cache.clear()
        engineRef.current = engine
        engine.scrubTo(0)
        setLoad({ status: 'ready', manifest })
      })
      .catch((e) => {
        if (e.name === 'AbortError') return
        console.warn('[radar]', e?.stack ?? e)
        setLoad({ status: 'error', error: e instanceof ApiError ? e.message : 'Could not load the radar archive.' })
      })
  }, [loaders, reduced])
  useEffect(() => () => abort.current?.abort(), []) // only on unmount: a status change must not cancel its own request

  // lazy: first time the radar is switched on
  useEffect(() => {
    if (enabled && load.status === 'idle') fetchManifest()
  }, [enabled, load.status, fetchManifest])

  useEffect(() => {
    const e = engineRef.current
    if (!e) return
    e.reduced = reduced
    if (reduced) e.pause()
    bump()
  }, [reduced, load.status])
  useEffect(() => { if (!enabled) engineRef.current?.pause() }, [enabled])

  return { enabled, setEnabled, smokeOn, setSmokeOn, windOn, setWindOn, load, engine: engineRef.current, retry: () => { setLoad({ status: 'idle' }) } }
}
export type Radar = ReturnType<typeof useRadar>
