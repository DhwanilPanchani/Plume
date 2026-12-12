import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { App } from './App'
import { forecast, obs, sites } from './test/fixtures'

// jsdom has no WebGL: the map itself is exercised in a real browser; here we test everything around it.
vi.mock('./components/MapView', () => ({ MapView: () => <div data-testid="map" /> }))

const json = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }))

function mockApi(opts: { sites?: unknown[]; latest?: unknown[]; fail?: 'network' | 401 } = {}) {
  const f = vi.fn((url: string) => {
    if (opts.fail === 'network') return Promise.reject(new TypeError('Failed to fetch'))
    if (opts.fail === 401) return json({ error: 'invalid or revoked API key' }, 401)
    if (url.includes('/v1/sites/') && url.includes('/observations')) return json({ observations: obs() })
    if (url.includes('/v1/forecasts/latest')) return json({ sites: opts.latest ?? [forecast(1), forecast(2, [3, 4, 5, 6], [0.02, 0.02, 0.03, 0.04], [0.02, 0.02, 0.02, 0.02])] })
    if (url.includes('/v1/sites')) return json({ sites: opts.sites ?? sites })
    return json({ error: 'nope' }, 404)
  })
  vi.stubGlobal('fetch', f)
  return f
}

beforeEach(() => history.replaceState(null, '', '/'))
afterEach(() => vi.unstubAllGlobals())

describe('App', () => {
  it('shows a loading state, then the ranked site list', async () => {
    mockApi()
    render(<App />)
    expect(screen.getByRole('status')).toHaveTextContent(/Loading forecasts/)
    expect(await screen.findByRole('listbox')).toBeInTheDocument()
    expect(screen.getByText(/3 sites · 2 with forecasts/)).toBeInTheDocument()
    const opts = screen.getAllByRole('option')
    expect(within(opts[0]).getByText('Yreka')).toBeInTheDocument() // highest risk at +6h first
    expect(within(opts[2]).getByText('No forecast')).toBeInTheDocument() // Chico has none, listed last
  })

  it('flags an archived forecast instead of presenting old data as current', async () => {
    mockApi()
    render(<App />)
    const b = (await screen.findByText(/Archived forecast/)).closest('p')
    expect(b).toHaveTextContent(/Aug 29, 12:00 UTC/)
  })

  it('selecting a site opens details whose numbers follow the scrubber live', async () => {
    mockApi()
    render(<App />)
    await userEvent.click(await screen.findByRole('option', { name: /Yreka/ }))
    const panel = await screen.findByRole('complementary', { name: /Details for Yreka/ })
    await waitFor(() => expect(within(panel).getAllByText(/Chance PM2.5/).length).toBe(2))
    expect(within(panel).getByText('70%')).toBeInTheDocument() // P(>35.5) at +6 h
    expect(within(panel).getByText(/at \+6 h/)).toBeInTheDocument()
    screen.getByRole('slider').focus()
    await userEvent.keyboard('{ArrowRight}') // +12 h
    await waitFor(() => expect(within(panel).getByText(/at \+12 h/)).toBeInTheDocument())
    await waitFor(() => expect(within(panel).getByText('95%')).toBeInTheDocument()) // P(>35.5) at +12 h, after the tween settles
  })

  it('Escape closes the detail panel', async () => {
    mockApi()
    history.replaceState(null, '', '/?site=1')
    render(<App />)
    await screen.findByRole('complementary', { name: /Details for Yreka/ })
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('complementary', { name: /Details for/ })).toBeNull())
  })

  it('reflects site and lead in the URL for sharing', async () => {
    mockApi()
    render(<App />)
    await userEvent.click(await screen.findByRole('option', { name: /Bend/ }))
    screen.getByRole('slider').focus()
    await userEvent.keyboard('{Home}')
    await waitFor(() => expect(location.search).toBe('?lead=1&site=2'))
  })

  it('API unreachable: explains and offers retry; retry recovers', async () => {
    const f = mockApi({ fail: 'network' })
    render(<App />)
    expect(await screen.findByRole('alert')).toHaveTextContent(/Can’t reach the Plume API/)
    f.mockImplementation((url: string) => (url.includes('latest') ? json({ sites: [forecast(1)] }) : json({ sites })))
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('listbox')).toBeInTheDocument()
  })

  it('rejected key gets its own message', async () => {
    mockApi({ fail: 401 })
    render(<App />)
    expect(await screen.findByRole('alert')).toHaveTextContent(/PLUME_API_KEY/)
  })

  it('no sites: explains how to add one (no map controls, no scrubber)', async () => {
    mockApi({ sites: [], latest: [] })
    render(<App />)
    expect(await screen.findByText(/No sites yet for this tenant/)).toBeInTheDocument()
    expect(screen.queryByRole('slider')).toBeNull()
  })

  it('sites but no forecasts: says so, markers/list still work', async () => {
    mockApi({ latest: [] })
    render(<App />)
    expect(await screen.findByText(/No forecasts have been issued/)).toBeInTheDocument()
    await userEvent.click(screen.getAllByRole('option')[0])
    expect(await screen.findByText(/No forecast for this site yet/)).toBeInTheDocument()
  })

  it('a failed refresh keeps the data on screen and says so', async () => {
    const f = mockApi()
    render(<App />)
    await screen.findByRole('listbox')
    f.mockImplementation(() => Promise.reject(new TypeError('offline')))
    await userEvent.click(screen.getByRole('button', { name: 'Refresh forecasts' }))
    expect(await screen.findByText(/Couldn’t refresh/)).toBeInTheDocument()
    expect(screen.getByRole('listbox')).toBeInTheDocument()
  })
})
