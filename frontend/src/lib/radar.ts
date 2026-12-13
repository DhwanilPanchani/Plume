// Historical smoke + wind "radar" over the baked demo archive (see worker/plume_worker/bake.py). Everything here is pure logic with
// injectable loaders/RNG so it is unit-tested without a GPU: crossfade selection, wind sampling, particle advection, the lazy frame
// cache, and the playback engine.
//
// Rule that shapes all of it: the data is only ever REAL frames. Playback crossfades the *rendered opacity* of the previous and next
// real frame; no smoke or wind value is blended, interpolated or synthesised (each frame advects its own particles with its own field).
import { _request } from './api'
import { apiTarget, apiUrl as apiPath } from './config'

export interface Bounds { west: number; south: number; east: number; north: number }
export interface RadarFrameInfo { time: string; smoke: string; wind: string; lead_h: number; run: string }
export interface LegendStop { label: string; min_ugm3: number; rgb: [number, number, number] }
export interface RadarManifest {
  frame_count: number
  smoke: { bounds: Bounds; width: number; height: number; row_spacing: string; legend: LegendStop[] }
  wind: { bounds: Bounds; nx: number; ny: number; dlon: number; dlat: number }
  frames: RadarFrameInfo[]
}
/** coarse regular lat/lon wind grid; row 0 is the NORTH edge; cell centres at west+(i+.5)dlon, north-(j+.5)dlat; earth-relative m/s */
export interface WindGrid { nx: number; ny: number; west: number; north: number; dlon: number; dlat: number; u: Float32Array; v: Float32Array }
export interface RadarFrame { index: number; smoke: ImageBitmap | null; wind: WindGrid | null }

// ---------------------------------------------------------------------------------------------- crossfade (real frames only)
export interface Fade { a: number; b: number; alpha: number }
/** Playback position (a frame index, fractional while playing) -> the two REAL frames around it and the opacity weight of the second. */
export function crossfade(pos: number, n: number): Fade {
  const p = Math.min(Math.max(pos, 0), n - 1)
  const a = Math.floor(p)
  const b = Math.min(a + 1, n - 1)
  const alpha = b === a ? 0 : p - a
  return { a, b, alpha: alpha < 1e-6 ? 0 : alpha }
}
export interface LayerSpec { frame: number; opacity: number }
/** What to draw: one spec per REAL frame with its opacity weight. An exact timestamp yields exactly one spec at full opacity. */
export function layerSpecs(pos: number, n: number): LayerSpec[] {
  const { a, b, alpha } = crossfade(pos, n)
  return alpha === 0 ? [{ frame: a, opacity: 1 }] : [{ frame: a, opacity: 1 - alpha }, { frame: b, opacity: alpha }]
}

// ---------------------------------------------------------------------------------------------- wind sampling
export function parseWind(j: { nx: number; ny: number; west: number; north: number; dlon: number; dlat: number; u: number[]; v: number[] }): WindGrid {
  if (!j || j.u?.length !== j.nx * j.ny || j.v?.length !== j.nx * j.ny) throw new Error('malformed wind frame')
  return { nx: j.nx, ny: j.ny, west: j.west, north: j.north, dlon: j.dlon, dlat: j.dlat, u: Float32Array.from(j.u), v: Float32Array.from(j.v) }
}

/** Bilinear sample of the coarse grid at (lon, lat) -> [u, v] m/s, or null outside the grid. */
export function windAt(g: WindGrid, lon: number, lat: number): [number, number] | null {
  const x = (lon - g.west) / g.dlon
  const y = (g.north - lat) / g.dlat
  if (!(x >= 0 && x <= g.nx && y >= 0 && y <= g.ny)) return null
  const fx = Math.min(Math.max(x - 0.5, 0), g.nx - 1)
  const fy = Math.min(Math.max(y - 0.5, 0), g.ny - 1)
  const i0 = Math.floor(fx), j0 = Math.floor(fy)
  const i1 = Math.min(i0 + 1, g.nx - 1), j1 = Math.min(j0 + 1, g.ny - 1)
  const tx = fx - i0, ty = fy - j0
  const at = (a: Float32Array, i: number, j: number) => a[j * g.nx + i]
  const mix = (a: Float32Array) => (at(a, i0, j0) * (1 - tx) + at(a, i1, j0) * tx) * (1 - ty) + (at(a, i0, j1) * (1 - tx) + at(a, i1, j1) * tx) * ty
  return [mix(g.u), mix(g.v)]
}

// ---------------------------------------------------------------------------------------------- particles
export interface Viewport { west: number; south: number; east: number; north: number }
export const M_PER_DEG_LAT = 110_540
export const M_PER_DEG_LON_EQ = 111_320
/** meters per screen pixel at a zoom and latitude (Web Mercator, 512 px tiles as in MapLibre) */
export const metersPerPixel = (zoom: number, lat: number) => (40_075_016.686 * Math.cos((lat * Math.PI) / 180)) / (512 * Math.pow(2, zoom))
/** simulated seconds per real second chosen so that a 10 m/s wind moves ~60 px/s at ANY zoom (looks the same zoomed in or out) */
export const timeScale = (zoom: number, lat: number) => 6 * metersPerPixel(zoom, lat)

/** Advance one position by (u, v) m/s for `simSeconds`. Pure. */
export function advect(lon: number, lat: number, u: number, v: number, simSeconds: number): [number, number] {
  return [lon + (u * simSeconds) / (M_PER_DEG_LON_EQ * Math.cos((lat * Math.PI) / 180)), lat + (v * simSeconds) / M_PER_DEG_LAT]
}

export type Rng = () => number
export function mulberry32(seed: number): Rng {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

/** segment buffers in deck.gl binary-attribute layout */
export interface Segments { count: number; source: Float32Array; target: Float32Array; color: Uint8Array }

export const TRAIL = 6
export const MAX_AGE = 90 // steps (~1.5 s at 60 fps) before a particle is recycled somewhere else
export const SPEED_FULL = 15 // m/s at which a particle is drawn at full brightness

const clamp01 = (x: number) => Math.min(1, Math.max(0, x))

/** A set of particles advected by ONE real wind frame. Respawns on leaving the viewport, leaving the grid, or ageing out. */
export class ParticleSet {
  readonly n: number
  private pos: Float32Array // lon, lat
  private hist: Float32Array // ring buffer of the last TRAIL+1 positions per particle
  private head = 0
  private age: Float32Array
  constructor(public field: WindGrid, n: number, private rng: Rng = Math.random) {
    this.n = n
    this.pos = new Float32Array(n * 2)
    this.hist = new Float32Array(n * (TRAIL + 1) * 2)
    this.age = new Float32Array(n)
  }
  private spawn(i: number, vp: Viewport) {
    const w = Math.max(vp.west, this.field.west), e = Math.min(vp.east, this.field.west + this.field.nx * this.field.dlon)
    const n = Math.min(vp.north, this.field.north), s = Math.max(vp.south, this.field.north - this.field.ny * this.field.dlat)
    const ok = e > w && n > s
    const lon = ok ? w + this.rng() * (e - w) : this.field.west
    const lat = ok ? s + this.rng() * (n - s) : this.field.north
    this.pos[2 * i] = lon
    this.pos[2 * i + 1] = lat
    this.age[i] = this.rng() * MAX_AGE // staggered, so they don't all die together
    for (let k = 0; k <= TRAIL; k++) {
      this.hist[((i * (TRAIL + 1)) + k) * 2] = lon
      this.hist[((i * (TRAIL + 1)) + k) * 2 + 1] = lat
    }
  }
  /** (re)place every particle inside the viewport */
  reset(vp: Viewport) {
    for (let i = 0; i < this.n; i++) this.spawn(i, vp)
  }
  /** one animation step of `simSeconds` simulated seconds */
  step(simSeconds: number, vp: Viewport) {
    this.head = (this.head + 1) % (TRAIL + 1)
    for (let i = 0; i < this.n; i++) {
      let lon = this.pos[2 * i], lat = this.pos[2 * i + 1]
      const w = windAt(this.field, lon, lat)
      if (!w || this.age[i] >= MAX_AGE || lon < vp.west || lon > vp.east || lat < vp.south || lat > vp.north) {
        this.spawn(i, vp)
        lon = this.pos[2 * i]; lat = this.pos[2 * i + 1]
        this.age[i] = 0
        continue
      }
      ;[lon, lat] = advect(lon, lat, w[0], w[1], simSeconds)
      this.pos[2 * i] = lon
      this.pos[2 * i + 1] = lat
      this.age[i]++
      const o = ((i * (TRAIL + 1)) + this.head) * 2
      this.hist[o] = lon
      this.hist[o + 1] = lat
    }
  }
  position(i: number): [number, number] { return [this.pos[2 * i], this.pos[2 * i + 1]] }
  /** TRAIL segments per particle, brightness by wind speed, fading along the trail and in/out over the particle's life. */
  segments(opacity: number): Segments {
    const count = this.n * TRAIL
    const source = new Float32Array(count * 3), target = new Float32Array(count * 3), color = new Uint8Array(count * 4)
    let s = 0
    for (let i = 0; i < this.n; i++) {
      const w = windAt(this.field, this.pos[2 * i], this.pos[2 * i + 1])
      const speed = w ? Math.hypot(w[0], w[1]) : 0
      const life = Math.min(1, this.age[i] / 8, (MAX_AGE - this.age[i]) / 12)
      const base = (0.25 + 0.7 * clamp01(speed / SPEED_FULL)) * clamp01(life) * opacity
      for (let k = 0; k < TRAIL; k++) {
        const a = ((i * (TRAIL + 1)) + ((this.head - k + TRAIL + 1) % (TRAIL + 1))) * 2
        const b = ((i * (TRAIL + 1)) + ((this.head - k - 1 + 2 * (TRAIL + 1)) % (TRAIL + 1))) * 2
        target.set([this.hist[a], this.hist[a + 1], 0], s * 3)
        source.set([this.hist[b], this.hist[b + 1], 0], s * 3)
        color.set([235, 244, 255, Math.round(255 * base * (1 - k / TRAIL))], s * 4)
        s++
      }
    }
    return { count, source, target, color }
  }
}

/** Reduced-motion rendering: a still field of short streaks (direction + length encode the wind), nothing moves. Deterministic per frame. */
export function staticStreaks(field: WindGrid, vp: Viewport, cols: number, rows: number, opacity: number, rng: Rng, streakSeconds: number): Segments {
  const w = Math.max(vp.west, field.west), e = Math.min(vp.east, field.west + field.nx * field.dlon)
  const n = Math.min(vp.north, field.north), s = Math.max(vp.south, field.north - field.ny * field.dlat)
  const segs: number[][] = []
  if (e > w && n > s) {
    for (let r = 0; r < rows; r++) {
      for (let c = 0; c < cols; c++) {
        const lon = w + ((c + 0.2 + 0.6 * rng()) / cols) * (e - w), lat = s + ((r + 0.2 + 0.6 * rng()) / rows) * (n - s)
        const wd = windAt(field, lon, lat)
        if (!wd) continue
        const sp = Math.hypot(wd[0], wd[1])
        const [lon2, lat2] = advect(lon, lat, wd[0], wd[1], streakSeconds) // length ∝ speed
        segs.push([lon, lat, lon2, lat2, Math.round(255 * (0.3 + 0.65 * clamp01(sp / SPEED_FULL)) * opacity)])
      }
    }
  }
  const out: Segments = { count: segs.length, source: new Float32Array(segs.length * 3), target: new Float32Array(segs.length * 3), color: new Uint8Array(segs.length * 4) }
  segs.forEach((g, i) => {
    out.source.set([g[0], g[1], 0], i * 3)
    out.target.set([g[2], g[3], 0], i * 3)
    out.color.set([235, 244, 255, g[4]], i * 4)
  })
  return out
}

// ---------------------------------------------------------------------------------------------- lazy frame cache
export interface Loaders {
  smoke(url: string): Promise<ImageBitmap>
  wind(url: string): Promise<WindGrid>
}
const apiUrl = (kind: 'smoke' | 'wind', time: string) => apiPath(`/v1/raster/${kind}/${time}`)

export const defaultLoaders: Loaders = {
  async smoke(url) {
    const r = await fetch(url, { headers: apiTarget.headers })
    if (!r.ok) throw new Error(`smoke frame HTTP ${r.status}`)
    return createImageBitmap(await r.blob())
  },
  async wind(url) {
    const r = await fetch(url, { headers: apiTarget.headers })
    if (!r.ok) throw new Error(`wind frame HTTP ${r.status}`)
    return parseWind(await r.json())
  },
}

export type FrameStatus = 'idle' | 'loading' | 'ready' | 'error'

/** Loads frames on demand (never all 169), at most `concurrency` at a time, keeps the most recently used `max` in memory. */
export class FrameCache {
  private frames = new Map<number, RadarFrame>()
  private inflight = new Map<number, Promise<RadarFrame>>()
  private failed = new Set<number>()
  private queue: Array<() => void> = []
  private running = 0
  requests = 0
  constructor(private m: RadarManifest, private loaders: Loaders = defaultLoaders, private max = 24, private concurrency = 3) {}
  status(i: number): FrameStatus {
    return this.frames.has(i) ? 'ready' : this.inflight.has(i) ? 'loading' : this.failed.has(i) ? 'error' : 'idle'
  }
  get(i: number): RadarFrame | undefined {
    const f = this.frames.get(i)
    if (f) { this.frames.delete(i); this.frames.set(i, f) } // LRU touch
    return f
  }
  has = (i: number) => this.frames.has(i)
  request(i: number): Promise<RadarFrame> {
    const hit = this.frames.get(i)
    if (hit) return Promise.resolve(hit)
    const going = this.inflight.get(i)
    if (going) return going
    this.failed.delete(i)
    const info = this.m.frames[i]
    const p = new Promise<RadarFrame>((resolve, reject) => {
      const run = () => {
        this.running++
        this.requests++
        Promise.allSettled([this.loaders.smoke(apiUrl('smoke', info.time)), this.loaders.wind(apiUrl('wind', info.time))])
          .then(([s, w]) => {
            if (s.status === 'rejected' && w.status === 'rejected') throw new Error(String((s.reason as Error)?.message ?? s.reason))
            const frame: RadarFrame = { index: i, smoke: s.status === 'fulfilled' ? s.value : null, wind: w.status === 'fulfilled' ? w.value : null }
            this.frames.set(i, frame)
            this.evict()
            resolve(frame)
          })
          .catch((e) => { this.failed.add(i); reject(e) })
          .finally(() => { this.inflight.delete(i); this.running--; this.queue.shift()?.() })
      }
      if (this.running < this.concurrency) run(); else this.queue.push(run)
    })
    p.catch(() => {}) // callers that only prefetch must not trigger unhandled rejections
    this.inflight.set(i, p)
    return p
  }
  /** warm the frames a playhead at `i` moving in `dir` will need next (nothing already loaded or loading is requested again) */
  prefetch(i: number, dir: 1 | -1 = 1, ahead = 3) {
    for (let k = 1; k <= ahead; k++) {
      const j = i + dir * k
      if (j >= 0 && j < this.m.frames.length && this.status(j) === 'idle') void this.request(j)
    }
    const back = i - dir
    if (back >= 0 && back < this.m.frames.length && this.status(back) === 'idle') void this.request(back)
  }
  private evict() {
    while (this.frames.size > this.max) {
      const [k, f] = this.frames.entries().next().value as [number, RadarFrame]
      f.smoke?.close?.()
      this.frames.delete(k)
    }
  }
  clear() { this.frames.forEach((f) => f.smoke?.close?.()); this.frames.clear() }
}

// ---------------------------------------------------------------------------------------------- playback engine
export const FPS = 1.5 // real frames per second during playback (frames are 1-3 h apart)

export class RadarEngine {
  pos = 0
  playing = false
  buffering = false
  private listeners = new Set<() => void>()
  constructor(public manifest: RadarManifest, public cache: FrameCache, public reduced = false) {}
  get n() { return this.manifest.frames.length }
  subscribe(fn: () => void) { this.listeners.add(fn); return () => void this.listeners.delete(fn) }
  private emit() { this.listeners.forEach((f) => f()) }
  /** jump to an exact REAL frame: shows that frame alone, no fade */
  scrubTo(i: number) {
    this.pos = Math.min(this.n - 1, Math.max(0, Math.round(i)))
    this.playing = false
    this.buffering = false
    this.cache.prefetch(this.pos)
    void this.cache.request(this.pos).then(() => this.emit(), () => this.emit())
    this.emit()
  }
  step(d: 1 | -1) { this.scrubTo(Math.round(this.pos) + d) }
  play() {
    if (this.reduced) return // auto-animation is off for reduced motion; manual stepping only
    this.pos = Math.round(this.pos)
    this.playing = true
    this.emit()
  }
  pause() {
    this.playing = false
    this.buffering = false
    this.pos = Math.round(this.pos) // stop on a real frame
    this.emit()
  }
  /** advance playback by dtMs of wall time. Never outruns the loaded frames: if the next real frame isn't here yet it waits. */
  tick(dtMs: number) {
    if (!this.playing || this.reduced) return
    const a = Math.floor(this.pos)
    if (a >= this.n - 1) { this.pos = 0; this.cache.prefetch(0); this.emit(); return } // loop
    const b = a + 1
    this.cache.prefetch(a, 1)
    if (!this.cache.has(b) || !this.cache.has(a)) {
      if (!this.buffering) { this.buffering = true; this.emit() }
      void this.cache.request(b).then(() => this.emit(), () => this.emit())
      return
    }
    if (this.buffering) { this.buffering = false; this.emit() }
    this.pos = Math.min(this.n - 1, this.pos + (FPS * dtMs) / 1000)
    this.emit() // the React side throttles its own re-render; layers just mark themselves dirty
  }
  /** the real frames to draw right now with their opacity weights (frames not loaded yet are simply absent) */
  render(): Array<LayerSpec & { data: RadarFrame }> {
    const out: Array<LayerSpec & { data: RadarFrame }> = []
    for (const s of layerSpecs(this.reduced ? Math.round(this.pos) : this.pos, this.n)) {
      const f = this.cache.get(s.frame)
      if (f) out.push({ ...s, data: f })
    }
    return out
  }
}

export const loadRadarManifest = (signal?: AbortSignal) => _request<RadarManifest>('/v1/raster/smoke/times', signal)
