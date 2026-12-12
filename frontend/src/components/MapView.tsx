import * as maplibregl from 'maplibre-gl'
import 'maplibre-gl/dist/maplibre-gl.css'
// MapLibre locates its web worker next to its own module file, which no longer holds once Vite bundles it ("Worker failed to load").
// Hand it the worker's real URL explicitly (a self-contained file shipped in the package).
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?url'
import { MapboxOverlay } from '@deck.gl/mapbox'
import { ScatterplotLayer } from '@deck.gl/layers'
import { useEffect, useMemo, useRef, useState } from 'react'
import type { MapHandle } from './RadarLayers'
import type { Site, SiteForecast } from '../lib/api'
import { leadOf } from '../lib/api'
import { BAND_LABEL, css, markerStyle, pct } from '../lib/color'
import type { MarkerStyle } from '../lib/color'

// OpenFreeMap: free vector tiles, no account or API key. (The browser fetches style + tiles from tiles.openfreemap.org.)
maplibregl.setWorkerUrl(workerUrl)

const BASEMAP = 'https://tiles.openfreemap.org/styles/dark'
const BLANK: maplibregl.StyleSpecification = { version: 8, sources: {}, layers: [{ id: 'bg', type: 'background', paint: { 'background-color': '#0b1117' } }] }

interface Datum {
  id: number
  name: string
  position: [number, number]
  p35?: number
  p55?: number
  style: MarkerStyle
  has: boolean
}

interface Props {
  sites: Site[]
  forecasts: Map<number, SiteForecast>
  lead: number
  selectedId: number | null
  onSelect: (id: number) => void
  reduced: boolean
  /** px of the map covered by UI on the left/right, so fitting and flying keeps the target in the visible middle */
  inset: { left: number; right: number }
  /** hands the parent the map + a setter for layers drawn UNDER the markers (used by the radar; avoids React re-renders per frame) */
  onReady?: (h: MapHandle | null) => void
}

const easeInOut = (t: number) => (t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2)

export function MapView({ sites, forecasts, lead, selectedId, onSelect, reduced, inset, onReady }: Props) {
  const el = useRef<HTMLDivElement>(null)
  const mapRef = useRef<maplibregl.Map | null>(null)
  const overlayRef = useRef<MapboxOverlay | null>(null)
  const fitted = useRef(false)
  const [hover, setHover] = useState<{ x: number; y: number; d: Datum } | null>(null)
  const [phase, setPhase] = useState(0)
  const [problem, setProblem] = useState<string | null>(null)
  const onSelectRef = useRef(onSelect)
  onSelectRef.current = onSelect
  const onReadyRef = useRef(onReady)
  onReadyRef.current = onReady

  const data = useMemo<Datum[]>(
    () =>
      sites.map((s) => {
        const e = leadOf(forecasts.get(s.id), lead)?.exceedance
        const p35 = e?.['35.5']
        const p55 = e?.['55.5']
        return { id: s.id, name: s.name, position: [s.lon, s.lat], p35, p55, style: markerStyle(p35, p55), has: p35 !== undefined }
      }),
    [sites, forecasts, lead],
  )
  const hot = useMemo(() => data.filter((d) => d.has && d.style.severity >= 0.5), [data])

  // --- map lifecycle
  useEffect(() => {
    let map: maplibregl.Map
    try {
      map = new maplibregl.Map({ container: el.current!, style: BASEMAP, center: [-120.5, 42.5], zoom: 4.8, attributionControl: false, pitchWithRotate: false, dragRotate: false })
    } catch (e) {
      setProblem('The map needs WebGL, which is unavailable in this browser. The site list and details still work.')
      return
    }
    mapRef.current = map
    if (import.meta.env.DEV) (window as unknown as { __plumeMap?: maplibregl.Map }).__plumeMap = map // dev-only debugging handle
    map.touchZoomRotate.disableRotation()
    let fellBack = false
    map.on('error', (ev) => {
      console.warn('[map]', ev.error?.message ?? ev)
      // style/tile fetch failure (offline, blocked): keep the markers on a plain background rather than a blank screen
      if (!fellBack && !map.isStyleLoaded()) {
        fellBack = true
        setProblem('Basemap tiles could not be loaded (offline or blocked). Markers are shown on a plain background.')
        map.setStyle(BLANK)
      }
    })
    // radar overlay first = drawn beneath the marker overlay
    const radarOverlay = new MapboxOverlay({ interleaved: false, layers: [] })
    map.addControl(radarOverlay as unknown as maplibregl.IControl)
    onReadyRef.current?.({ map, setRadarLayers: (layers) => radarOverlay.setProps({ layers }) })
    const overlay = new MapboxOverlay({ interleaved: false, layers: [], getCursor: ({ isHovering, isDragging }) => (isDragging ? 'grabbing' : isHovering ? 'pointer' : 'grab') })
    map.addControl(overlay as unknown as maplibregl.IControl)
    overlayRef.current = overlay
    return () => {
      onReadyRef.current?.(null)
      overlayRef.current = null
      mapRef.current = null
      map.remove()
    }
  }, [])

  // --- pulse on high-risk sites (continuous animation: skipped entirely for reduced motion, paused when the tab is hidden)
  useEffect(() => {
    if (reduced || hot.length === 0) return
    let raf = 0
    let last = 0
    const loop = (t: number) => {
      if (t - last > 33 && !document.hidden) {
        last = t
        setPhase((t % 2200) / 2200)
      }
      raf = requestAnimationFrame(loop)
    }
    raf = requestAnimationFrame(loop)
    return () => cancelAnimationFrame(raf)
  }, [reduced, hot.length])

  // --- deck layers
  useEffect(() => {
    const ms = reduced ? 0 : 450
    const picked = data.filter((d) => d.id === selectedId)
    const layers = [
      new ScatterplotLayer<Datum>({
        id: 'selected-ring',
        data: picked,
        getPosition: (d) => d.position,
        getRadius: (d) => d.style.radius + 7,
        radiusUnits: 'pixels',
        stroked: true,
        filled: false,
        lineWidthUnits: 'pixels',
        getLineWidth: 2.5,
        getLineColor: [255, 255, 255, 255],
        updateTriggers: { getRadius: lead },
        transitions: { getRadius: reduced ? 0 : 300 },
      }),
      new ScatterplotLayer<Datum>({
        id: 'pulse',
        data: hot,
        getPosition: (d) => d.position,
        getRadius: (d) => d.style.radius,
        radiusUnits: 'pixels',
        radiusScale: 1 + phase * 1.1,
        opacity: reduced ? 0 : 0.55 * (1 - phase),
        stroked: true,
        filled: false,
        lineWidthUnits: 'pixels',
        getLineWidth: 2,
        getLineColor: (d) => [...d.style.color, 255],
        updateTriggers: { getRadius: lead, getLineColor: lead },
      }),
      new ScatterplotLayer<Datum>({
        id: 'sites',
        data,
        pickable: true,
        getPosition: (d) => d.position,
        getRadius: (d) => d.style.radius,
        getFillColor: (d) => [...d.style.color, d.has ? 235 : 150],
        getLineColor: (d) => (d.has ? [255, 255, 255, 200] : [160, 168, 180, 150]),
        stroked: true,
        lineWidthUnits: 'pixels',
        getLineWidth: (d) => (d.id === selectedId ? 3 : 1.25),
        radiusUnits: 'pixels',
        updateTriggers: { getRadius: [lead], getFillColor: [lead], getLineWidth: [selectedId] },
        transitions: { getFillColor: { duration: ms, easing: easeInOut }, getRadius: { duration: ms, easing: easeInOut }, getLineWidth: { duration: reduced ? 0 : 200 } },
        onHover: (info) => setHover(info.object ? { x: info.x, y: info.y, d: info.object } : null),
        onClick: (info) => info.object && onSelectRef.current(info.object.id),
      }),
    ]
    overlayRef.current?.setProps({ layers })
  }, [data, hot, phase, selectedId, reduced, lead])

  // --- fit all sites once, then fly to the selection
  useEffect(() => {
    const map = mapRef.current
    if (!map || fitted.current || sites.length === 0) return
    const b = new maplibregl.LngLatBounds()
    sites.forEach((s) => b.extend([s.lon, s.lat]))
    map.fitBounds(b, { padding: { top: 70, bottom: 130, left: inset.left + 30, right: inset.right + 30 }, duration: 0, maxZoom: 9 })
    fitted.current = true
  }, [sites, inset.left, inset.right])

  useEffect(() => {
    const map = mapRef.current
    const s = sites.find((x) => x.id === selectedId)
    if (!map || !s) return
    const opts = { center: [s.lon, s.lat] as [number, number], zoom: Math.max(map.getZoom(), 7.2), padding: { left: inset.left, right: inset.right, top: 0, bottom: 90 } }
    if (reduced) map.jumpTo(opts)
    else map.flyTo({ ...opts, duration: 1100, essential: false, easing: easeInOut })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId])

  return (
    <div className="map-shell">
      <div ref={el} className="map" role="application" aria-label="Map of monitoring sites colored by smoke exceedance probability. The site list offers a keyboard alternative." />
      {problem && <p className="map-problem" role="status">{problem}</p>}
      {hover && (
        <div className="tip" style={{ left: hover.x + 14, top: hover.y + 14 }} role="tooltip">
          <b>{hover.d.name}</b>
          {hover.d.has ? (
            <>
              <span className={`band band-${hover.d.style.band}`}>{BAND_LABEL[hover.d.style.band]}</span>
              <div className="tip-row"><i style={{ background: css(hover.d.style.color) }} />P(&gt;35.5) <b>{pct(hover.d.p35!)}</b></div>
              <div className="tip-row"><i style={{ background: css(hover.d.style.color) }} />P(&gt;55.5) <b>{pct(hover.d.p55!)}</b></div>
              <span className="muted small">at +{lead} h · click for details</span>
            </>
          ) : (
            <span className="muted small">No forecast yet</span>
          )}
        </div>
      )}
    </div>
  )
}
