// Thin client for the Plume Go API (bin/api). Locally: through the dev server's /api proxy, which attaches the tenant key.
// Hosted build: straight to VITE_API_BASE_URL with the public demo key (see config.ts).
import { apiTarget, apiUrl } from './config'

export interface Site {
  id: number
  name: string
  source: string
  external_id: string
  lat: number
  lon: number
  active: boolean
}

export interface LeadForecast {
  lead_h: number
  valid_time: string
  /** calibrated quantiles, µg/m³, keys "q0.02" … "q0.98" */
  quantiles: Record<string, number>
  interval80: [number, number]
  /** P(PM2.5 > threshold), keys "35.5" and "55.5" */
  exceedance: Record<string, number>
  exceedance_uncalibrated?: Record<string, number>
}

export interface SiteForecast {
  site_id: number
  issue_time: string
  model_version: string
  last_observed_pm25?: number | null
  forecasts: LeadForecast[]
}

export interface ObsPoint {
  ts: string
  pm25: number
}

export type ApiErrorKind = 'unreachable' | 'unauthorized' | 'server'
export class ApiError extends Error {
  kind: ApiErrorKind
  status?: number
  constructor(kind: ApiErrorKind, message: string, status?: number) {
    super(message)
    this.kind = kind
    this.status = status
  }
}

async function get<T>(path: string, signal?: AbortSignal, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(apiUrl(path), body === undefined ? { headers: { Accept: 'application/json', ...apiTarget.headers }, signal } : { method: 'POST', headers: { Accept: 'application/json', 'Content-Type': 'application/json', ...apiTarget.headers }, body: JSON.stringify(body), signal })
  } catch (e) {
    if ((e as Error).name === 'AbortError') throw e
    throw new ApiError('unreachable', 'Could not reach the Plume API.')
  }
  let resBody: { error?: string } | null = null
  try {
    resBody = await res.json()
  } catch (e) {
    if ((e as Error).name === 'AbortError') throw e // an aborted read is not an "empty body"
    /* non-JSON body */
  }
  if (res.ok) return resBody as T
  if (res.status === 401) throw new ApiError('unauthorized', resBody?.error ?? 'The API rejected the key.', 401)
  if (res.status === 502 || res.status === 503 || res.status === 504 || resBody?.error === 'api_unreachable' || (res.status >= 500 && !resBody?.error)) {
    throw new ApiError('unreachable', 'Could not reach the Plume API.', res.status)
  }
  throw new ApiError('server', resBody?.error ?? `Request failed (${res.status}).`, res.status)
}

export const getSites = (signal?: AbortSignal) => get<{ sites: Site[] }>('/v1/sites', signal).then((r) => r.sites)
export const getLatest = (signal?: AbortSignal) => get<{ sites: SiteForecast[] }>('/v1/forecasts/latest', signal).then((r) => r.sites)
export const getObservations = (siteId: number, until: string, hours = 48, signal?: AbortSignal) =>
  get<{ observations: ObsPoint[] }>(`/v1/sites/${siteId}/observations?until=${encodeURIComponent(until)}&hours=${hours}`, signal).then((r) => r.observations)

export const leadOf = (f: SiteForecast | undefined, lead: number): LeadForecast | undefined => f?.forecasts.find((x) => x.lead_h === lead)

export interface AlertRow {
  id: number
  site_id: number
  lead_h: number
  threshold: number
  probability: number
  min_probability: number
  issue_time: string
  fired_at: string
  delivery_status: string
  delivery_attempts: number
}
export const getAlerts = (signal?: AbortSignal) => get<{ alerts: AlertRow[] }>('/v1/alerts?limit=200', signal).then((r) => r.alerts)
export { get as _request }
