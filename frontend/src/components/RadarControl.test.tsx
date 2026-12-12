import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RadarControl } from './RadarControl'
import { useRadar } from '../lib/useRadar'
import type { Loaders, RadarManifest, WindGrid } from '../lib/radar'

const manifest = (n = 5): RadarManifest => ({
  frame_count: n,
  smoke: { bounds: { west: -127, south: 31, east: -112, north: 50 }, width: 10, height: 10, row_spacing: 'web_mercator_y', legend: [
    { label: 'Good', min_ugm3: 0, rgb: [0, 228, 0] }, { label: 'Moderate', min_ugm3: 9.1, rgb: [255, 255, 0] }, { label: 'USG', min_ugm3: 35.5, rgb: [255, 126, 0] } ] },
  wind: { bounds: { west: -127, south: 31, east: -112, north: 50 }, nx: 2, ny: 2, dlon: 1, dlat: 1 },
  frames: Array.from({ length: n }, (_, i) => ({ time: `2023-08-17T${String(i + 1).padStart(2, '0')}:00:00Z`, smoke: `s${i}`, wind: `w${i}`, lead_h: 1, run: 'r' })),
} as unknown as RadarManifest)
const wind: WindGrid = { nx: 2, ny: 2, west: -120, north: 45, dlon: 1, dlat: 1, u: new Float32Array(4), v: new Float32Array(4) }
const okLoaders: Loaders = { smoke: async () => ({ close() {} }) as unknown as ImageBitmap, wind: async () => wind }

function Harness({ reduced = false, loaders = okLoaders }: { reduced?: boolean; loaders?: Loaders }) {
  const radar = useRadar(reduced, loaders)
  return <RadarControl radar={radar} reduced={reduced} />
}
const stubFetch = (impl: () => Promise<Response>) => { const f = vi.fn<(...a: unknown[]) => Promise<Response>>(impl); vi.stubGlobal('fetch', f); return f }
const json = (b: unknown) => Promise.resolve(new Response(JSON.stringify(b), { status: 200, headers: { 'content-type': 'application/json' } }))
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

describe('RadarControl', () => {
  it('is lazy: nothing is fetched until the radar is switched on', async () => {
    const f = stubFetch(() => json(manifest()))
    render(<Harness />)
    expect(f).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    await screen.findByRole('slider', { name: 'Radar time' })
    expect(f).toHaveBeenCalledTimes(1)
    expect(String(f.mock.calls[0][0])).toContain('/v1/raster/smoke/times')
  })

  it('shows real UTC timestamps, frame count, and scrubbing lands on that exact frame', async () => {
    stubFetch(() => json(manifest(5)))
    render(<Harness />)
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    const slider = await screen.findByRole('slider', { name: 'Radar time' })
    expect(screen.getByText(/frame 1 of 5/)).toBeTruthy()
    fireEvent.change(slider, { target: { value: '3' } })
    await waitFor(() => expect(screen.getByText(/frame 4 of 5/)).toBeTruthy())
    expect(slider.getAttribute('aria-valuetext')).toMatch(/04:00/)
    expect(screen.queryByText(/fading/)).toBeNull() // exact timestamp: no fade
  })

  it('layer toggles are independent checkboxes; the legend follows the smoke toggle', async () => {
    stubFetch(() => json(manifest()))
    render(<Harness />)
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    const smoke = (await screen.findByRole('checkbox', { name: 'Smoke' })) as HTMLInputElement
    const windBox = screen.getByRole('checkbox', { name: 'Wind' }) as HTMLInputElement
    expect(smoke.checked && windBox.checked).toBe(true)
    expect(screen.getByLabelText(/Smoke legend/)).toBeTruthy()
    fireEvent.click(smoke)
    expect(smoke.checked).toBe(false); expect(windBox.checked).toBe(true)
    expect(screen.queryByLabelText(/Smoke legend/)).toBeNull()
    fireEvent.click(windBox); expect(windBox.checked).toBe(false)
  })

  it('degrades gracefully when the archive cannot be fetched: inline notice, retry works, nothing throws', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    let fail = true
    stubFetch(() => (fail ? Promise.reject(new TypeError('network down')) : json(manifest())))
    render(<Harness />)
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toMatch(/Radar unavailable/); expect(alert.textContent).toMatch(/rest of the dashboard is unaffected/)
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByRole('slider', { name: 'Radar time' })
  })

  it('a frame that fails to load shows a per-frame notice and leaves the controls usable', async () => {
    stubFetch(() => json(manifest(4)))
    const bad: Loaders = { smoke: async (u) => { if (u.includes('03:00')) throw new Error('x'); return ({ close() {} }) as unknown as ImageBitmap }, wind: async (u) => { if (u.includes('03:00')) throw new Error('x'); return wind } }
    render(<Harness loaders={bad} />)
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    const slider = await screen.findByRole('slider', { name: 'Radar time' })
    fireEvent.change(slider, { target: { value: '2' } })
    await waitFor(() => expect(screen.getByText(/This frame couldn’t be loaded/)).toBeTruthy())
    fireEvent.change(slider, { target: { value: '1' } })
    await waitFor(() => expect(screen.queryByText(/This frame couldn’t be loaded/)).toBeNull())
  })

  it('reduced motion: play is disabled and cannot start playback, with an explanatory note; stepping still works', async () => {
    stubFetch(() => json(manifest(5)))
    render(<Harness reduced />)
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    const play = (await screen.findByRole('button', { name: 'Play radar' })) as HTMLButtonElement
    expect(play.disabled).toBe(true)
    expect(screen.getByText(/Reduced motion: autoplay and particle motion are off/)).toBeTruthy()
    fireEvent.click(play)
    expect(screen.queryByRole('button', { name: 'Pause radar' })).toBeNull()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Next frame' })) })
    await waitFor(() => expect(screen.getByText(/frame 2 of 5/)).toBeTruthy())
  })

  it('normal motion: play toggles to pause', async () => {
    stubFetch(() => json(manifest(5)))
    render(<Harness />)
    fireEvent.click(screen.getByRole('button', { name: /smoke radar/i }))
    fireEvent.click(await screen.findByRole('button', { name: 'Play radar' }))
    expect(screen.getByRole('button', { name: 'Pause radar' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Pause radar' }))
    expect(screen.getByRole('button', { name: 'Play radar' })).toBeTruthy()
  })
})
