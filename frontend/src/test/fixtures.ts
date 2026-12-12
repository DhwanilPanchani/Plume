import type { LeadForecast, ObsPoint, Site, SiteForecast } from '../lib/api'

const Q_LEVELS = ['q0.02', 'q0.05', 'q0.1', 'q0.2', 'q0.3', 'q0.4', 'q0.5', 'q0.6', 'q0.7', 'q0.8', 'q0.9', 'q0.95', 'q0.98']

/** quantiles scaled around a median m, widening with lead */
export function lead(h: number, med: number, p35: number, p55: number): LeadForecast {
  const spread = 0.25 + 0.05 * h
  const quantiles: Record<string, number> = {}
  const z = [-2.05, -1.64, -1.28, -0.84, -0.52, -0.25, 0, 0.25, 0.52, 0.84, 1.28, 1.64, 2.05]
  Q_LEVELS.forEach((k, i) => (quantiles[k] = Math.max(0, +(med * Math.exp(z[i] * spread)).toFixed(2))))
  return { lead_h: h, valid_time: new Date(Date.UTC(2023, 7, 29, 12 + h)).toISOString(), quantiles, interval80: [quantiles['q0.1'], quantiles['q0.9']], exceedance: { '35.5': p35, '55.5': p55 } }
}

export const forecast = (id: number, meds = [12, 20, 48, 90], p35 = [0.1, 0.3, 0.7, 0.95], p55 = [0.02, 0.05, 0.3, 0.7]): SiteForecast => ({
  site_id: id,
  issue_time: '2023-08-29T12:00:00Z',
  model_version: 'v1',
  last_observed_pm25: 10,
  forecasts: [1, 3, 6, 12].map((h, i) => lead(h, meds[i], p35[i], p55[i])),
})

export const sites: Site[] = [
  { id: 1, name: 'Yreka', source: 'airnow', external_id: 'A1', lat: 41.7, lon: -122.6, active: true },
  { id: 2, name: 'Bend', source: 'airnow', external_id: 'A2', lat: 44.0, lon: -121.3, active: true },
  { id: 3, name: 'Chico', source: 'airnow', external_id: 'A3', lat: 39.7, lon: -121.8, active: true },
]

export const obs = (n = 24): ObsPoint[] =>
  Array.from({ length: n }, (_, i) => ({ ts: new Date(Date.UTC(2023, 7, 29, 12) - (n - i) * 3_600_000).toISOString(), pm25: 8 + (i % 5) }))
