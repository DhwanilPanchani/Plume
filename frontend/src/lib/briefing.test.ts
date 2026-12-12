import { describe, expect, it } from 'vitest'
import { layoutFocus, layoutLead, validateLayout } from './briefing'

const sites = new Set([1, 2, 23])

describe('validateLayout (browser-side half of the A2UI contract)', () => {
  it('accepts every catalog component with IDs/leads only', () => {
    const raw = { components: [{ type: 'ranked-site-list', lead_h: 12, site_ids: [1, 2] }, { type: 'map-focus', site_id: 23, lead_h: 6 }, { type: 'fan-chart', site_id: 1 }, { type: 'alert-summary', alert_id: 9 }] }
    expect(validateLayout(raw, sites)).toEqual(raw)
  })
  it.each([
    ['not an object', 'hello'],
    ['null', null],
    ['array', []],
    ['extra top-level key (headline text)', { headline: 'PM2.5 80', components: [{ type: 'fan-chart', site_id: 1 }] }],
    ['empty', { components: [] }],
    ['unknown type', { components: [{ type: 'heatmap', site_id: 1 }] }],
    ['text smuggled in a field', { components: [{ type: 'fan-chart', site_id: 1, caption: 'PM2.5 will be 80' }] }],
    ['numeric value smuggled in', { components: [{ type: 'fan-chart', site_id: 1, pm25: 80 }] }],
    ['site id as string', { components: [{ type: 'fan-chart', site_id: '1' }] }],
    ['site id non-integer', { components: [{ type: 'fan-chart', site_id: 1.5 }] }],
    ['unknown site', { components: [{ type: 'fan-chart', site_id: 99 }] }],
    ['lead the model never predicts', { components: [{ type: 'ranked-site-list', lead_h: 4 }] }],
    ['lead interpolated', { components: [{ type: 'ranked-site-list', lead_h: 7.5 }] }],
    ['missing required', { components: [{ type: 'map-focus' }] }],
    ['site_ids with unknown id', { components: [{ type: 'ranked-site-list', lead_h: 6, site_ids: [1, 99] }] }],
    ['duplicate', { components: [{ type: 'fan-chart', site_id: 1 }, { type: 'fan-chart', site_id: 1 }] }],
    ['too many', { components: Array.from({ length: 9 }, (_, i) => ({ type: 'ranked-site-list', lead_h: 6, site_ids: [1 + (i % 2)], ...(i > 1 ? {} : {}) })) }],
  ])('rejects %s', (_n, raw) => {
    expect(validateLayout(raw, sites)).toBeNull()
  })
  it('rejects an unknown alert when the alert set is known', () => {
    expect(validateLayout({ components: [{ type: 'alert-summary', alert_id: 5 }] }, sites, new Set([9]))).toBeNull()
  })
  it('derives lead and focus from the layout', () => {
    const l = validateLayout({ components: [{ type: 'fan-chart', site_id: 2 }, { type: 'map-focus', site_id: 23, lead_h: 3 }] }, sites)!
    expect(layoutLead(l)).toBe(3)
    expect(layoutFocus(l)).toBe(23)
  })
})
