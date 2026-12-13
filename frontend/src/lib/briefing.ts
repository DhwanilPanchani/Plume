// A2UI briefing client + the front-end half of the contract. The server already validated the model's output; this validates AGAIN
// before anything is rendered ("never render unvalidated LLM output"), so even a compromised/buggy server path cannot inject structure,
// text or numbers: a layout is nothing but component types, IDs that exist in the loaded data, and one of the modelled lead hours.
import { _request } from './api'

export const LEADS = [1, 3, 6, 12] as const
export type Lead = (typeof LEADS)[number]

export type Component =
  | { type: 'map-focus'; site_id: number; lead_h?: Lead }
  | { type: 'ranked-site-list'; lead_h: Lead; site_ids?: number[] }
  | { type: 'fan-chart'; site_id: number }
  | { type: 'alert-summary'; alert_id: number }
export interface Layout {
  components: Component[]
}

export type BriefingStatus = 'ok' | 'disabled' | 'budget_exhausted' | 'not_configured' | 'upstream_error' | 'invalid_output'
export interface BriefingResult {
  status: BriefingStatus
  layout?: unknown
  reason?: string
  cap?: 'daily' | 'total' | 'spend'
  /** true: the fixed pre-recorded briefing (the public demo tenant), not a live model answer */
  recorded?: boolean
}
export interface BriefingUsage {
  enabled: boolean
  configured: boolean
  reason?: BriefingStatus
  used_today: number
  max_per_day: number
  used_total: number
  max_total: number
  exhausted: boolean
  demo?: boolean
  recorded?: boolean
}

export const postBriefing = (request: string, signal?: AbortSignal) => _request<BriefingResult>('/v1/briefing', signal, { request })
export const getBriefingUsage = (signal?: AbortSignal) => _request<BriefingUsage>('/v1/briefing/status', signal)

const ALLOWED: Record<string, { required: string[]; optional: string[] }> = {
  'map-focus': { required: ['site_id'], optional: ['lead_h'] },
  'ranked-site-list': { required: ['lead_h'], optional: ['site_ids'] },
  'fan-chart': { required: ['site_id'], optional: [] },
  'alert-summary': { required: ['alert_id'], optional: [] },
}
const isId = (v: unknown): v is number => typeof v === 'number' && Number.isInteger(v) && v > 0
const isLead = (v: unknown): v is Lead => typeof v === 'number' && (LEADS as readonly number[]).includes(v)

/** Returns a clean Layout, or null when anything about `raw` is not exactly what the contract allows. */
export function validateLayout(raw: unknown, siteIds: ReadonlySet<number>, alertIds: ReadonlySet<number> | null = null): Layout | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const top = raw as Record<string, unknown>
  if (Object.keys(top).length !== 1 || !Array.isArray(top.components)) return null
  const items = top.components
  if (items.length < 1 || items.length > 8) return null
  const out: Component[] = []
  const seen = new Set<string>()
  for (const it of items) {
    if (!it || typeof it !== 'object' || Array.isArray(it)) return null
    const c = it as Record<string, unknown>
    const spec = typeof c.type === 'string' ? ALLOWED[c.type] : undefined
    if (!spec) return null
    const keys = Object.keys(c).filter((k) => k !== 'type')
    if (keys.some((k) => !spec.required.includes(k) && !spec.optional.includes(k))) return null
    if (spec.required.some((k) => !(k in c))) return null
    if ('site_id' in c && !(isId(c.site_id) && siteIds.has(c.site_id))) return null
    if ('alert_id' in c && !(isId(c.alert_id) && (alertIds === null || alertIds.has(c.alert_id)))) return null
    if ('lead_h' in c && !isLead(c.lead_h)) return null
    if ('site_ids' in c) {
      const ids = c.site_ids
      if (!Array.isArray(ids) || ids.length < 1 || ids.length > 20 || !ids.every((x) => isId(x) && siteIds.has(x))) return null
    }
    const clean = { type: c.type, ...Object.fromEntries(keys.map((k) => [k, c[k]])) } as Component
    const key = JSON.stringify(clean)
    if (seen.has(key)) return null
    seen.add(key)
    out.push(clean)
  }
  return { components: out }
}

/** The lead a layout wants the scrubber on: the first component that names one (so the screen matches what was composed). */
export function layoutLead(l: Layout): Lead | undefined {
  for (const c of l.components) if ('lead_h' in c && c.lead_h) return c.lead_h
  return undefined
}
/** The site a layout wants focused on the map: the first map-focus, else the first fan-chart. */
export function layoutFocus(l: Layout): number | undefined {
  const f = l.components.find((c) => c.type === 'map-focus') ?? l.components.find((c) => c.type === 'fan-chart')
  return f && 'site_id' in f ? f.site_id : undefined
}
