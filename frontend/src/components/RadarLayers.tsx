import { BitmapLayer, LineLayer } from '@deck.gl/layers'
import type { Layer } from '@deck.gl/core'
import type * as maplibregl from 'maplibre-gl'
import { useEffect } from 'react'
import { mulberry32, ParticleSet, staticStreaks, timeScale, type RadarEngine, type Viewport } from '../lib/radar'

/** What MapView exposes so radar layers can be drawn UNDER the site markers without re-rendering React every frame. */
export interface MapHandle {
  map: maplibregl.Map
  setRadarLayers: (layers: Layer[]) => void
}

const SMOKE_OPACITY = 0.82
const PARTICLES = 2200 // per real frame; two sets exist only while crossfading, so at most ~4400 particles (26k trail segments)
const STILL_COLS = 56, STILL_ROWS = 40

interface Props {
  engine: RadarEngine
  handle: MapHandle
  smokeOn: boolean
  windOn: boolean
  reduced: boolean
}

/**
 * Draws the radar into the map's under-marker deck overlay: one BitmapLayer per real frame in play (opacity = its crossfade weight)
 * and one particle layer per real frame (each advected by ITS OWN wind field). Continuous rAF only while something moves.
 */
export function RadarLayers({ engine, handle, smokeOn, windOn, reduced }: Props) {
  useEffect(() => {
    const { map } = handle
    const sets = new Map<number, ParticleSet>()
    let raf = 0
    let last = performance.now()
    let dirty = true
    const mark = () => { dirty = true }
    const unsub = engine.subscribe(mark)
    map.on('moveend', mark)
    const b = engine.manifest.smoke.bounds
    const bounds: [number, number, number, number] = [b.west, b.south, b.east, b.north]

    const vp = (): Viewport => {
      const v = map.getBounds()
      return { west: v.getWest(), south: v.getSouth(), east: v.getEast(), north: v.getNorth() }
    }

    const build = (dtSec: number) => {
      const specs = engine.render()
      const view = vp()
      const ts = timeScale(map.getZoom(), map.getCenter().lat)
      const layers: Layer[] = []
      if (smokeOn) {
        for (const s of specs) {
          if (s.data.smoke) layers.push(new BitmapLayer({ id: `radar-smoke-${s.frame}`, image: s.data.smoke, bounds, opacity: SMOKE_OPACITY * s.opacity, parameters: { depthTest: false } }))
        }
      }
      const keep = new Set<number>()
      if (windOn) {
        for (const s of specs) {
          if (!s.data.wind) continue
          keep.add(s.frame)
          let seg
          if (reduced) {
            seg = staticStreaks(s.data.wind, view, STILL_COLS, STILL_ROWS, s.opacity, mulberry32(s.frame + 1), 0.5 * ts)
          } else {
            let ps = sets.get(s.frame)
            if (!ps) { ps = new ParticleSet(s.data.wind, PARTICLES); ps.reset(view); sets.set(s.frame, ps) }
            ps.step(dtSec * ts, view)
            seg = ps.segments(s.opacity)
          }
          layers.push(
            new LineLayer({
              id: `radar-wind-${s.frame}`,
              data: { length: seg.count, attributes: { getSourcePosition: { value: seg.source, size: 3 }, getTargetPosition: { value: seg.target, size: 3 }, getColor: { value: seg.color, size: 4, normalized: true } } },
              getWidth: 1.4,
              widthUnits: 'pixels',
              parameters: { depthTest: false },
            } as never),
          )
        }
      }
      for (const k of [...sets.keys()]) if (!keep.has(k)) sets.delete(k)
      handle.setRadarLayers(layers)
    }

    const loop = (t: number) => {
      const dt = Math.min(0.05, (t - last) / 1000)
      last = t
      if (!document.hidden) {
        engine.tick(dt * 1000)
        const moving = (windOn && !reduced) || engine.playing
        if (moving || dirty) { dirty = false; build(dt) }
      }
      raf = requestAnimationFrame(loop)
    }
    raf = requestAnimationFrame(loop)
    return () => {
      cancelAnimationFrame(raf)
      unsub()
      map.off('moveend', mark)
      handle.setRadarLayers([])
    }
  }, [engine, handle, smokeOn, windOn, reduced])
  return null
}
