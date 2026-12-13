import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { App } from '../App'
import { forecast, obs, sites } from '../test/fixtures'

vi.mock('./MapView', () => ({ MapView: () => <div data-testid="map" /> }))

const json = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }))
const usage = (o: object = {}) => ({ enabled: true, configured: true, used_today: 1, max_per_day: 25, used_total: 3, max_total: 200, exhausted: false, ...o })

function mock(opts: { usage?: object; briefing?: () => Promise<Response>; alerts?: unknown[] } = {}) {
  const f = vi.fn((url: string) => {
    if (url.includes('/v1/briefing/status')) return json(usage(opts.usage))
    if (url.includes('/v1/briefing')) return (opts.briefing ?? (() => json({ status: 'ok', layout: { components: [{ type: 'ranked-site-list', lead_h: 12 }] } })))()
    if (url.includes('/v1/alerts')) return json({ alerts: opts.alerts ?? [] })
    if (url.includes('/observations')) return json({ observations: obs() })
    if (url.includes('/v1/forecasts/latest')) return json({ sites: [forecast(1), forecast(2, [3, 4, 5, 6], [0.02, 0.02, 0.03, 0.04], [0.02, 0.02, 0.02, 0.02])] })
    if (url.includes('/v1/sites')) return json({ sites })
    return json({ error: 'nope' }, 404)
  })
  vi.stubGlobal('fetch', f)
  return f
}
afterEach(() => vi.unstubAllGlobals())
beforeEach(() => history.replaceState(null, '', '/'))

async function ask(text = 'brief me on tomorrow') {
  const box = await screen.findByLabelText(/Ask for a briefing/)
  await userEvent.type(box, text)
  await userEvent.click(screen.getByRole('button', { name: 'Brief me' }))
}

describe('A2UI briefing UI', () => {
  it('shows remaining briefings and example prompts when idle', async () => {
    mock()
    render(<App />)
    expect(await screen.findByTestId('briefing-usage')).toHaveTextContent('24 of 25 briefings left today')
    expect(screen.getByRole('button', { name: /tomorrow/ })).toBeInTheDocument()
  })

  it('a recorded (public demo) briefing is labelled as pre-recorded, never as live AI output', async () => {
    mock({
      usage: { enabled: true, configured: true, used_today: 0, max_per_day: 0, used_total: 0, max_total: 0, exhausted: false, recorded: true },
      briefing: () => json({ status: 'ok', recorded: true, layout: { components: [{ type: 'ranked-site-list', lead_h: 6 }] } }),
    })
    render(<App />)
    expect(await screen.findByTestId('briefing-usage')).toHaveTextContent(/Pre-recorded example.*never calls a model/)
    expect(screen.getByTestId('briefing-usage')).not.toHaveTextContent(/briefings left/)
    await ask()
    const view = await screen.findByRole('region', { name: 'Briefing' })
    expect(within(view).getByText(/Pre-recorded example/)).toBeInTheDocument()
    expect(within(view).queryByText(/Arranged by AI from your request/)).toBeNull()
  })

  it('composes real components from IDs; numbers come from the API data, not the layout', async () => {
    mock({
      briefing: () => json({ status: 'ok', layout: { components: [{ type: 'ranked-site-list', lead_h: 12 }, { type: 'map-focus', site_id: 1, lead_h: 12 }, { type: 'fan-chart', site_id: 1 }, { type: 'alert-summary', alert_id: 4 }] } }),
      alerts: [{ id: 4, site_id: 1, lead_h: 6, threshold: 35.5, probability: 0.7, min_probability: 0.5, issue_time: '2023-08-29T12:00:00Z', fired_at: '2023-08-29T12:01:00Z', delivery_status: 'delivered', delivery_attempts: 1 }],
    })
    render(<App />)
    await ask()
    const view = await screen.findByRole('region', { name: 'Briefing' })
    expect(within(view).getByText(/Arranged by AI/)).toBeInTheDocument()
    expect(within(view).getAllByText('at +12 h').length).toBeGreaterThan(0)
    expect(within(view).getByTestId('fan-chart')).toBeInTheDocument()
    expect(await within(view).findByText('70%')).toBeInTheDocument() // alert probability from /v1/alerts
    expect(within(view).getByText('Map focus')).toBeInTheDocument()
    // app state followed the layout: lead 12, site 1 selected, deep link updated
    await waitFor(() => expect(location.search).toBe('?lead=12&site=1'))
    await userEvent.click(within(view).getByRole('button', { name: 'Default dashboard' }))
    expect(screen.queryByRole('region', { name: 'Briefing' })).toBeNull()
  })

  it('loading state is visible and cancellable', async () => {
    mock({ briefing: () => new Promise(() => {}) })
    render(<App />)
    await ask()
    expect(await screen.findByText(/Composing your briefing/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByText(/Composing your briefing/)).toBeNull())
  })

  it('kill switch: input disabled, clear message, no call is even attempted', async () => {
    const f = mock({ usage: { enabled: false } })
    render(<App />)
    expect(await screen.findByTestId('briefing-disabled')).toHaveTextContent(/switched off/)
    expect(screen.getByLabelText(/Ask for a briefing/)).toBeDisabled()
    expect(f.mock.calls.some(([u]) => String(u).endsWith('/v1/briefing'))).toBe(false)
  })

  it('budget exhausted: disabled with the reset time', async () => {
    mock({ usage: { used_today: 25, exhausted: true } })
    render(<App />)
    expect(await screen.findByTestId('briefing-budget_exhausted')).toHaveTextContent(/Daily briefing limit reached/)
    expect(screen.getByLabelText(/Ask for a briefing/)).toBeDisabled()
  })

  it('budget hit mid-request (server says so): shows the exhausted state', async () => {
    mock({ briefing: () => json({ status: 'budget_exhausted', cap: 'total', reason: 'x' }) })
    render(<App />)
    await ask()
    expect(await screen.findByTestId('briefing-budget_exhausted')).toHaveTextContent(/allowance used up/)
  })

  it('not configured is its own state', async () => {
    mock({ usage: { configured: false } })
    render(<App />)
    expect(await screen.findByTestId('briefing-not_configured')).toBeInTheDocument()
  })

  it('invalid layout from the server: falls back to the default dashboard and shows none of it', async () => {
    mock({ briefing: () => json({ status: 'ok', layout: { components: [{ type: 'fan-chart', site_id: 1, caption: 'PM2.5 will be 999' }] } }) })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    render(<App />)
    await ask()
    expect(await screen.findByText(/didn’t pass validation/)).toBeInTheDocument()
    expect(screen.queryByText(/999/)).toBeNull()
    expect(screen.queryByRole('region', { name: 'Briefing' })).toBeNull()
    expect(screen.getByRole('listbox')).toBeInTheDocument() // default dashboard still there
    expect(warn).toHaveBeenCalled()
  })

  it('server-side invalid_output, upstream error and network failure all fall back cleanly', async () => {
    for (const [resp, text] of [
      [() => json({ status: 'invalid_output', reason: 'x' }), /didn’t pass validation/],
      [() => json({ status: 'upstream_error', reason: 'x' }), /didn’t answer/],
      [() => Promise.reject(new TypeError('offline')), /Couldn’t reach the briefing service/],
    ] as const) {
      mock({ briefing: resp as () => Promise<Response> })
      const { unmount } = render(<App />)
      await ask()
      expect(await screen.findByText(text)).toBeInTheDocument()
      expect(screen.getByRole('listbox')).toBeInTheDocument()
      unmount()
    }
  })
})

describe('lead transitions never invent risk values', () => {
  it('numbers jump straight to the real value of the labeled lead (no intermediate percentages)', async () => {
    mock()
    history.replaceState(null, '', '/?site=1&lead=1')
    render(<App />)
    const panel = await screen.findByRole('complementary', { name: /Details for/ })
    await waitFor(() => expect(within(panel).getByText('10%')).toBeInTheDocument()) // +1 h: 0.10
    screen.getByRole('slider').focus()
    await userEvent.keyboard('{ArrowRight}') // +3 h: 0.30
    const seen = new Set<string>()
    const obsr = new MutationObserver(() => panel.querySelectorAll('.big').forEach((n) => seen.add(n.textContent ?? '')))
    obsr.observe(panel, { subtree: true, childList: true, characterData: true })
    await waitFor(() => expect(within(panel).getByText('30%')).toBeInTheDocument())
    obsr.disconnect()
    for (const v of seen) expect(['10%', '30%', '2%', '5%']).toContain(v) // only real values for +1 h / +3 h, never e.g. 17%
    expect(within(panel).getByText(/at \+3 h/)).toBeInTheDocument()
    expect(within(panel).getByTestId('fan-active-label')).toHaveTextContent('+3 h forecast')
  })
})
