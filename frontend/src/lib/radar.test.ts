import { describe, expect, it, vi } from 'vitest'
import {
  advect, crossfade, FrameCache, layerSpecs, mulberry32, ParticleSet, RadarEngine, SPEED_FULL, staticStreaks, TRAIL, timeScale, metersPerPixel, windAt,
  type Loaders, type RadarManifest, type WindGrid,
} from './radar'

// ---- fixtures
const grid = (f: (i: number, j: number) => [number, number], nx = 6, ny = 5): WindGrid => {
  const u = new Float32Array(nx * ny), v = new Float32Array(nx * ny)
  for (let j = 0; j < ny; j++) for (let i = 0; i < nx; i++) [u[j * nx + i], v[j * nx + i]] = f(i, j)
  return { nx, ny, west: -120, north: 45, dlon: 0.5, dlat: 0.5, u, v }
}
const manifest = (n: number): RadarManifest => ({
  frame_count: n,
  smoke: { bounds: { west: -127, south: 31, east: -112, north: 50 }, width: 375, height: 633, row_spacing: 'web_mercator_y', legend: [] },
  wind: { bounds: { west: -127, south: 31, east: -112, north: 50 }, nx: 6, ny: 5, dlon: 0.5, dlat: 0.5 },
  frames: Array.from({ length: n }, (_, i) => ({ time: `2023-08-17T${String(i + 1).padStart(2, '0')}:00:00Z`, smoke: `s${i}`, wind: `w${i}`, lead_h: 1, run: 'r' })),
})
const bmp = (tag: string) => ({ tag, close: vi.fn() }) as unknown as ImageBitmap
function loaders(opts: { failSmoke?: (i: number) => boolean; failWind?: (i: number) => boolean; wind?: (i: number) => WindGrid } = {}) {
  const calls: string[] = []
  let live = 0, peak = 0
  const idx = (u: string) => Number(u.split('/').pop()!.slice(11, 13)) - 1 // hour in the ISO time -> frame index
  const l: Loaders = {
    async smoke(url) { calls.push('smoke:' + idx(url)); live++; peak = Math.max(peak, live); await new Promise((r) => setTimeout(r, 5)); live--; if (opts.failSmoke?.(idx(url))) throw new Error('boom'); return bmp('smoke' + idx(url)) },
    async wind(url) { calls.push('wind:' + idx(url)); await new Promise((r) => setTimeout(r, 1)); if (opts.failWind?.(idx(url))) throw new Error('boom'); return (opts.wind ?? (() => grid(() => [5, 0])))(idx(url)) },
  }
  return { l, calls, peak: () => peak }
}
const settle = () => new Promise((r) => setTimeout(r, 40))

// ---------------------------------------------------------------- crossfade uses only real frames
describe('crossfade', () => {
  it('an exact timestamp is exactly one real frame, fully opaque, no fade', () => {
    expect(crossfade(7, 169)).toEqual({ a: 7, b: 8, alpha: 0 })
    expect(layerSpecs(7, 169)).toEqual([{ frame: 7, opacity: 1 }])
    expect(layerSpecs(0, 169)).toEqual([{ frame: 0, opacity: 1 }])
  })
  it('between frames: the two neighbouring REAL frames with complementary opacities', () => {
    const s = layerSpecs(7.25, 169)
    expect(s.map((x) => x.frame)).toEqual([7, 8])
    expect(s[0].opacity).toBeCloseTo(0.75); expect(s[1].opacity).toBeCloseTo(0.25)
    expect(s[0].opacity + s[1].opacity).toBeCloseTo(1)
  })
  it('only integer frame indices inside the archive are ever referenced, at any position', () => {
    for (let p = -3; p < 175; p += 0.37) for (const s of layerSpecs(p, 169)) { expect(Number.isInteger(s.frame)).toBe(true); expect(s.frame).toBeGreaterThanOrEqual(0); expect(s.frame).toBeLessThan(169); expect(s.opacity).toBeGreaterThan(0); expect(s.opacity).toBeLessThanOrEqual(1) }
    expect(layerSpecs(168, 169)).toEqual([{ frame: 168, opacity: 1 }])   // last frame: nothing to fade to
    expect(layerSpecs(999, 169)).toEqual([{ frame: 168, opacity: 1 }])
  })
})

// ---------------------------------------------------------------- wind sampling vs known values
describe('windAt (bilinear on the coarse grid)', () => {
  // u = 2*i + 1 (west->east), v = -10*j (north->south): cell centres at west+(i+.5)*0.5, north-(j+.5)*0.5
  const g = grid((i, j) => [2 * i + 1, -10 * j])
  it('returns the exact value at cell centres', () => {
    expect(windAt(g, -120 + 0.25, 45 - 0.25)).toEqual([1, -0])
    const [u, v] = windAt(g, -120 + (3 + 0.5) * 0.5, 45 - (2 + 0.5) * 0.5)!
    expect(u).toBeCloseTo(7); expect(v).toBeCloseTo(-20)
  })
  it('interpolates linearly between cell centres', () => {
    const [u, v] = windAt(g, -120 + 3 * 0.5, 45 - 2 * 0.5)! // exactly between i=2,3 and j=1,2
    expect(u).toBeCloseTo(6); expect(v).toBeCloseTo(-15)
    const [u2] = windAt(g, -120 + (1 + 0.5) * 0.5 + 0.125, 45 - 0.75)! // a quarter of the way from i=1 to i=2
    expect(u2).toBeCloseTo(3 + 0.5)
  })
  it('clamps within the outer half-cell and returns null outside the grid', () => {
    expect(windAt(g, -120 + 0.01, 45 - 0.01)).toEqual([1, -0])
    expect(windAt(g, -121, 44)).toBeNull(); expect(windAt(g, -119, 46)).toBeNull(); expect(windAt(g, -116, 44)).toBeNull(); expect(windAt(g, -119, 42)).toBeNull()
  })
  it('a uniform field samples to that value everywhere inside', () => {
    const c = grid(() => [3, -4])
    for (const [lo, la] of [[-119.9, 44.9], [-118.3, 43.6], [-117.1, 42.6]]) expect(windAt(c, lo, la)).toEqual([3, -4])
  })
})

// ---------------------------------------------------------------- particles
describe('advection', () => {
  it('moves by u/v in metres (east = +lon scaled by cos(lat), north = +lat)', () => {
    const [lon, lat] = advect(-120, 40, 10, 0, 1000)
    expect(lat).toBe(40); expect(lon - -120).toBeCloseTo(10_000 / (111_320 * Math.cos((40 * Math.PI) / 180)), 6)
    const [, la2] = advect(-120, 40, 0, -5, 2000); expect(la2 - 40).toBeCloseTo(-10_000 / 110_540, 6)
  })
  it('time scale makes a 10 m/s wind move ~60 screen px per second at any zoom and latitude', () => {
    for (const [z, lat] of [[4, 35], [5.5, 42], [8, 48]] as const) expect((10 * timeScale(z, lat)) / metersPerPixel(z, lat)).toBeCloseTo(60, 6)
  })
})

describe('ParticleSet', () => {
  const vp = { west: -120, east: -117, south: 42.5, north: 45 }
  it('particles follow the wind of THEIR frame: east wind moves lon up and leaves lat alone', () => {
    const ps = new ParticleSet(grid(() => [10, 0]), 50, mulberry32(7)); ps.reset(vp)
    const before = Array.from({ length: 50 }, (_, i) => ps.position(i))
    ps.step(1000, vp)
    let moved = 0
    for (let i = 0; i < 50; i++) { const [lo, la] = ps.position(i); const [l0, a0] = before[i]; if (Math.abs(lo - l0) > 1e-9) { moved++; expect(la).toBeCloseTo(a0, 6); expect(lo).toBeGreaterThan(l0); expect(lo - l0).toBeCloseTo(advect(l0, a0, 10, 0, 1000)[0] - l0, 5) } }
    expect(moved).toBeGreaterThan(40) // (a few may have been recycled)
  })
  it('two frames, two fields: a west-wind set and an east-wind set never share a value', () => {
    const e = new ParticleSet(grid(() => [10, 0]), 30, mulberry32(1)); e.reset(vp)
    const w = new ParticleSet(grid(() => [-10, 0]), 30, mulberry32(1)); w.reset(vp)
    const e0 = e.position(3)[0], w0 = w.position(3)[0]; e.step(500, vp); w.step(500, vp)
    expect(e.position(3)[0]).toBeGreaterThan(e0); expect(w.position(3)[0]).toBeLessThan(w0)
  })
  it('recycles particles that leave the viewport (or the grid) instead of letting them wander off', () => {
    const ps = new ParticleSet(grid(() => [10, 0]), 200, mulberry32(3)); ps.reset(vp)
    for (let k = 0; k < 400; k++) ps.step(40_000, vp) // huge steps: everything leaves the box many times over
    for (let i = 0; i < 200; i++) { const [lo, la] = ps.position(i); expect(lo).toBeGreaterThanOrEqual(-120.0001); expect(lo).toBeLessThanOrEqual(-116.99); expect(la).toBeGreaterThanOrEqual(42.4); expect(la).toBeLessThanOrEqual(45.0001) }
  })
  it('is deterministic for a seeded RNG, and draws TRAIL segments per particle, brighter when windier', () => {
    const run = (speed: number) => { const p = new ParticleSet(grid(() => [speed, 0]), 20, mulberry32(9)); p.reset(vp); for (let k = 0; k < 20; k++) p.step(300, vp); return p }
    expect(Array.from(run(8).segments(1).source)).toEqual(Array.from(run(8).segments(1).source))
    const s = run(3).segments(1), f = run(SPEED_FULL).segments(1)
    expect(s.count).toBe(20 * TRAIL); expect(s.source.length).toBe(s.count * 3); expect(s.color.length).toBe(s.count * 4)
    const mean = (c: Uint8Array) => { let t = 0; for (let i = 3; i < c.length; i += 4) t += c[i]; return t / (c.length / 4) }
    expect(mean(f.color)).toBeGreaterThan(mean(s.color))
    expect(mean(run(8).segments(0.5).color)).toBeLessThan(mean(run(8).segments(1).color)) // opacity weight scales brightness (the crossfade)
  })
})

describe('staticStreaks (reduced motion)', () => {
  const vp = { west: -120, east: -117, south: 42.5, north: 45 }
  it('is deterministic and still: same seed, same picture; streak length follows speed', () => {
    const a = staticStreaks(grid(() => [4, 0]), vp, 10, 8, 1, mulberry32(5), 600), b = staticStreaks(grid(() => [4, 0]), vp, 10, 8, 1, mulberry32(5), 600)
    expect(Array.from(a.target)).toEqual(Array.from(b.target))
    const slow = staticStreaks(grid(() => [2, 0]), vp, 6, 6, 1, mulberry32(5), 600), fast = staticStreaks(grid(() => [12, 0]), vp, 6, 6, 1, mulberry32(5), 600)
    const len = (s: typeof a) => s.target[0] - s.source[0]
    expect(len(fast)).toBeGreaterThan(len(slow) * 4)
  })
})

// ---------------------------------------------------------------- lazy cache
describe('FrameCache', () => {
  it('loads nothing until asked, never everything, and dedupes concurrent requests', async () => {
    const { l, calls } = loaders(); const c = new FrameCache(manifest(169), l)
    expect(calls).toEqual([])
    const p = [c.request(5), c.request(5), c.request(5)]; await Promise.all(p)
    expect(calls.filter((x) => x.startsWith('smoke'))).toEqual(['smoke:5'])
    c.prefetch(5, 1, 3); await settle()
    expect(calls.filter((x) => x.startsWith('smoke')).length).toBeLessThanOrEqual(1 + 3 + 1) // lookahead + one behind, not 169
    expect(c.status(100)).toBe('idle')
  })
  it('caps concurrent loads', async () => {
    const { l, peak } = loaders(); const c = new FrameCache(manifest(20), l, 24, 3)
    await Promise.all(Array.from({ length: 12 }, (_, i) => c.request(i))); expect(peak()).toBeLessThanOrEqual(3)
  })
  it('keeps memory bounded: least recently used frames are evicted and their bitmaps closed', async () => {
    const { l } = loaders(); const c = new FrameCache(manifest(30), l, 4)
    const first = await c.request(0); for (let i = 1; i < 8; i++) await c.request(i)
    expect(c.has(0)).toBe(false); expect(c.has(7)).toBe(true); expect(first.smoke!.close).toHaveBeenCalled()
  })
  it('a frame whose smoke fails still serves its wind (and vice versa); both failing is an error status', async () => {
    const { l } = loaders({ failSmoke: (i) => i === 1 || i === 2, failWind: (i) => i === 2 }); const c = new FrameCache(manifest(5), l)
    const f1 = await c.request(1); expect(f1.smoke).toBeNull(); expect(f1.wind).not.toBeNull()
    await expect(c.request(2)).rejects.toThrow(); expect(c.status(2)).toBe('error')
    expect((await c.request(0)).smoke).not.toBeNull()
  })
})

// ---------------------------------------------------------------- playback engine
describe('RadarEngine', () => {
  const make = async (n = 6, reduced = false) => {
    const { l } = loaders({ wind: (i) => grid(() => [i, 0]) }); const m = manifest(n); const cache = new FrameCache(m, l); const e = new RadarEngine(m, cache, reduced)
    return { e, cache }
  }
  it('scrubbing shows that exact real frame, alone, and stops playback', async () => {
    const { e, cache } = await make(); e.playing = true; e.scrubTo(3); await settle()
    expect(e.playing).toBe(false); expect(e.pos).toBe(3)
    const r = e.render(); expect(r).toHaveLength(1); expect(r[0].frame).toBe(3); expect(r[0].opacity).toBe(1); expect(r[0].data).toBe(cache.get(3))
  })
  it('playback crossfades two REAL frames: the data objects are the cached frames, never a new/blended one', async () => {
    const { e, cache } = await make(); e.scrubTo(2); await settle(); await cache.request(3); e.play()
    e.tick(1000 * 0.4 / 1.5) // advance 0.4 of a frame
    expect(e.pos).toBeCloseTo(2.4)
    const r = e.render(); expect(r.map((x) => x.frame)).toEqual([2, 3])
    expect(r[0].data).toBe(cache.get(2)); expect(r[1].data).toBe(cache.get(3))
    expect(r[0].opacity).toBeCloseTo(0.6); expect(r[1].opacity).toBeCloseTo(0.4)
    expect(r[0].data.wind!.u[0]).toBe(2); expect(r[1].data.wind!.u[0]).toBe(3) // each frame carries its OWN untouched wind field
  })
  it('never outruns the data: waits (buffering) until the next real frame is loaded', async () => {
    const { l } = loaders(); const m = manifest(6); const cache = new FrameCache(m, l, 24, 1); const e = new RadarEngine(m, cache)
    await cache.request(0); e.pos = 0; e.playing = true
    e.tick(2000)
    // frame 1 may not be there yet: position must not pass 0
    if (!cache.has(1)) { expect(e.pos).toBe(0); expect(e.buffering).toBe(true) }
    await settle(); e.tick(100); expect(e.buffering).toBe(false); expect(e.pos).toBeGreaterThan(0)
  })
  it('pausing lands on a real frame; end of archive loops to the start', async () => {
    const { e, cache } = await make(3); e.scrubTo(0); await settle(); await Promise.all([cache.request(1), cache.request(2)]); e.play()
    e.tick(900); e.pause(); expect(Number.isInteger(e.pos)).toBe(true)
    e.scrubTo(2); await settle(); e.play(); e.tick(100); expect(e.pos).toBe(0)
  })
  it('reduced motion: play is a no-op, position is always an integer frame, nothing fades', async () => {
    const { e } = await make(6, true); e.scrubTo(2); await settle()
    e.play(); expect(e.playing).toBe(false); e.tick(5000); expect(e.pos).toBe(2)
    e.pos = 2.6 // even a stray fractional position renders as one exact frame
    const r = e.render(); expect(r).toHaveLength(1); expect(r[0].frame).toBe(3); expect(r[0].opacity).toBe(1)
    e.step(1); expect(e.pos).toBe(4)
  })
})
