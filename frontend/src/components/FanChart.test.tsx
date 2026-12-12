import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { FanChart } from './FanChart'
import { forecast, obs } from '../test/fixtures'

const f = forecast(1)
const base = { forecasts: f.forecasts, obs: obs(), issueTime: f.issue_time, lastObs: 10, activeLead: 6, siteName: 'Yreka', reduced: true }

describe('FanChart', () => {
  it('draws the three nested bands, the median and the observed line', () => {
    render(<FanChart {...base} />)
    for (const id of ['fan-band-96', 'fan-band-80', 'fan-band-60', 'fan-median', 'fan-obs']) {
      const d = screen.getByTestId(id).getAttribute('d')
      expect(d && d.startsWith('M') && !d.includes('NaN')).toBe(true)
    }
  })
  it('is labelled with units and the AQI category for assistive tech', () => {
    render(<FanChart {...base} />)
    const label = screen.getByRole('img').getAttribute('aria-label')!
    expect(label).toMatch(/micrograms per cubic meter/)
    expect(label).toMatch(/80 percent interval/)
    expect(label).toMatch(/Yreka/)
    expect(label).toMatch(/Unhealthy/) // 12h median 90 µg/m³
  })
  it('exposes the same numbers as a table (p10 / median / p90 per lead)', () => {
    render(<FanChart {...base} />)
    const t = screen.getByRole('table', { hidden: true })
    const rows = within(t).getAllByRole('row', { hidden: true })
    expect(rows).toHaveLength(1 + 4)
    expect(within(rows[3]).getAllByRole('cell', { hidden: true })[0]).toHaveTextContent('6')
    expect(t).toHaveTextContent('µg/m³')
  })
  it('labels the axis in µg/m³ and the AQI breakpoints', () => {
    const { container } = render(<FanChart {...base} />)
    expect(container.textContent).toContain('PM2.5 (µg/m³)')
    expect(container.textContent).toContain('35.5 Unhealthy for Sensitive Groups')
    expect(container.textContent).toContain('55.5 Unhealthy')
  })
  it('the active-lead marker moves with the scrubber', () => {
    const { rerender } = render(<FanChart {...base} activeLead={1} />)
    const x1 = screen.getByTestId('fan-active').getAttribute('style')
    rerender(<FanChart {...base} activeLead={12} />)
    expect(screen.getByTestId('fan-active').getAttribute('style')).not.toBe(x1)
  })
  it('the fan widens with lead time (wider 80% band at +12h than +1h)', () => {
    render(<FanChart {...base} />)
    const w = (h: number) => {
      const l = f.forecasts.find((x) => x.lead_h === h)!
      return l.quantiles['q0.9'] - l.quantiles['q0.1']
    }
    expect(w(12)).toBeGreaterThan(w(1))
  })
  it('shows observations made after the issue time distinctly', () => {
    const after = [{ ts: '2023-08-29T15:00:00Z', pm25: 30 }]
    const { container } = render(<FanChart {...base} obs={[...obs(), ...after]} />)
    expect(container.querySelectorAll('.fan-obs-after')).toHaveLength(1)
    expect(container.textContent).toContain('observed since issue')
  })
  it('does not crash without observations or a last obs (fan starts at +1h)', () => {
    render(<FanChart {...base} obs={[]} lastObs={null} />)
    expect(screen.getByTestId('fan-band-80').getAttribute('d')).not.toContain('NaN')
  })
  it('handles a single-lead forecast and empty forecasts', () => {
    const { rerender } = render(<FanChart {...base} forecasts={[f.forecasts[0]]} lastObs={null} />)
    expect(screen.getByRole('img')).toBeInTheDocument()
    rerender(<FanChart {...base} forecasts={[]} lastObs={null} />)
    expect(screen.getByRole('img').getAttribute('aria-label')).toBe('No forecast')
  })
})
