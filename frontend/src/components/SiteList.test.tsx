import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { SiteList, rowsFor } from './SiteList'
import { forecast, sites } from '../test/fixtures'
import type { SiteForecast } from '../lib/api'

// Yreka: severe at 12h; Bend: mild; Chico: no forecast at all
const fcs = new Map<number, SiteForecast>([
  [1, forecast(1, [12, 20, 48, 90], [0.1, 0.3, 0.7, 0.95], [0.02, 0.05, 0.3, 0.7])],
  [2, forecast(2, [5, 6, 7, 8], [0.02, 0.02, 0.03, 0.05], [0.02, 0.02, 0.02, 0.02])],
])

describe('SiteList (keyboard alternative to the map)', () => {
  it('orders sites by risk at the current lead, with no-forecast sites last', () => {
    expect(rowsFor(sites, fcs, 12).map((r) => r.site.name)).toEqual(['Yreka', 'Bend', 'Chico'])
    expect(rowsFor(sites, fcs, 1)[2].site.name).toBe('Chico')
  })
  it('is a listbox; arrow keys move the active option and Enter selects it', async () => {
    const onSelect = vi.fn()
    render(<SiteList sites={sites} forecasts={fcs} lead={12} selectedId={null} onSelect={onSelect} reduced />)
    const box = screen.getByRole('listbox')
    box.focus()
    expect(box).toHaveAttribute('aria-activedescendant', 'site-opt-1')
    await userEvent.keyboard('{ArrowDown}')
    expect(box).toHaveAttribute('aria-activedescendant', 'site-opt-2')
    await userEvent.keyboard('{Enter}')
    expect(onSelect).toHaveBeenCalledWith(2)
    await userEvent.keyboard('{End}{Enter}')
    expect(onSelect).toHaveBeenLastCalledWith(3)
  })
  it('states risk in text (not only color) and marks the selected option', () => {
    render(<SiteList sites={sites} forecasts={fcs} lead={12} selectedId={1} onSelect={() => {}} reduced />)
    const yreka = screen.getByRole('option', { name: /Yreka/ })
    expect(yreka).toHaveAttribute('aria-selected', 'true')
    expect(within(yreka).getByText('Severe')).toBeInTheDocument()
    expect(within(screen.getByRole('option', { name: /Chico/ })).getByText('No forecast')).toBeInTheDocument()
  })
  it('filters by name and shows an empty message', async () => {
    render(<SiteList sites={sites} forecasts={fcs} lead={6} selectedId={null} onSelect={() => {}} reduced />)
    await userEvent.type(screen.getByRole('searchbox'), 'ben')
    expect(screen.getAllByRole('option')).toHaveLength(1)
    await userEvent.clear(screen.getByRole('searchbox'))
    await userEvent.type(screen.getByRole('searchbox'), 'zzz')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(screen.getByText(/No site matches/)).toBeInTheDocument()
  })
})
